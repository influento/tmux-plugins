package agent

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/internal/shell"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// What an agent knows of the others. The live agents, by window name, are
// told beside its prompt or after its tool call whenever the list differs
// from the one this pane's session got last; a new session and a
// compaction get it again. An idle agent is not woken for it: its next
// prompt brings it. A prompt of the user's that names no live agent where
// a name goes gets a line on what the name means: near a live one, or a
// new agent to start. The list marks the agents the caller started (their
// @agent_owner is its pane) and the one that started it; an agent the
// caller started that has not worked for ownedIdle gets a line of its own,
// once each time it stops working.

// optRoster is the PromptKey of the list of agents the pane's session got
// last.
const optRoster = "@agent_roster"

// optNudged holds the idle times the pane's session was told of, as
// "PANE@SINCE" for each agent it started that does not work, so each is
// told once.
const optNudged = "@agent_nudged"

// ownedIdle is how long an agent the caller started may not work before
// the caller is told: a worker forgotten for longer costs more than the
// line.
const ownedIdle = 10 * time.Minute

// peer is a live agent another agent can reach: its window's name, the
// repository of its folder ("" for none), and how it stands to the caller
// ("" for neither).
type peer struct{ name, repo, mark string }

const (
	markOwned = "started by you"
	markOwner = "your owner"
)

// idleOwned is an agent the caller started that does not work: since when,
// in unix seconds, and, when it waits on the user, why.
type idleOwned struct {
	name, pane string
	since      int64
	waits      bool
	reason     string
}

func (o idleOwned) key() string { return o.pane + "@" + strconv.FormatInt(o.since, 10) }

// around is what a hook reads, before its event is applied, for what it
// tells the agent.
type around struct {
	ok      bool   // read
	ownName string // the pane's window's name
	roster  string // optRoster
	oneShot bool
	sent    string // optPromptSent: a prompt send typed
	from    string // optPromptFrom: the window of the agent that sent it
	peers   []peer // in other windows, by name
	ownWin  string
	idle    []idleOwned // the agents it started that have not worked for ownedIdle
	nudged  string      // optNudged
	now     int64       // unix seconds
}

var aroundFormat = strings.Join([]string{
	"#{pane_id}", "#{window_id}", "#{window_name}", "#{" + optSession + "}", "#{" + optRoster + "}",
	"#{" + optOneShot + "}", "#{" + optPromptSent + "}", "#{" + attention.OptLabels + "}", "#{" + optPromptFrom + "}",
	"#{" + optRun + "}", "#{" + attention.OptOwner + "}", "#{@attention}", "#{@attention_at}",
	"#{" + attention.OptIdleAt + "}", "#{" + optStarted + "}", "#{" + optNudged + "}", "#{@attention_reason}",
	"#{" + attention.OptClosing + "}",
}, "\x1f")

const aroundFields = 18

// aroundRow is one pane's aroundFormat line.
type aroundRow struct {
	pane, window, windowName string
	session                  string
	roster                   string
	oneShot                  bool
	promptSent, promptFrom   string
	labels                   string
	run                      string
	owner                    string
	flag, flagAt, flagReason string
	idleAt, started          string
	nudged                   string
	closing                  string
}

// parseAroundRow reads an aroundFormat line, whose fields it takes in that
// order; ok is false for a line that is not whole.
func parseAroundRow(line string) (r aroundRow, ok bool) {
	f := strings.SplitN(line, "\x1f", aroundFields)
	if len(f) < aroundFields {
		return aroundRow{}, false
	}
	return aroundRow{
		pane: f[0], window: f[1], windowName: f[2], session: f[3], roster: f[4],
		oneShot: f[5] == "1", promptSent: f[6], labels: f[7], promptFrom: f[8],
		run: f[9], owner: f[10], flag: f[11], flagAt: f[12],
		idleAt: f[13], started: f[14], nudged: f[15], flagReason: f[16],
		closing: f[17],
	}, true
}

// live reports whether the pane holds an agent another one can reach. One
// whose window closes at its turn's end is done: no peer.
func (r aroundRow) live() bool {
	return r.closing == "" && (r.session != "" || (r.run != "" && !r.oneShot))
}

// tells reports whether the hook of ev can tell the agent text, and so
// reads the live agents (aroundOf).
func (e *Env) tells(a Agent, ev Event) bool {
	t, ok := a.(Teller)
	return ok && ev.By == "" && t.Tells(ev) && e.Reply != nil
}

