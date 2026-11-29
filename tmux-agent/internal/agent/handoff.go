package agent

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// Auto-handoff hands an idle session off before its prompt cache goes
// cold (Handoffer), when @agent_handoff is on. A real turn end arms the
// pane (the hook, handoffTurnEnd); the watcher, at each look, works out
// when the cache goes cold and fires @agent_handoff_lead before that
// (handoffStep). Firing types the handoff prompt; the answer, once the
// transcript has it, is saved with the files it names, and /clear is typed
// if no turn started since the handoff turn ended. The new session's start
// confirms it (the hook), and `handoff context` gives the new session the
// handoff. Each step that cannot go on ends the cycle: a skip before the
// prompt, a stop after it. Nothing arms again until a real turn ends.

// The options that set auto-handoff up: tmux options, global or per pane.
const (
	OptHandoff        = "@agent_handoff"            // "on" turns it on
	optHandoffLead    = "@agent_handoff_lead"       // how long before the cache goes cold it fires
	optHandoffFull    = "@agent_handoff_full"       // the context share, in percent, that hands off at the turn's end
	optHandoffMin     = "@agent_handoff_min_tokens" // the least context worth a handoff
	optHandoffPrompt  = "@agent_handoff_prompt"     // the prompt typed in; the adapter's when unset
	optHandoffTimeout = "@agent_handoff_timeout"    // how long the handoff turn may take
)

// The defaults of the options.
const (
	defaultLead    = 10 * time.Minute
	defaultFull    = 90
	defaultMin     = 120_000
	defaultTimeout = 5 * time.Minute
)

// The pane options of a cycle.
const (
	OptHandoffState = "@agent_handoff_state" // HandoffArmed, handoffTyped or handoffClearing
	optHandoffTyped = "@agent_handoff_typed" // when the prompt was typed, unix ms
	optHandoffEnded = "@agent_handoff_ended" // when the handoff turn ended (its done flag), unix ms
	optHandoffClear = "@agent_handoff_clear" // when /clear was typed, unix ms
	// optHandoffDir is the saved handoff that the next session's start
	// gets; optHandoffNew is that session, once its start is seen.
	optHandoffDir = "@agent_handoff_dir"
	optHandoffNew = "@agent_handoff_new"
	// OptHandoffFrom is the session a done cycle handed off from, which
	// undo goes back to.
	OptHandoffFrom = "@agent_handoff_from"
)

// The states of a cycle; none is "".
const (
	HandoffArmed    = "armed"
	handoffTyped    = "typed"
	handoffClearing = "clearing"
)

// HandoffSource is the label source of a cycle that ended done or
// stopped; the label goes after handoffLabelTTL.
const (
	HandoffSource   = "handoff"
	handoffLabelTTL = time.Hour
)

// clearWait is how long a /clear typed in has to start the new session.
const clearWait = 30 * time.Second

// What a handoff may copy from the session's own folder.
const (
	copyFileMax  = 1 << 20
	copyTotalMax = 8 << 20
)

// The lines a handoff block starts and ends with.
const (
	blockStart = "~~~handoff"
	blockEnd   = "~~~"
)

// deliveryIntro and lateTurn frame the handoff in the new session.
const (
	deliveryIntro = "Handoff from the previous session of this pane:\n\n"
	lateTurn      = "\n\nA turn arrived after this handoff; read the last entries of %s."
)

// handoffOpts are the options a cycle reads, for the pane.
type handoffOpts struct {
	on                           bool
	lead, timeout                time.Duration
	full                         int
	min                          int64
	prompt                       string
	state, dir, newSession, from string
	typed, ended, clear, flagMs  int64
	at                           string
	flag                         attention.State
}

var handoffFormat = strings.Join([]string{
	"#{" + OptHandoff + "}", "#{" + optHandoffLead + "}", "#{" + optHandoffTimeout + "}",
	"#{" + optHandoffFull + "}", "#{" + optHandoffMin + "}", "#{" + optHandoffPrompt + "}",
	"#{" + OptHandoffState + "}", "#{" + optHandoffDir + "}", "#{" + optHandoffNew + "}", "#{" + OptHandoffFrom + "}",
	"#{" + optHandoffTyped + "}", "#{" + optHandoffEnded + "}", "#{" + optHandoffClear + "}",
	"#{" + attention.OptAtMs + "}", "#{" + attention.OptHandoffAt + "}", "#{@attention}",
}, "\x1f")

