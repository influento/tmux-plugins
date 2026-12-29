package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
)

// An agent runs under its window's name (Namer). The launcher starts it
// under the window's name, or, in a window tmux names (automatic-rename),
// under `<repo>-<agent>`, which the window then takes as a name an agent
// gave it. A rename of the window renames the running agent: the
// window-renamed hook puts the new name on the pane (Renamed), and the
// pane's watcher types it into the agent once it idles at an empty input
// box (typeName). No two agents, and no agent and another window, share a
// name: the later one gets -2, -3. The window's name is the name of the
// agent that held the window first (@agent_holds); another agent split
// into the window gets a number.

// nameRow is one pane and its window, as names are read.
type nameRow struct {
	window, windowName, pane, name, given string
	auto, holds                           bool
}

// nameTable is every pane of the server, each once.
type nameTable []nameRow

func (e *Env) names(ctx context.Context) (nameTable, error) {
	format := strings.Join([]string{"#{window_id}", "#{window_name}", "#{pane_id}", "#{" + OptName + "}", "#{automatic-rename}", "#{" + OptNameGiven + "}", "#{" + optHolds + "}"}, "\x1f")
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", format)
	if err != nil {
		return nil, err
	}
	var t nameTable
	seen := map[string]bool{}
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(l, "\x1f", 7)
		if len(f) < 7 || seen[f[2]] { // a linked window lists its panes again
			continue
		}
		seen[f[2]] = true
		t = append(t, nameRow{window: f[0], windowName: f[1], pane: f[2], name: f[3], auto: f[4] == "1", given: f[5], holds: f[6] == "1"})
	}
	return t, nil
}

// taken reports whether another window, or the agent of another pane,
// has name.
func (t nameTable) taken(name, pane, window string) bool {
	for _, r := range t {
		if (r.window != window && r.windowName == name) || (r.pane != pane && r.name == name) {
			return true
		}
	}
	return false
}

// free is want, or want with the first number that makes it free.
func (t nameTable) free(want, pane, window string) string {
	name := want
	for n := 2; t.taken(name, pane, window); n++ {
		name = want + "-" + strconv.Itoa(n)
	}
	return name
}

// row is pane's row.
func (t nameTable) row(pane string) (nameRow, bool) {
	for _, r := range t {
		if r.pane == pane {
			return r, true
		}
	}
	return nameRow{}, false
}

// held reports whether the agent of another pane holds window's name.
func (t nameTable) held(pane, window string) bool {
	for _, r := range t {
		if r.window == window && r.pane != pane && r.holds {
			return true
		}
	}
	return false
}

// nameRun picks the name the launcher starts the pane's agent under: the
// one its arguments give, else its window's, else the name the session it
// resumes gave its window, else `<project>-<agent>`, made free. The pane's
// window takes it, unless another agent's pane holds the window. When
// givenAtStart is true (Namer), OptNameGiven is set immediately; otherwise
// (SessionRenamer) it is left empty until a hook syncs the name to the
// agent. The caller holds the lock.
func (e *Env) nameRun(ctx context.Context, a Agent, given, resume, project string, givenAtStart bool) (string, error) {
	l, err := e.readLive(ctx)
	if err != nil {
		return "", err
	}
	t, err := e.names(ctx)
	if err != nil {
		return "", err
	}
	r, ok := t.row(e.Pane)
	if !ok {
		return "", errors.New("the pane is gone")
	}
	want := given
	if want == "" && !l.autoRename {
		want = l.windowName
	}
	if want == "" {
		want = e.recordedTitle(a.Name(), resume)
	}
	if want == "" {
		want = project + "-" + a.Name()
	}
	name := t.free(want, e.Pane, r.window)
	opts := map[string]string{OptName: name}
	if givenAtStart {
		opts[OptNameGiven] = name
	}
	if t.held(e.Pane, r.window) {
		return name, e.paneOpts(ctx, opts)
	}
	opts[optHolds] = "1"
	if err := e.paneOpts(ctx, opts); err != nil {
		return "", err
	}
	if name == l.windowName && !l.autoRename {
		return name, nil
	}
	if l.autoRename || l.title == l.windowName {
		// A name an agent gave: it goes when the run ends.
		if err := e.applyTitle(ctx, name); err != nil {
			return "", err
		}
		return name, e.paneOpts(ctx, map[string]string{optNamed: name})
	}
	_, err = e.Tmux.Run(ctx, renameWindow(r.window, name)...)
	return name, err
}