// aroundOf reads the live agents and the pane's own record from the
// panes' aroundFormat lines.
func (e *Env) aroundOf(lines []string) around {
	var rows []aroundRow
	var ar around
	var ownOwner string
	for _, line := range lines {
		r, ok := parseAroundRow(line)
		if !ok {
			continue
		}
		rows = append(rows, r)
		if r.pane == e.Pane {
			ar = around{
				ok: true, ownWin: r.window, ownName: r.windowName, roster: r.roster, oneShot: r.oneShot,
				sent: r.promptSent, from: r.promptFrom, nudged: r.nudged,
			}
			ownOwner = r.owner
		}
	}
	if !ar.ok {
		return around{}
	}
	now := e.now().Unix()
	ar.now = now
	marks := map[string]string{} // by window
	counted := map[string]bool{} // a pane in a window of two sessions is listed twice
	for _, r := range rows {
		if !r.live() || r.window == ar.ownWin || counted[r.pane] {
			continue
		}
		counted[r.pane] = true
		switch {
		case r.pane == ownOwner:
			marks[r.window] = markOwner
		case r.owner == e.Pane:
			marks[r.window] = markOwned
			if o, ok := idleSince(r, now); ok {
				ar.idle = append(ar.idle, o)
			}
		}
	}
	seen := map[string]bool{ar.ownWin: true} // a window in two sessions is one
	for _, r := range rows {
		if !r.live() || seen[r.window] {
			continue
		}
		seen[r.window] = true
		p := peer{name: r.windowName, mark: marks[r.window]}
		for _, l := range attention.ParseLabels(r.labels, now) {
			if v := l.Tokens["repo"]; v != "" {
				p.repo = v
				break
			}
		}
		ar.peers = append(ar.peers, p)
	}
	slices.SortFunc(ar.peers, func(x, y peer) int { return strings.Compare(x.name, y.name) })
	slices.SortFunc(ar.idle, func(x, y idleOwned) int { return strings.Compare(x.pane, y.pane) })
	return ar
}

// idleSince reads an agent the caller started from its list-panes row:
// ok when it has not worked for ownedIdle. Its time counts from its last
// flag (a cleared one's too), else from its run's start.
func idleSince(r aroundRow, now int64) (idleOwned, bool) {
	state := r.flag
	if state == string(attention.Working) {
		return idleOwned{}, false
	}
	at := r.flagAt
	if state == "" {
		at = r.idleAt
	}
	since, err := strconv.ParseInt(at, 10, 64)
	if err != nil || since <= 0 {
		if since, err = strconv.ParseInt(r.started, 10, 64); err != nil || since <= 0 {
			return idleOwned{}, false // not started by the launcher: no time known
		}
	}
	o := idleOwned{name: r.windowName, pane: r.pane, since: since, waits: state == string(attention.NeedsYou), reason: r.flagReason}
	return o, now-since >= int64(ownedIdle/time.Second)
}