func (e *Env) handoffOptsOf(ctx context.Context, pane string) (handoffOpts, error) {
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, handoffFormat)
	if err != nil {
		return handoffOpts{}, err
	}
	f := strings.SplitN(out, "\x1f", 16)
	for len(f) < 16 {
		f = append(f, "")
	}
	ms := func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n } // unset: 0
	o := handoffOpts{
		on: f[0] == "on", lead: duration(f[1], defaultLead), timeout: duration(f[2], defaultTimeout),
		full: defaultFull, min: defaultMin, prompt: f[5],
		state: f[6], dir: f[7], newSession: f[8], from: f[9],
		typed: ms(f[10]), ended: ms(f[11]), clear: ms(f[12]), flagMs: ms(f[13]), at: f[14],
		flag: attention.State(f[15]),
	}
	if n, err := strconv.Atoi(f[3]); err == nil && n > 0 {
		o.full = n
	}
	if n, err := strconv.ParseInt(f[4], 10, 64); err == nil && n >= 0 {
		o.min = n
	}
	return o, nil
}

// duration reads an option's duration (10m, 90s); def when unset or
// unreadable.
func duration(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

// endCycle ends the pane's cycle: its options go, and the log says why. A
// stop (after the prompt was typed) also shows in the pane's label.
func (e *Env) endCycle(ctx context.Context, pane, why string, stop bool) error {
	opts := map[string]string{OptHandoffState: "", optHandoffTyped: "", optHandoffEnded: "", optHandoffClear: "", attention.OptHandoffAt: ""}
	if err := e.optsOf(ctx, pane, opts); err != nil {
		return err
	}
	kind := "skipped"
	if stop {
		kind = "stopped"
		if err := e.Core.Report(ctx, pane, handoffLabel("↻ stopped: "+why)); err != nil {
			return err
		}
	}
	e.logf("handoff %s: %s: %s", pane, kind, why)
	e.changed(ctx)
	return nil
}

func handoffLabel(text string) attention.Label {
	return attention.Label{Source: HandoffSource, Text: text, Until: time.Now().Add(handoffLabelTTL).Unix()}
}

// handoffTurnEnd is a turn's end for the cycle: the handoff turn's end is
// its mark; any other turn arms the pane. The caller holds the lock.
func (e *Env) handoffTurnEnd(ctx context.Context, a Agent, l live) error {
	if _, ok := a.(Handoffer); !ok || (l.handoff == "" && !l.handoffOn) {
		return nil
	}
	o, err := e.handoffOptsOf(ctx, e.Pane)
	if err != nil {
		return err
	}
	switch {
	case o.state == handoffTyped && o.ended == 0:
		return e.paneOpts(ctx, map[string]string{optHandoffEnded: strconv.FormatInt(cmp.Or(o.flagMs, e.now().UnixMilli()), 10)})
	case o.state == "" && o.on:
		return e.paneOpts(ctx, map[string]string{OptHandoffState: HandoffArmed})
	}
	return nil
}

// handoffTurnStart is a turn's start (or a decision asked) of the agent
// itself, for the cycle: a prompt disarms the pane; a turn after the
// handoff turn makes the handoff stale; a decision in the handoff turn
// stops it. The caller holds the lock.
func (e *Env) handoffTurnStart(ctx context.Context, a Agent, ev Event, l live) error {
	if _, ok := a.(Handoffer); !ok || ev.By != "" || l.handoff == "" {
		return nil
	}
	o, err := e.handoffOptsOf(ctx, e.Pane)
	if err != nil {
		return err
	}
	switch {
	case o.state == HandoffArmed && ev.Submitted:
		return e.optsOf(ctx, e.Pane, map[string]string{OptHandoffState: "", attention.OptHandoffAt: ""})
	case o.state == handoffTyped && o.ended != 0:
		return e.endCycle(ctx, e.Pane, "a turn started after the handoff", true)
	case o.state == handoffTyped && ev.Kind == NeedsInput:
		return e.endCycle(ctx, e.Pane, "the handoff turn asked: "+ev.Reason, true)
	}
	return nil
}

// handoffStart is a session's start, for the cycle: the start a /clear of
// the cycle made confirms it; any other start drops a handoff that waits
// for one. The caller holds the lock.
func (e *Env) handoffStart(ctx context.Context, a Agent, ev Event) error {
	if _, ok := a.(Handoffer); !ok {
		return nil
	}
	o, err := e.handoffOptsOf(ctx, e.Pane)
	if err != nil {
		return err
	}
	if o.state == handoffClearing && ev.Clear {
		if err := e.paneOpts(ctx, map[string]string{
			OptHandoffState: "", optHandoffTyped: "", optHandoffEnded: "", optHandoffClear: "",
			optHandoffNew: ev.SessionID,
		}); err != nil {
			return err
		}
		e.logf("handoff %s: done: %s → %s", e.Pane, o.from, ev.SessionID)
		return e.Core.Report(ctx, e.Pane, handoffLabel("↻ handed off"))
	}
	opts := map[string]string{optHandoffDir: "", optHandoffNew: ""}
	if o.state != "" {
		e.logf("handoff %s: stopped: the session changed", e.Pane)
		unset(opts, OptHandoffState, optHandoffTyped, optHandoffEnded, optHandoffClear, attention.OptHandoffAt)
	}
	return e.paneOpts(ctx, opts)
}

// unset unsets names in opts.
func unset(opts map[string]string, names ...string) {
	for _, n := range names {
		opts[n] = ""
	}
}

// handoffStep moves the pane's cycle on, at a look of its watcher. The
// caller holds the lock.
func (e *Env) handoffStep(ctx context.Context, w *watchState, l live) error {
	h, ok := w.a.(Handoffer)
	if !ok || w.process <= 0 || l.transcript == "" {
		return nil
	}
	o, err := e.handoffOptsOf(ctx, e.Pane)
	if err != nil {
		return err
	}
	switch o.state {
	case HandoffArmed:
		if !o.on {
			return e.optsOf(ctx, e.Pane, map[string]string{OptHandoffState: "", attention.OptHandoffAt: ""})
		}
		return e.armed(ctx, w, h, l, o)
	case handoffTyped:
		return e.typedStep(ctx, w, h, l, o)
	case handoffClearing:
		wait := time.UnixMilli(o.clear).Add(clearWait).Sub(e.now())
		if wait > 0 {
			w.handoff.Reset(wait)
			return nil
		}
		if err := e.optsOf(ctx, e.Pane, map[string]string{optHandoffDir: "", OptHandoffFrom: ""}); err != nil {
			return err
		}
		if err := e.endCycle(ctx, e.Pane, "no new session after "+h.ClearInput(), true); err != nil {
			return err
		}
		_, err := e.flag(ctx, w.a, attention.NeedsYou, "handoff: "+h.ClearInput()+" not confirmed")
		return err
	}
	return nil
}

// armed fires the cycle at its time, or sets the watcher's timer for it:
// lead before the cache goes cold; at once for a context at or above
// full, once no focused client shows the pane.
func (e *Env) armed(ctx context.Context, w *watchState, h Handoffer, l live, o handoffOpts) error {
	_, expiry, short, ok := h.CacheExpiry(l.transcript)
	now := e.now()
	switch {
	case !ok:
		return nil // the turn's call is not written yet
	case short:
		return e.endCycle(ctx, e.Pane, "the cache lasts 5 minutes", false)
	case !now.Before(expiry):
		return e.endCycle(ctx, e.Pane, "the cache is cold already", false)
	}
	fire := expiry.Add(-o.lead)
	if at := strconv.FormatInt(fire.Unix(), 10); at != o.at {
		if err := e.optsOf(ctx, e.Pane, map[string]string{attention.OptHandoffAt: at}); err != nil {
			return err
		}
		e.changed(ctx)
	}
	full := false
	if share, err := strconv.Atoi(l.context); err == nil && share >= o.full {
		watched, err := e.watched(ctx)
		if err != nil {
			return err
		}
		full = !watched
	}
	if now.Before(fire) && !full {
		w.handoff.Reset(fire.Sub(now))
		return nil
	}
	if why, err := e.handoffSkip(ctx, w, h, l, o); err != nil || why != "" {
		if err != nil {
			return err
		}
		return e.endCycle(ctx, e.Pane, why, false)
	}
	prompt := cmp.Or(o.prompt, h.HandoffPrompt())
	typed := e.now().UnixMilli()
	if _, err := e.Tmux.Run(ctx, "send-keys", "-t", e.Pane, "-l", prompt, ";",
		"send-keys", "-t", e.Pane, "Enter", ";",
		"set-option", "-p", "-t", e.Pane, OptHandoffState, handoffTyped, ";",
		"set-option", "-p", "-t", e.Pane, optHandoffTyped, strconv.FormatInt(typed, 10), ";",
		"set-option", "-pu", "-t", e.Pane, attention.OptHandoffAt); err != nil {
		return err
	}
	e.logf("handoff %s: typed %q (session %s, context %s%%)", e.Pane, prompt, l.session, l.context)
	e.changed(ctx)
	w.handoff.Reset(o.timeout)
	return nil
}

// handoffSkip is why the pane cannot take the handoff prompt now; "" when
// it can.
func (e *Env) handoffSkip(ctx context.Context, w *watchState, h Handoffer, l live, o handoffOpts) (string, error) {
	switch {
	case l.flag == attention.Working || l.flag == attention.NeedsYou:
		return "the agent is " + string(l.flag), nil
	case len(l.subagents) > 0:
		return "subagents run", nil
	case len(l.nested) > 0 || l.held:
		return "nested runs run", nil
	case l.inMode:
		return "the pane is in a mode", nil
	case h.BackgroundWork(w.process, l.session, e.getenv):
		return "a background shell runs", nil
	}
	if g, ok := w.a.(ContextGauge); ok {
		used, _, ok := g.Context(l.transcript, l.cwd, w.start, 0, e.getenv)
		if !ok || used < o.min {
			return fmt.Sprintf("context %d under %d tokens", used, o.min), nil
		}
	}
	if n, ok := w.a.(Namer); ok {
		screen, err := e.Tmux.Output(ctx, "capture-pane", "-p", "-e", "-t", e.Pane)
		if err != nil {
			return "", err
		}
		if !n.Ready(w.process, l.session, screen, e.getenv) {
			return "the agent is not idle at an empty input box", nil
		}
	}
	typing, err := e.typing(ctx)
	if err != nil || typing {
		return "a key in the pane just now", err
	}
	return "", nil
}

// watched reports whether a focused client shows the pane.
func (e *Env) watched(ctx context.Context) (bool, error) {
	out, err := e.Tmux.Output(ctx, "list-clients", "-F", "#{client_flags}\x1f#{pane_id}")
	if err != nil {
		return false, err
	}
	for l := range strings.SplitSeq(out, "\n") {
		flags, pane, ok := strings.Cut(l, "\x1f")
		if ok && pane == e.Pane && slices.Contains(strings.Split(flags, ","), "focused") {
			return true, nil
		}
	}
	return false, nil
}

// typedStep reads the handoff turn once it ended and its answer is in the
// transcript, saves it, and types the clear if no turn started since.
func (e *Env) typedStep(ctx context.Context, w *watchState, h Handoffer, l live, o handoffOpts) error {
	typed := time.UnixMilli(o.typed)
	left := typed.Add(o.timeout).Sub(e.now())
	if left <= 0 {
		return e.endCycle(ctx, e.Pane, "no answer in "+o.timeout.String(), true)
	}
	t, ok := h.HandoffTurn(l.transcript, typed)
	if !ok || !t.Ended || o.ended == 0 {
		w.handoff.Reset(left)
		return nil // the transcript has no answer yet, or the turn goes on
	}
	switch {
	case len(t.Changed) > 0:
		return e.endCycle(ctx, e.Pane, "the handoff turn called "+strings.Join(t.Changed, ", "), true)
	case t.After, l.flag == attention.Working || l.flag == attention.NeedsYou:
		return e.endCycle(ctx, e.Pane, "a turn started after the handoff", true)
	}
	body, err := handoffBlock(t.Text)
	if err != nil {
		return e.endCycle(ctx, e.Pane, err.Error(), true)
	}
	dir, err := e.saveHandoff(h, l, body, t, typed)
	if err != nil {
		e.logf("handoff %s: save: %v", e.Pane, err)
		return e.endCycle(ctx, e.Pane, "the handoff could not be saved", true)
	}
	if _, err := e.Tmux.Run(ctx, "send-keys", "-t", e.Pane, "-l", h.ClearInput(), ";",
		"send-keys", "-t", e.Pane, "Enter", ";",
		"set-option", "-p", "-t", e.Pane, OptHandoffState, handoffClearing, ";",
		"set-option", "-p", "-t", e.Pane, optHandoffClear, strconv.FormatInt(e.now().UnixMilli(), 10), ";",
		"set-option", "-p", "-t", e.Pane, optHandoffDir, dir, ";",
		"set-option", "-p", "-t", e.Pane, OptHandoffFrom, l.session, ";",
		"set-option", "-pu", "-t", e.Pane, optHandoffNew); err != nil {
		return err
	}
	e.logf("handoff %s: saved %s, typed %q", e.Pane, dir, h.ClearInput())
	w.handoff.Reset(clearWait)
	return nil
}

// handoffBlock is the body of the one block in text.
func handoffBlock(text string) (string, error) {
	var bodies []string
	var body []string
	in := false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		switch {
		case !in && line == blockStart:
			in, body = true, nil
		case in && line == blockEnd:
			in = false
			bodies = append(bodies, strings.Join(body, "\n"))
		case in:
			body = append(body, line)
		}
	}
	switch {
	case len(bodies) == 0:
		return "", errors.New("the answer has no handoff block")
	case len(bodies) > 1:
		return "", fmt.Errorf("the answer has %d handoff blocks", len(bodies))
	case strings.TrimSpace(bodies[0]) == "":
		return "", errors.New("the handoff block is empty")
	}
	return strings.Trim(bodies[0], "\n"), nil
}