// AgentNamed is the pane whose agent runs under name, or will once it is
// typed in; "" for none. A launcher would give a window of that name a
// number.
func (e *Env) AgentNamed(ctx context.Context, name string) (string, error) {
	t, err := e.names(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range t {
		if name != "" && r.name == name {
			return r.pane, nil
		}
	}
	return "", nil
}

// projectName is the repository of the checkout h in the folder dir the
// launcher runs in, the main checkout's name in a worktree too; outside git,
// its folder's name.
func projectName(dir string, h git.Head) string {
	if h.Repo != "" {
		return h.Repo
	}
	if dir == "" {
		return "agent"
	}
	return filepath.Base(dir)
}

// Renamed gives the agents of window its new name: the agent that holds
// the window the name, the others the name with a number; with none, the
// first agent pane takes the window. A name another window has
// renames the window too, which runs this again. The watcher of each pane
// whose agent's name is not typed in yet looks again: also when the user
// leaves the pane (pane-focus-out), which can leave a draft behind. A
// window tmux names keeps its agents' names: tmux renames it after the
// programs that run in it. So does a window named nothing.
func (e *Env) Renamed(ctx context.Context, window string) error {
	defer e.lock(ctx)()
	t, err := e.names(ctx)
	if err != nil {
		return err
	}
	var agents []int // the window's agent rows, the holder first
	for i, r := range t {
		if r.window != window || r.name == "" {
			continue
		}
		if r.auto || r.windowName == "" {
			return nil // names no agent
		}
		if r.holds {
			agents = append([]int{i}, agents...)
		} else {
			agents = append(agents, i)
		}
	}
	for n, i := range agents {
		r := t[i]
		name := t.free(r.windowName, r.pane, window)
		opts := map[string]string{}
		if n == 0 {
			if name != r.windowName {
				if _, err := e.Tmux.Run(ctx, renameWindow(window, name)...); err != nil {
					return err
				}
			}
			e.boxEnv().RenameWindow(ctx, window, name)
			if !r.holds {
				opts[optHolds] = "1"
			}
		}
		if name != r.name {
			opts[OptName] = name
			t[i].name = name
			e.debugf("rename %s: %s to %s", r.pane, r.name, name)
		}
		if err := e.optsOf(ctx, r.pane, opts); err != nil {
			return err
		}
		if name != r.given {
			e.wake(r.pane, wakeLook)
		}
	}
	return nil
}

// A rename waits for a pause in the user's keys in the pane, so a key
// pressed as the rename is typed never joins it: the rename of the window
// is keys too. tmux keeps a client's last key in whole seconds.
const (
	keyPause   = 2 * time.Second // since the last key of a client that shows the pane
	pauseRetry = time.Second     // when a look waits out the pause
	// startTime is how long an agent mostly takes to draw its input box: no
	// event tells of the box, so what waits for it looks again.
	startTime = 10 * time.Second
)

// typeName types the pane's new name into its agent, once it takes text.
// Until then the name waits on the pane: each look tries again, and a look
// that waits on the pause in the keys alone, or on an agent that starts, asks
// for another. The caller holds the lock.
func (e *Env) typeName(ctx context.Context, w *watchState, l live) error {
	n, ok := w.a.(spec.Namer)
	if !ok || l.name == "" || l.name == l.nameGiven || w.process <= 0 || e.busy(l) {
		return nil
	}
	text := n.RenameInput(l.name)
	why, err := e.typeIn(ctx, w.a, w.process, l, text, nil, "set-option", "-p", "-t", e.Pane, OptNameGiven, l.name)
	switch {
	case err != nil:
		return err
	case why == whyKeys, why == whyReady && time.Since(w.processAt) < startTime:
		w.again.Reset(pauseRetry)
	case why != "":
		e.debugf("rename %s to %s: %s", e.Pane, l.name, why)
	default:
		e.debugf("rename %s: typed %q", e.Pane, text)
		e.emitFor(l, events.Event{Kind: events.Renamed, From: l.nameGiven, To: l.name})
	}
	return nil
}

// syncSessionName pushes the pane's @agent_name to a SessionRenamer agent
// whenever it differs from @agent_name_given (initial SessionStart and any
// later tmux window rename). l is the pane after the event; only a
// session's start changes a name. The caller holds the lock.
func (e *Env) syncSessionName(ctx context.Context, a Agent, ev spec.Event, l live) {
	sr, ok := a.(spec.SessionRenamer)
	if !ok || ev.By != "" || (ev.Kind != spec.SessionStart && ev.Kind != spec.Working && ev.Kind != spec.TurnEnd) {
		return
	}
	session := ev.SessionID
	if session == "" {
		session = l.session
	}
	if session == "" || l.name == "" || l.name == l.nameGiven {
		return
	}
	renamed, err := sr.RenameSession(ctx, session, l.name, e.getenv)
	if err != nil {
		e.logf("rename %s to %s: %v", e.Pane, l.name, err)
		return
	}
	if !renamed {
		return
	}
	if err := e.paneOpts(ctx, map[string]string{OptNameGiven: l.name}); err != nil {
		e.logf("rename %s: record %s: %v", e.Pane, l.name, err)
		return
	}
	e.debugf("rename %s: session %s -> %q", e.Pane, session, l.name)
	e.emitFor(l, events.Event{Kind: events.Renamed, Session: session, From: l.nameGiven, To: l.name})
}

// Why the agent takes no text now (typeIn).
const (
	whyMode  = "the pane is in a mode"
	whyReady = "the agent is not idle at an empty input box"
	whyKeys  = "a key in the pane just now"
	// whyClosing: the agent asked to close its window, which closes once
	// its turn ends; text typed in would start work no one sees.
	whyClosing = "the window closes at the end of the turn"
	// whyControl: no later look can type the text either.
	whyControl = "the text has a control character"
)

// typeIn types text into the input box of the pane's agent, process pid,
// and sends it with Enter: the one place that types into an agent, but
// prompt. It types only where readyFor sees nothing in the way, and no
// control character: the agent would act on one as it arrives. Else why
// says what is in the way. before runs when nothing is, and its error
// stops the typing. The tmux commands first run in one list with the keys,
// before them. The caller holds the lock.
func (e *Env) typeIn(ctx context.Context, a Agent, pid int, l live, text string, before func() error, first ...string) (why string, err error) {
	if strings.ContainsFunc(text, unicode.IsControl) {
		return whyControl, nil
	}
	if why, err := e.readyFor(ctx, a, pid, l); why != "" || err != nil {
		return why, err
	}
	if before != nil {
		if err := before(); err != nil {
			return "", err
		}
	}
	return "", e.SendText(ctx, a, e.Pane, text, first...)
}

// readyFor says what keeps text typed into the input box of the pane's
// agent, process pid, from going in alone: it would join a draft, answer a
// dialog or queue behind a turn. Nothing ("") when the agent idles at an
// empty box, the pane is in no mode, and the user's keys there pause.
func (e *Env) readyFor(ctx context.Context, a Agent, pid int, l live) (why string, err error) {
	if l.closing {
		return whyClosing, nil
	}
	if pid <= 0 {
		return whyReady, nil
	}
	if l.inMode {
		return whyMode, nil
	}
	_, waits := awaitsSubagents(a, l)
	if n, ok := a.(spec.Namer); ok && !waits {
		screen, err := e.screen(ctx, e.Pane)
		if err != nil {
			return "", err
		}
		if !n.Ready(pid, l.session, screen, e.getenv) {
			return whyReady, nil
		}
	} else {
		if id, ok := a.(spec.Idler); ok && !waits && id.StatusFile(pid, e.getenv) != "" {
			if _, idle := id.IdleSince(ctx, pid, l.session, e.getenv); !idle {
				return whyReady, nil
			}
		}
		if dr, ok := a.(spec.DraftReader); ok {
			screen, err := e.screen(ctx, e.Pane)
			if err != nil {
				return "", err
			}
			if draft, ok := dr.Draft(screen); !ok || draft {
				return whyReady, nil
			}
		}
	}
	if typing, err := e.typing(ctx, e.Pane); err != nil || typing {
		return whyKeys, err
	}
	return "", nil
}

// errPasted is a failed SendText whose text is in the input box all the
// same, such as one whose reply from tmux came too late.
var errPasted = errors.New("the text was pasted")

// SendText pastes text into the input box of the agent in pane and presses
// Enter; the tmux commands first run in one list with that, before it. Keys
// sent one by one are no way: Claude Code takes a long burst for a paste,
// and the Enter in it for a new line (seen in 2.1.332). When a implements
// PrePasteKeyer, its keys are sent before paste-buffer. An error that is
// errPasted came after the paste.
func (e *Env) SendText(ctx context.Context, a Agent, pane, text string, first ...string) error {
	buf := NewPromptChannel() // a buffer name no other paste uses
	if err := e.Tmux.LoadBuffer(ctx, buf, []byte(text)); err != nil {
		return err
	}
	var args []string
	if len(first) > 0 {
		args = append(slices.Clone(first), ";")
	}
	if pk, ok := a.(spec.PrePasteKeyer); ok {
		if keys := pk.PrePasteKeys(); len(keys) > 0 {
			args = append(args, "send-keys", "-t", pane)
			args = append(args, keys...)
			args = append(args, ";")
		}
	}
	args = append(args,
		"paste-buffer", "-p", "-r", "-d", "-b", buf, "-t", pane, ";",
		"send-keys", "-t", pane, "Enter")
	if _, err := e.Tmux.Run(ctx, args...); err != nil {
		// paste-buffer -d deletes the buffer: one that is gone was pasted, and
		// one deleted here can't be any more, however late tmux gets to it.
		_, derr := e.Tmux.Run(context.WithoutCancel(ctx), "delete-buffer", "-b", buf)
		if te, ok := errors.AsType[*tmux.Error](derr); ok && strings.Contains(te.Stderr, "unknown buffer") {
			return fmt.Errorf("%w (%w)", err, errPasted)
		}
		return err
	}
	return nil
}

// screen is pane's screen, with its colours.
func (e *Env) screen(ctx context.Context, pane string) (string, error) {
	return e.Tmux.Output(ctx, "capture-pane", "-p", "-e", "-t", pane)
}

// typing reports whether a client that shows pane had a key within
// keyPause.
func (e *Env) typing(ctx context.Context, pane string) (bool, error) {
	out, err := e.Tmux.Output(ctx, "list-clients", "-F", "#{pane_id}\x1f#{client_activity}")
	if err != nil {
		return false, err
	}
	now := e.now().Unix()
	for l := range strings.SplitSeq(out, "\n") {
		shown, at, ok := strings.Cut(l, "\x1f")
		if !ok || shown != pane {
			continue
		}
		if sec, err := strconv.ParseInt(at, 10, 64); err == nil && now-sec < int64(keyPause/time.Second) {
			return true, nil
		}
	}
	return false, nil
}

// applyTitle names the pane's window and marks the name as an agent's.
func (e *Env) applyTitle(ctx context.Context, title string) error {
	_, err := e.Tmux.Run(ctx, append(renameWindow(e.Pane, title), ";",
		"set-option", "-w", "-t", e.Pane, OptTitle, title)...)
	return err
}

// renameWindow is the command that names target's window name as it is:
// rename-window reads a leading - as a flag, and expands # as a format.
func renameWindow(target, name string) []string {
	return []string{"rename-window", "-t", target, "--", strings.ReplaceAll(name, "#", "##")}
}

// releaseTitle gives the window of pane back to tmux when its name is
// still the title the pane's agent set.
func (e *Env) releaseTitle(ctx context.Context, pane string, l live) error {
	if l.named == "" || l.title != l.named {
		return nil
	}
	args := []string{"set-option", "-wu", "-t", pane, OptTitle}
	if l.windowName == l.named {
		args = append(args, ";", "set-option", "-w", "-t", pane, "automatic-rename", "on")
	}
	_, err := e.Tmux.Run(ctx, args...)
	return err
}