// tellAround tells the agent, beside the event, at a session's start its
// tmux-agent commands (with the adapter's ToolNote), else the list of live agents when it changed for
// the session; with a prompt an agent sent, who sent it, and with one of
// the user's, what its names mean. Nothing when the event's hook told the
// agent something already (a handoff's held prompts): one text per reply.
// The caller holds the lock.
func (e *Env) tellAround(ctx context.Context, a Agent, ev Event, ar around) error {
	t, ok := a.(Teller)
	tells := ok && ar.ok && !ar.oneShot && !e.replied
	if ev.Kind == SessionStart || ev.Kind == Compacted {
		if err := e.paneOpts(ctx, map[string]string{optRoster: "", optNudged: ""}); err != nil || !tells || e.Tools == "" {
			return err
		}
		text := e.Tools
		if e.MoreTools != nil {
			if more := e.MoreTools(); more != "" {
				text += "\n" + more
			}
		}
		if n, ok := a.(ToolNoter); ok {
			text += "\n" + n.ToolNote()
		}
		return e.tell(t, ev, text, "tools")
	}
	if !tells {
		return nil
	}
	var parts []string
	// A prompt the user sent through send names no sender, and is the
	// user's as one they typed.
	sent := ev.Submitted && PromptKey(ev.Prompt) == ar.sent && ar.from != ""
	if sent && !sentBySchedule(ar.from, ev.Prompt) { // a schedule's prompt says it itself
		parts = append(parts, fromLine+ar.from)
	}
	list := rosterText(ar.peers)
	key := PromptKey(list)
	changed := key != ar.roster && (ar.roster != "" || len(ar.peers) > 0)
	rosterIdx := -1
	if changed {
		rosterIdx = len(parts)
		parts = append(parts, list)
	}
	if ev.Submitted && !ev.Delivered && !sent {
		parts = append(parts, nameLines(ev.Prompt, ar.ownName, ar.peers)...)
	}
	told := strings.Fields(ar.nudged)
	type pendingIdle struct {
		key  string
		line string
	}
	var pending []pendingIdle
	for _, o := range ar.idle {
		if !slices.Contains(told, o.key()) {
			pending = append(pending, pendingIdle{key: o.key(), line: idleLine(o, ar.now)})
		}
	}
	maxLen := t.ContextMax()
	sentIdle := map[string]bool{}
	allParts := slices.Clone(parts)
	for _, p := range pending {
		allParts = append(allParts, p.line)
	}
	text := strings.Join(allParts, "\n\n")
	if len(text) <= maxLen {
		for _, p := range pending {
			sentIdle[p.key] = true
		}
	} else {
		fitted := false
		if rosterIdx >= 0 {
			budget := len(list) - (len(text) - maxLen)
			if short, ok := rosterFit(ar.peers, budget); ok {
				allParts[rosterIdx] = short
				text = strings.Join(allParts, "\n\n")
				for _, p := range pending {
					sentIdle[p.key] = true
				}
				fitted = true
			}
		}
		if !fitted {
			// Combined text cannot fit with all idle lines: fit the base
			// parts (shortening the roster if needed), then include as many
			// idle lines as fit in the remaining budget.
			base := strings.Join(parts, "\n\n")
			if len(base) > maxLen && rosterIdx >= 0 {
				budget := len(list) - (len(base) - maxLen)
				if short, ok := rosterFit(ar.peers, budget); ok {
					parts[rosterIdx] = short
					base = strings.Join(parts, "\n\n")
				}
			}
			for _, p := range pending {
				sep := 0
				if len(base) > 0 {
					sep = 2 // "\n\n"
				}
				if len(base)+sep+len(p.line) > maxLen {
					continue
				}
				if sep > 0 {
					base += "\n\n"
				}
				base += p.line
				sentIdle[p.key] = true
			}
			text = base
		}
	}
	var nudged []string // the idle times told, of the agents idle now
	for _, o := range ar.idle {
		if slices.Contains(told, o.key()) || sentIdle[o.key()] {
			nudged = append(nudged, o.key())
		}
	}
	opts := map[string]string{}
	if n := strings.Join(nudged, " "); n != ar.nudged {
		opts[optNudged] = n
	}
	if changed {
		opts[optRoster] = key
	}
	if text == "" {
		return e.paneOpts(ctx, opts) // an agent that worked again leaves the list
	}
	if err := e.tell(t, ev, text, "roster"); err != nil {
		return err
	}
	if !e.replied {
		if changed {
			if _, ok := rosterFit(ar.peers, maxLen); !ok {
				return e.paneOpts(ctx, map[string]string{optRoster: key})
			}
		}
		return nil
	}
	return e.paneOpts(ctx, opts)
}

// idleLine tells the caller of an agent it started that has not worked for
// ownedIdle.
func idleLine(o idleOwned, now int64) string {
	age := attention.Humanize(max(now-o.since, 0))
	if o.waits {
		if o.reason != "" {
			age += ": " + o.reason
		}
		return fmt.Sprintf("tmux-agent: `%s`, which you started, waits on the user (%s): tell the user.", o.name, age)
	}
	return fmt.Sprintf("tmux-agent: `%s`, which you started, idles (%s): give it work with `tmux-agent send %s`, or close it with `tmux-agent close %s`.",
		o.name, age, shell.Quote(o.name), shell.Quote(o.name))
}

// tell gives the agent text beside the event; what, for the log, names
// it. Text longer than the agent takes from a hook is not given.
func (e *Env) tell(t Teller, ev Event, text, what string) error {
	if len(text) > t.ContextMax() {
		e.logf("%s %s: %d bytes, more than the agent takes from a hook", what, e.Pane, len(text))
		return nil
	}
	out, err := t.TellReply(ev, text)
	if err != nil {
		return err
	}
	e.reply(out)
	return nil
}