// HandoffDir is the folder of a session's handoff, which the handoff skill
// copies into when the user types it: ~/.local/state/handoff/<session>.
func HandoffDir(getenv func(string) string, session string) string {
	return filepath.Join(getenv("HOME"), ".local", "state", "handoff", session)
}

// handoffFile is the saved handoff in its folder.
const handoffFile = "handoff.md"

// The header of a saved handoff: one "key: value" line each, then a blank
// line, then the block's body.
const (
	headSession    = "session"
	headTranscript = "transcript"
	headTyped      = "typed"
)

// saveHandoff writes the block, its paths in the session's own folder
// rewritten to copies kept beside it, and returns the folder.
func (e *Env) saveHandoff(h Handoffer, l live, body string, t HandoffTurn, typed time.Time) (string, error) {
	dir := HandoffDir(e.getenv, l.session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	var total int64
	used := map[string]bool{handoffFile: true}
	srcs := h.ScratchFiles(body, l.session)
	slices.SortFunc(srcs, func(a, b string) int { return cmp.Compare(len(b), len(a)) }) // a path before its prefixes
	kept := map[string]string{}
	for _, src := range srcs {
		name := filepath.Base(src)
		for n := 2; used[name]; n++ {
			name = strconv.Itoa(n) + "-" + filepath.Base(src)
		}
		size, err := copyRegular(src, filepath.Join(dir, name), copyTotalMax-total)
		if err != nil {
			e.logf("handoff %s: not copied: %s: %v", e.Pane, src, err)
			continue
		}
		used[name], total = true, total+size
		kept[src] = filepath.Join(dir, name)
	}
	var b strings.Builder
	for _, kv := range [][2]string{
		{headSession, l.session},
		{headTranscript, l.transcript},
		{"cwd", l.cwd},
		{"pane", e.Pane},
		{"time", e.now().Format(time.RFC3339)},
		{headTyped, strconv.FormatInt(typed.UnixMilli(), 10)},
		{"prompt", t.PromptID},
		{"answer", t.AnswerID},
	} {
		fmt.Fprintf(&b, "%s: %s\n", kv[0], strings.ReplaceAll(kv[1], "\n", " "))
	}
	b.WriteString("\n")
	for _, src := range srcs {
		if k, ok := kept[src]; ok {
			body = strings.ReplaceAll(body, src, k)
		}
	}
	b.WriteString(body + "\n")
	return dir, writeFile(filepath.Join(dir, handoffFile), []byte(b.String()))
}

// copyRegular copies the regular file src (no link) to dst, up to
// copyFileMax and room, and returns its size.
func copyRegular(src, dst string, room int64) (int64, error) {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, err
	}
	defer func() { _ = in.Close() }() // read only
	st, err := in.Stat()
	switch {
	case err != nil:
		return 0, err
	case !st.Mode().IsRegular():
		return 0, errors.New("not a regular file")
	case st.Size() > copyFileMax:
		return 0, fmt.Errorf("%d bytes, over %d", st.Size(), copyFileMax)
	case st.Size() > room:
		return 0, errors.New("over the total")
	}
	data, err := io.ReadAll(io.LimitReader(in, copyFileMax+1))
	if err != nil {
		return 0, err
	}
	return int64(len(data)), writeFile(dst, data)
}

