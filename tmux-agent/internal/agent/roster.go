package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// What an agent knows of the others. The live agents, by window name, are
// told beside its prompt or after its tool call whenever the list differs
// from the one this pane's session got last; a new session and a
// compaction get it again. An idle agent is not woken for it: its next
// prompt brings it. A prompt of the user's that names no live agent where
// a name goes gets a line on what the name means: near a live one, or a
// new agent to start.

// optRoster is the PromptKey of the list of agents the pane's session got
// last.
const optRoster = "@agent_roster"

// peer is a live agent another agent can reach: its window's name, and
// the repository of its folder ("" for none).
type peer struct{ name, repo string }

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
}

var aroundFormat = strings.Join([]string{
	"#{pane_id}", "#{window_id}", "#{window_name}", "#{" + optSession + "}", "#{" + optRoster + "}",
	"#{" + optOneShot + "}", "#{" + optPromptSent + "}", "#{" + attention.OptLabels + "}", "#{" + optPromptFrom + "}",
	"#{" + optRun + "}",
}, "\x1f")

const aroundFields = 10

// lookAround reads the live agents and the pane's own record, for an event
// whose hook can tell the agent text.
func (e *Env) lookAround(ctx context.Context, a Agent, ev Event) (around, error) {
	t, ok := a.(Teller)
	if !ok || ev.By != "" || !t.Tells(ev) || e.Reply == nil {
		return around{}, nil
	}
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", aroundFormat)
	if err != nil {
		return around{}, err
	}
	var rows [][]string
	var ar around
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(line, "\x1f", aroundFields)
		if len(f) < aroundFields {
			continue
		}
		rows = append(rows, f)
		if f[0] == e.Pane {
			ar = around{ok: true, ownWin: f[1], ownName: f[2], roster: f[4], oneShot: f[5] == "1", sent: f[6], from: f[8]}
		}
	}
	if !ar.ok {
		return around{}, nil
	}
	now := e.now().Unix()
	seen := map[string]bool{ar.ownWin: true} // a window in two sessions is one
	for _, f := range rows {
		live := f[3] != "" || (f[9] != "" && f[5] != "1")
		if !live || seen[f[1]] {
			continue
		}
		seen[f[1]] = true
		p := peer{name: f[2]}
		for _, l := range attention.ParseLabels(f[7], now) {
			if v := l.Tokens["repo"]; v != "" {
				p.repo = v
				break
			}
		}
		ar.peers = append(ar.peers, p)
	}
	slices.SortFunc(ar.peers, func(x, y peer) int { return strings.Compare(x.name, y.name) })
	return ar, nil
}

// tellAround tells the agent, beside the event, at a session's start its
// tmux-agent commands (with the adapter's ToolNote), else the list of live agents when it changed for
// the session; with a prompt that send typed, who sent it, and with one of
// the user's, what its names mean. Nothing when the event's hook told the
// agent something already (a handoff's held prompts): one text per reply.
// The caller holds the lock.
func (e *Env) tellAround(ctx context.Context, a Agent, ev Event, ar around) error {
	t, ok := a.(Teller)
	tells := ok && ar.ok && !ar.oneShot && !e.replied
	if ev.Kind == SessionStart || ev.Kind == Compacted {
		if err := e.paneOpts(ctx, map[string]string{optRoster: ""}); err != nil || !tells || e.Tools == "" {
			return err
		}
		text := e.Tools
		if n, ok := a.(ToolNoter); ok {
			text += "\n" + n.ToolNote()
		}
		return e.tell(t, ev, text, "tools")
	}
	if !tells {
		return nil
	}
	var parts []string
	sent := ev.Submitted && PromptKey(ev.Prompt) == ar.sent
	if sent && ar.from != "" {
		parts = append(parts, fromLine+ar.from)
	}
	list := rosterText(ar.peers)
	key := PromptKey(list)
	changed := key != ar.roster && (ar.roster != "" || len(ar.peers) > 0)
	if changed {
		parts = append(parts, list)
	}
	if ev.Submitted && !ev.Delivered && !sent {
		parts = append(parts, nameLines(ev.Prompt, ar.ownName, ar.peers)...)
	}
	text := strings.Join(parts, "\n\n")
	if text == "" {
		return nil
	}
	if err := e.tell(t, ev, text, "roster"); err != nil || !changed || !e.replied {
		return err
	}
	return e.paneOpts(ctx, map[string]string{optRoster: key})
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
	// nearLine: a name the prompt uses, and the live agent's name near it.
	nearLine = "tmux-agent: no agent is named `%s`; `%s` is near it. Ask the user which one they mean before you reach either."
	// startLine: the name after "agent" that no agent has, and the
	// command that starts it.
	startLine = "tmux-agent: no agent named `%s` runs. If the user wants a new agent %s, `%s` starts it and gives it TEXT."
)

func rosterText(peers []peer) string {
	if len(peers) == 0 {
		return rosterNone
	}
	var b strings.Builder
	b.WriteString(rosterHead)
	for _, p := range peers {
		fmt.Fprintf(&b, "\n- `%s`", p.name)
		if p.repo != "" {
			fmt.Fprintf(&b, " (repo %s)", p.repo)
		}
	}
	return b.String()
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
// agent's name: "the agent is slow".
var notNames = map[string]bool{
	"a": true, "an": true, "the": true, "is": true, "was": true, "are": true, "were": true, "be": true,
	"to": true, "of": true, "in": true, "on": true, "at": true, "for": true, "and": true, "or": true,
	"but": true, "so": true, "if": true, "it": true, "its": true, "that": true, "this": true,
	"about": true, "with": true, "from": true, "who": true, "which": true, "will": true, "would": true,
	"can": true, "could": true, "should": true, "does": true, "did": true, "has": true, "had": true,
	"have": true, "not": true, "no": true, "now": true, "then": true, "again": true, "here": true,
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
			cmd = "tmux-agent send --start --repo " + repo + " " + name + " TEXT"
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