const (
	// fromLine and the sender's window name start the context of a prompt
	// that send typed.
	fromLine   = "this prompt came from agent "
	rosterHead = "tmux-agent: the other agents that run now, by window name (this list replaces any earlier one). " +
		"`tmux-agent send NAME` reaches one; it holds the text while the agent is busy."
	rosterNone = "tmux-agent: no other agent runs now (this replaces any earlier list)."
	rosterMore = "\n- ... and %d more (`tmux-agent list` shows all)"
	// nearLine: a name the prompt uses, and the live agent's name near it.
	nearLine = "tmux-agent: no agent is named `%s`; `%s` is near it. Ask the user which one they mean before you reach either."
	// startLine: the name after "agent" that no agent has, and the
	// command that starts it.
	startLine = "tmux-agent: no agent named `%s` runs. If the user wants a new agent %s, `%s` starts it and gives it TEXT."
)

func peerLine(p peer) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n- `%s`", p.name)
	if p.repo != "" {
		fmt.Fprintf(&b, " (repo %s)", p.repo)
	}
	if p.mark != "" {
		b.WriteString(", " + p.mark)
	}
	return b.String()
}

func rosterText(peers []peer) string {
	if len(peers) == 0 {
		return rosterNone
	}
	var b strings.Builder
	b.WriteString(rosterHead)
	for _, p := range peers {
		b.WriteString(peerLine(p))
	}
	return b.String()
}

func peerPriority(p peer) int {
	switch p.mark {
	case markOwner:
		return 0
	case markOwned:
		return 1
	default:
		return 2
	}
}

// rosterFit returns the roster of peers shortened to at most budget bytes.
// When peers do not all fit, it keeps marked peers (owner, then started by
// you) first, then as many remaining lines as fit plus a count of the rest;
// ok is false when even the header and count exceed budget.
func rosterFit(peers []peer, budget int) (string, bool) {
	full := rosterText(peers)
	if len(full) <= budget {
		return full, true
	}
	if len(peers) == 0 {
		return "", false
	}
	if len(rosterHead)+len(fmt.Sprintf(rosterMore, len(peers))) > budget {
		return "", false
	}
	ordered := slices.Clone(peers)
	slices.SortStableFunc(ordered, func(a, b peer) int {
		return cmp.Compare(peerPriority(a), peerPriority(b))
	})
	var b strings.Builder
	b.WriteString(rosterHead)
	kept := 0
	for i, p := range ordered {
		line := peerLine(p)
		tailLen := 0
		if rem := len(ordered) - i - 1; rem > 0 {
			tailLen = len(fmt.Sprintf(rosterMore, rem))
		}
		if b.Len()+len(line)+tailLen > budget {
			break
		}
		b.WriteString(line)
		kept = i + 1
	}
	if kept < len(ordered) {
		fmt.Fprintf(&b, rosterMore, len(ordered)-kept)
	}
	return b.String(), true
}

// The words a name stands next to, as the user reaches an agent: after
// one of nameBefore ("ask X", "agent X"), or before nameAfter ("X agent").
// Not "to": a verb follows it far more often than a name, and a verb is
// often near a live name ("to build" and builder).
var nameBefore = map[string]bool{
	"ask": true, "tell": true, "reach": true, "ping": true, "message": true, nameAfter: true,
}

const nameAfter = "agent"

// notNames are words that follow "agent" in a sentence and are never an
// agent's name: "agent cannot end his session".
var notNames = map[string]bool{
	"a": true, "an": true, "the": true, "is": true, "was": true, "are": true, "were": true, "be": true,
	"to": true, "of": true, "in": true, "on": true, "at": true, "for": true, "and": true, "or": true,
	"but": true, "so": true, "if": true, "it": true, "its": true, "that": true, "this": true,
	"about": true, "with": true, "from": true, "who": true, "which": true, "will": true, "would": true,
	"can": true, "cannot": true, "could": true, "should": true, "must": true, "may": true, "might": true,
	"shall": true, "does": true, "did": true, "has": true, "had": true, "have": true,
	"needs": true, "runs": true, "ends": true,
	"not": true, "no": true, "now": true, "then": true, "again": true, "here": true,
	"there": true, "you": true, "your": true, "i": true, "we": true, "they": true, "named": true, "called": true,
}