// writeFile writes data to path, mode 0600, through a temp file.
func writeFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readHandoff reads a saved handoff: its header and its body.
func readHandoff(dir string) (map[string]string, string, error) {
	data, err := os.ReadFile(filepath.Join(dir, handoffFile))
	if err != nil {
		return nil, "", err
	}
	head, body, ok := bytes.Cut(data, []byte("\n\n"))
	if !ok {
		return nil, "", errors.New("no header")
	}
	h := map[string]string{}
	for l := range strings.SplitSeq(string(head), "\n") {
		if k, v, ok := strings.Cut(l, ": "); ok {
			h[k] = v
		}
	}
	return h, strings.TrimRight(string(body), "\n"), nil
}

// HandoffContext is the text a new session of the pane starts with: the
// handoff the cycle's clear made it for, once; "" for any other start.
func (e *Env) HandoffContext(ctx context.Context, a Agent, payload []byte) (string, error) {
	h, ok := a.(Handoffer)
	hr, ok2 := a.(HookReader)
	if !ok || !ok2 || e.Pane == "" {
		return "", nil
	}
	ev, ok, err := hr.ReadHook(payload)
	if err != nil || !ok || ev.Kind != SessionStart || !ev.Clear {
		return "", err
	}
	defer e.lock(ctx)()
	o, err := e.handoffOptsOf(ctx, e.Pane)
	if err != nil || o.dir == "" || (o.state != handoffClearing && o.newSession != ev.SessionID) {
		return "", err
	}
	if err := e.paneOpts(ctx, map[string]string{optHandoffDir: ""}); err != nil {
		return "", err
	}
	head, body, err := readHandoff(o.dir)
	if err != nil {
		return "", err
	}
	text := deliveryIntro + body
	if typed, err := strconv.ParseInt(head[headTyped], 10, 64); err == nil {
		if t, ok := h.HandoffTurn(head[headTranscript], time.UnixMilli(typed)); ok && t.After {
			text += fmt.Sprintf(lateTurn, head[headTranscript])
		}
	}
	e.logf("handoff %s: delivered %s to %s", e.Pane, o.dir, ev.SessionID)
	return text, nil
}