const (
	// nameWords is how many words a window's name with spaces or
	// separators can take in a prompt: "tmux plugins" for tmux-plugins.
	nameWords = 4
	// nearMin is the shortest word a near name is looked for: "it" is
	// near too many.
	nearMin = 3
	// nearShort is the longest name that one letter off makes near; a
	// longer one is near with two.
	nearShort = 5
)

// nameLines are the lines for the names the prompt uses where a name goes
// that no live agent has: a live one near it, or for the name after
// "agent", the command that starts it. own is the caller's window.
func nameLines(prompt, own string, peers []peer) []string {
	words := strings.Fields(prompt)
	for i, w := range words {
		words[i] = strings.TrimFunc(w, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '/'
		})
	}
	known := map[string]string{fold(own): own}
	for _, p := range peers {
		known[fold(p.name)] = p.name
	}
	live := func(from, to int) bool { // a live name spans words[from..to]
		for n := 1; n <= nameWords; n++ {
			lo, hi := from, from+n-1
			if to < from {
				lo, hi = from-n+1, from
			}
			if lo < 0 || hi >= len(words) {
				break
			}
			if _, ok := known[fold(strings.Join(words[lo:hi+1], ""))]; ok {
				return true
			}
		}
		return false
	}
	var lines []string
	add := func(l string) {
		if !slices.Contains(lines, l) {
			lines = append(lines, l)
		}
	}
	try := func(i int, back, afterAgent bool) {
		repo, name, _ := strings.Cut(words[i], "/")
		if name == "" {
			repo, name = "", words[i]
		}
		to := i + 1
		if back {
			to = i - 1
		}
		if live(i, to) || (repo != "" && known[fold(name)] != "") || fold(name) == "" {
			return
		}
		if near := nearName(fold(name), known); near != "" {
			add(fmt.Sprintf(nearLine, name, near))
			return
		}
		if !afterAgent || notNames[strings.ToLower(name)] || !validAgentName(name) {
			return
		}
		cmd := "tmux-agent send --start " + name + " TEXT"
		if repo != "" {
			cmd = "tmux-agent send --start --repo " + shell.Quote(repo) + " " + name + " TEXT"
		}
		add(fmt.Sprintf(startLine, name, name, cmd))
	}
	for i, w := range words {
		lw := strings.ToLower(w)
		// "X agent": the name is before it, and the word after is none.
		named := lw == nameAfter && i > 0 && !nameBefore[strings.ToLower(words[i-1])]
		if named {
			try(i-1, true, false)
		}
		if nameBefore[lw] && i+1 < len(words) && !(named && nameBehind(words, i, known)) {
			try(i+1, false, lw == nameAfter)
		}
	}
	return lines
}

// determiners stand before a noun: "the docs agent".
var determiners = map[string]bool{"the": true, "a": true, "an": true, "this": true, "that": true, "my": true, "your": true, "our": true}

// nameBehind reports whether the word before words[i], "agent", is a name:
// a live agent's or one near it, or a noun after a determiner.
func nameBehind(words []string, i int, known map[string]string) bool {
	if nearName(fold(words[i-1]), known) != "" {
		return true
	}
	for n := 1; n <= min(nameWords, i); n++ {
		if _, ok := known[fold(strings.Join(words[i-n:i], ""))]; ok {
			return true
		}
	}
	return i > 1 && determiners[strings.ToLower(words[i-2])]
}

// fold is a name without case and separators: "Tmux Plugins" and
// tmux_plugins are tmux-plugins.
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// nearName is the live name one letter from w (two for a name longer than
// nearShort): a letter more, less, other, or two swapped. "" for none, or
// for w that is a name.
func nearName(w string, known map[string]string) string {
	if len([]rune(w)) < nearMin {
		return ""
	}
	if _, ok := known[w]; ok {
		return ""
	}
	best, bestD := "", 0
	for k, name := range known {
		limit := 1
		if len([]rune(k)) > nearShort {
			limit = 2
		}
		if d := editDistance(w, k); d <= limit && (best == "" || d < bestD || d == bestD && name < best) {
			best, bestD = name, d
		}
	}
	return best
}

// editDistance counts the letters to add, drop or change, and the pairs
// to swap, that make a into b.
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(x)][len(y)]
}

// validAgentName is a word that can name a new agent: letters, digits,
// '-' and '_', with a letter.
func validAgentName(s string) bool {
	letter := false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r):
			letter = true
		case unicode.IsDigit(r), r == '-', r == '_':
		default:
			return false
		}
	}
	return letter
}