// LeftPane tells the watcher of pane that the user left it: an armed
// handoff of a full context waits for that.
func (e *Env) LeftPane(pane string) { e.wake(pane, wakeLook) }

// HandoffUndo leaves the pane's session for the one its last cycle handed
// off from, typed into the agent's input box while it idles there.
func (e *Env) HandoffUndo(ctx context.Context, a Agent) error {
	ri, ok := a.(ResumeInputer)
	if !ok {
		return fmt.Errorf("%s cannot go back to a session in its own process", a.Name())
	}
	defer e.lock(ctx)()
	o, err := e.handoffOptsOf(ctx, e.Pane)
	if err != nil {
		return err
	}
	if o.from == "" {
		return errors.New("no handoff to undo in this pane")
	}
	l, err := e.readLive(ctx)
	if err != nil {
		return err
	}
	pid := firstAgentBelow(l.panePid, e.Registry.ProcessNames(), processTree())
	if pid <= 0 {
		return ErrNoAgentRuns
	}
	if n, ok := a.(Namer); ok {
		screen, err := e.Tmux.Output(ctx, "capture-pane", "-p", "-e", "-t", e.Pane)
		if err != nil {
			return err
		}
		if !n.Ready(pid, l.session, screen, e.getenv) {
			return errors.New("the agent is not idle at an empty input box")
		}
	}
	if _, err := e.Tmux.Run(ctx, "send-keys", "-t", e.Pane, "-l", ri.ResumeInput(o.from), ";",
		"send-keys", "-t", e.Pane, "Enter", ";",
		"set-option", "-pu", "-t", e.Pane, OptHandoffFrom, ";",
		"set-option", "-pu", "-t", e.Pane, optHandoffNew); err != nil {
		return err
	}
	e.logf("handoff %s: undone: back to %s", e.Pane, o.from)
	return e.Core.Report(ctx, e.Pane, attention.Label{Source: HandoffSource})
}
