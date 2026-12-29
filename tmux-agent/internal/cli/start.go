package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// contractVersion is the version of the JSON that start and close print
// for tools: a field's meaning changes only with it.
const contractVersion = 1

// optRepoRoot is the folder whose group folders hold the repositories
// that start --repo names.
const optRepoRoot = "@agent_repo_root"

// startedJSON is what `start --json` prints.
type startedJSON struct {
	Version      int    `json:"version"`
	Pane         string `json:"pane"`
	Window       string `json:"window"`
	Session      string `json:"session"`
	Name         string `json:"name,omitempty"`
	Agent        string `json:"agent"`
	AgentSession string `json:"agent_session,omitempty"`
	// Task is the task the window is bound to (--task).
	Task *taskJSON `json:"task,omitempty"`
}

// start opens a window that runs an agent through the launcher, and
// returns once the agent is ready. It prints the new pane, or with --json
// what it opened.
func (a *app) start(args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o startOpts
	fs.StringVar(&o.name, "name", "", "")
	fs.StringVar(&o.cwd, "cwd", "", "")
	fs.StringVar(&o.repo, "repo", "", "")
	fs.BoolVar(&o.noOwner, "no-owner", false, "")
	fs.StringVar(&o.session, "session", "", "")
	fs.BoolVar(&o.focus, "focus", false, "")
	timeout := fs.Duration("timeout", 30*time.Second, "")
	asJSON := fs.Bool("json", false, "")
	tf := addTaskFlags(fs)
	err := fs.Parse(args)
	badRepo := o.repo != "" && (o.cwd != "" || !validRepoName(o.repo))
	if err != nil || fs.NArg() == 0 || *timeout <= 0 || badRepo {
		return errUsage
	}
	if o.task, o.bind, err = tf.task(); err != nil {
		return exitWith(exitUsage, "%v", err)
	}
	o.agent, o.args = fs.Arg(0), fs.Args()[1:]
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	opened, err := a.startAgent(ctx, o, *timeout)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(opened)
	}
	_, err = fmt.Fprintln(a.stdout, opened.Pane)
	return err
}

// startOpts is what start opens: the agent, its arguments, and the
// window's name, folder, session, owner and task.
type startOpts struct {
	agent                    string
	args                     []string
	name, cwd, repo, session string
	noOwner, focus           bool
	// numbered: a name in use is no error, as the launcher gives the window
	// the next free one (NAME-2).
	numbered bool
	schedule string // the schedule it starts for, or ""
	task     store.Task
	bind     bool
}

// startAgent opens the window of o, and waits up to timeout, ctx's
// deadline, for its agent to be ready. An error ends start with its code.
func (a *app) startAgent(ctx context.Context, o startOpts, timeout time.Duration) (startedJSON, error) {
	ag := a.reg.Get(o.agent)
	target, err := a.startTarget(ctx, o.session)
	if err != nil {
		return startedJSON{}, err
	}
	var dir string
	if o.repo != "" {
		if dir, err = a.repoDir(ctx, o.repo); err != nil {
			return startedJSON{}, exitWith(exitNoRepo, "%v", err)
		}
	} else if dir, err = a.startDir(o.cwd); err != nil {
		return startedJSON{}, err
	}
	if o.name != "" && !o.numbered {
		w, err := a.windowNamed(ctx, o.name)
		if err != nil {
			return startedJSON{}, err
		}
		if w != "" {
			if o.bind {
				// The window is open (a demo opened again): it joins the
				// task, as a new one would.
				task, created, err := a.openTask(o.task)
				if err != nil {
					return startedJSON{}, err
				}
				if err := a.bindWindow(ctx, task, w); err != nil {
					if created {
						_, _ = a.env.Store.DeleteTask(task.Source, task.ID)
					}
					return startedJSON{}, err
				}
			}
			return startedJSON{}, exitWith(exitNameInUse, "a window %s is open: %s", o.name, w)
		}
		p, err := a.env.AgentNamed(ctx, o.name)
		if err != nil {
			return startedJSON{}, err
		}
		if p != "" {
			return startedJSON{}, exitWith(exitNameInUse, "an agent named %s runs in %s", o.name, p)
		}
	}
	var owner map[string]string
	owned := false
	if !o.noOwner {
		if owner, owned, err = a.env.OwnerFor(ctx, a.getenv("TMUX_PANE")); err != nil {
			return startedJSON{}, err
		}
	}
	channel := agent.NewStartChannel()
	opts := []string{"-e", agent.StartEnv + "=" + channel}
	if !o.focus {
		opts = append(opts, "-d")
	}
	if o.name != "" {
		opts = append(opts, "-n", strings.ReplaceAll(o.name, "#", "##")) // a format
	}
	opened, err := a.openWindow(ctx, target, dir, ag, o.args, opts...)
	if err != nil {
		return startedJSON{}, err
	}
	opened.Name = o.name
	closeOpened := func() {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = a.closeWindow(cleanCtx, window{id: opened.Window, session: opened.Session, name: opened.Name})
	}
	if o.schedule != "" {
		if err := a.env.MarkScheduled(ctx, opened.Pane, o.schedule); err != nil {
			closeOpened()
			return startedJSON{}, err
		}
	}
	if owned {
		if err := a.env.Own(ctx, opened.Pane, owner); err != nil {
			closeOpened()
			return startedJSON{}, err
		}
	}
	var task store.Task
	if o.bind {
		// Before the agent's session starts, which notes the task in its
		// record: the agent takes far longer to start than this call.
		var created bool
		if task, created, err = a.openTask(o.task); err != nil {
			closeOpened()
			return startedJSON{}, err
		}
		if err := a.env.BindTask(ctx, task, []string{opened.Pane}); err != nil {
			if created {
				_, _ = a.env.Store.DeleteTask(task.Source, task.ID)
			}
			closeOpened()
			return startedJSON{}, err
		}
		opened.Task = taskOf(task)
	}

	waitErr := a.tmux.WaitFor(ctx, channel)
	// The wait used the time; what follows gets its own.
	readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelRead()
	if waitErr != nil {
		// No one waits now: a late start of the session signals nothing.
		_ = agent.GiveUpStart(readCtx, a.tmux, opened.Pane, channel) // the pane may be gone
		if ctx.Err() != nil {
			return startedJSON{}, fmt.Errorf("%s in %s is not ready after %s", ag.Name(), opened.Pane, timeout)
		}
		return startedJSON{}, waitErr
	}
	got, err := a.env.StartedIn(readCtx, opened.Pane)
	if err != nil {
		return startedJSON{}, err
	}
	if got.Session == "" && !got.Running {
		return startedJSON{}, fmt.Errorf("%s in %s ended before it was ready%s", ag.Name(), opened.Pane, when(got.Reason))
	}
	opened.AgentSession = got.Session
	ev := events.Event{Kind: events.AgentStarted, Pane: opened.Pane, Window: got.Window, Agent: ag.Name(), Session: got.Session, From: owner[attention.OptOwnerName]}
	if o.bind {
		ev.Task = task.Key()
	}
	a.emit(ev)
	return opened, nil
}

// openWindow opens a window at target, in dir, that runs the agent with
// args through the launcher; opts are more options of new-window. It does
// not wait for the agent.
func (a *app) openWindow(ctx context.Context, target, dir string, ag agent.Agent, args []string, opts ...string) (startedJSON, error) {
	sh, _, err := a.tmux.Option(ctx, "-g", "", "default-shell")
	if err != nil {
		return startedJSON{}, err
	}
	cmd := append([]string{
		"new-window", "-P", "-F", "#{pane_id}\x1f#{window_id}\x1f#{session_name}", "-t", target,
		"-c", strings.ReplaceAll(dir, "#", "##"),
	}, opts...) // -c is a format
	// The launcher is the pane's first process, so tmux names the pane
	// after the agent; then it leaves a login shell, as an agent typed into
	// a shell would.
	cmd = append(cmd, a.self, "run", thenShellFlag, cmp.Or(sh, "/bin/sh"), ag.Name())
	out, err := a.tmux.Output(ctx, append(cmd, args...)...)
	if err != nil {
		return startedJSON{}, err
	}
	f := strings.SplitN(out, "\x1f", 3)
	if len(f) != 3 {
		return startedJSON{}, fmt.Errorf("new-window printed %q", out)
	}
	return startedJSON{Version: contractVersion, Pane: f[0], Window: f[1], Session: f[2], Agent: ag.Name()}, nil
}

// bindWindow binds the panes of a window to the task.
func (a *app) bindWindow(ctx context.Context, t store.Task, window string) error {
	out, err := a.tmux.Output(ctx, "list-panes", "-t", window, "-F", "#{pane_id}")
	if err != nil {
		return err
	}
	return a.env.BindTask(ctx, t, strings.Fields(out))
}

// when is a reason as the end of a sentence.
func when(reason string) string {
	if reason == "" {
		return ""
	}
	return ": " + reason
}

// startTarget is the session a start opens its window in: the one named,
// else the caller's.
func (a *app) startTarget(ctx context.Context, session string) (string, error) {
	if session != "" {
		return "=" + session + ":", nil
	}
	pane := a.getenv("TMUX_PANE")
	if pane == "" {
		return "", errors.New("not inside tmux: pass --session")
	}
	id, err := a.tmux.Display(ctx, pane, "#{session_id}")
	if err != nil {
		return "", err
	}
	return id + ":", nil
}

// startDir is the folder the agent starts in: the one given, else the
// caller's.
func (a *app) startDir(dir string) (string, error) {
	if dir == "" {
		return os.Getwd()
	}
	dir, err := filepath.Abs(expandHome(dir, a.getenv("HOME")))
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("no folder %s", dir)
	}
	return dir, nil
}

// validRepoName is a name --repo takes: one folder's name.
func validRepoName(name string) bool {
	return name != "." && name != ".." && !strings.ContainsRune(name, '/')
}

// repoDir is the git repository name in a group folder of the repo root:
// <root>/<group>/<name>. None, or two, is an error that says where it
// looked.
func (a *app) repoDir(ctx context.Context, name string) (string, error) {
	root, _, err := a.tmux.Option(ctx, "-g", "", optRepoRoot)
	if err != nil {
		return "", err
	}
	if root == "" {
		return "", fmt.Errorf("--repo needs the tmux option %s, the folder of the group folders", optRepoRoot)
	}
	root = expandHome(root, a.getenv("HOME"))
	groups, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("%s: %w", optRepoRoot, err)
	}
	var found []string
	for _, g := range groups {
		dir := filepath.Join(root, g.Name(), name)
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			found = append(found, dir)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no repository %s in a group folder of %s", name, root)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%d repositories %s: %s", len(found), name, strings.Join(found, ", "))
}

// window is one window of the server.
type window struct {
	id, session, name string
	closing           string // closingTurnEnd for one that closes later
}

// closingTurnEnd says that a window closes at the end of its agent's turn.
const closingTurnEnd = "turn-end"

func (w window) json() windowJSON { return windowJSON{w.id, w.session, w.name, w.closing} }

// windows lists every window of the server.
func (a *app) windows(ctx context.Context) ([]window, error) {
	out, err := a.tmux.Output(ctx, "list-windows", "-a", "-F", "#{window_id}\x1f#{session_name}\x1f#{window_name}")
	if err != nil {
		return nil, err
	}
	// A linked or grouped window is listed once per session.
	var ws []window
	seen := map[string]bool{}
	for l := range strings.SplitSeq(out, "\n") {
		if f := strings.SplitN(l, "\x1f", 3); len(f) == 3 && !seen[f[0]] {
			seen[f[0]] = true
			ws = append(ws, window{id: f[0], session: f[1], name: f[2]})
		}
	}
	return ws, nil
}

// windowNamed is the id of a window with the name, or "".
func (a *app) windowNamed(ctx context.Context, name string) (string, error) {
	ws, err := a.windows(ctx)
	if err != nil {
		return "", err
	}
	for _, w := range ws {
		if w.name == name {
			return w.id, nil
		}
	}
	return "", nil
}

// closedJSON is what `close --json` prints.
type closedJSON struct {
	Version int          `json:"version"`
	Closed  []windowJSON `json:"closed"`
}

type windowJSON struct {
	Window  string `json:"window"`
	Session string `json:"session"`
	Name    string `json:"name"`
	Closing string `json:"closing,omitempty"`
}

// closeWindows closes every window with one of the names, in any session,
// as the panel's kill does. The caller's own window goes last: closing it
// ends the caller. It prints each window it closed, or with --json all of
// them; a name no window has is no error.
func (a *app) closeWindows(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("close", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 {
		return errUsage
	}
	ws, err := a.windows(ctx)
	if err != nil {
		return err
	}
	var named []window
	for _, w := range ws {
		if slices.Contains(fs.Args(), w.name) {
			named = append(named, w)
		}
	}
	return a.closeThese(ctx, named, func(closed []window) error { return a.printClosed(closed, *asJSON) })
}

// closeThese closes the windows, as the panel's kill does, the caller's
// own last: closing it ends the caller. Before that one, it gives show
// what it closes, the caller's window included. Run by its pane's agent
// (a tool call), the caller's window closes at the end of the agent's
// turn (attention.OptClosing): closing it now would kill the agent
// mid-turn, and what it does after.
func (a *app) closeThese(ctx context.Context, ws []window, show func([]window) error) error {
	pane, own, panePid := a.getenv("TMUX_PANE"), "", 0
	if pane != "" {
		// A pane that is gone expands to nothing: nothing of it to keep. A
		// failed look closes nothing, as it may be the caller's own window.
		out, err := a.tmux.Display(ctx, pane, "#{window_id} #{pane_pid}")
		if err != nil {
			return err
		}
		id, pid, _ := strings.Cut(out, " ")
		own = id
		panePid, _ = strconv.Atoi(pid) // 0 matches no pane
	}
	var others, last []window
	seen := map[string]bool{}
	for _, w := range ws {
		if seen[w.id] {
			continue
		}
		seen[w.id] = true
		if w.id == own {
			last = append(last, w)
		} else {
			others = append(others, w)
		}
	}
	var closed []window
	for _, w := range others {
		if err := a.closeWindow(ctx, w); err != nil {
			return err
		}
	}
	if len(others) > 0 {
		// A window the core keeps (the last session's) is not closed.
		ws, err := a.windows(ctx)
		if err != nil {
			return err
		}
		for _, w := range others {
			if !slices.ContainsFunc(ws, func(x window) bool { return x.id == w.id }) {
				closed = append(closed, w)
				a.closedLine(w)
			}
		}
	}
	atTurnEnd := len(last) > 0 && a.env.CallerInAgent(panePid)
	if atTurnEnd {
		for i := range last {
			last[i].closing = closingTurnEnd
		}
		at := strconv.FormatInt(time.Now().UnixMilli(), 10)
		if _, err := a.tmux.Run(ctx, "set-option", "-p", "-t", pane, attention.OptClosing, at); err != nil {
			return err
		}
	}
	// The caller's window: what it closes is said first, since it ends
	// the caller.
	if err := show(append(closed, last...)); err != nil {
		return err
	}
	if atTurnEnd {
		return nil
	}
	for _, w := range last {
		// Before: the caller's process ends with its window.
		a.closedLine(w)
		if err := a.closeWindow(ctx, w); err != nil {
			return err
		}
	}
	return nil
}

// closedLine writes the event of the window w closed.
func (a *app) closedLine(w window) {
	a.emit(events.Event{Kind: events.AgentClosed, Window: w.name})
}

// closingWait is how long closing waits for the hook that started it.
const closingWait = 5 * time.Second

// closingCommand is what spawnClosing starts: closing, once the hook that
// started it, if any, exited.
func (a *app) closingCommand(ctx context.Context, args []string) error {
	if len(args) != 1 && len(args) != 2 {
		return errUsage
	}
	if len(args) == 2 {
		pid, err := strconv.Atoi(args[1])
		if err != nil {
			return errUsage
		}
		wait, cancel := context.WithTimeout(ctx, closingWait)
		agent.WaitExit(wait, pid)
		cancel()
	}
	return a.closing(ctx, args[0])
}

// closing closes the window of a pane marked attention.OptClosing, which
// spawnClosing starts once its turn ended. A pane that works again, its
// mark not past the deadline, started a new turn meanwhile (while closing
// waited for the hook): that turn's end closes it. The mark goes first:
// two closings of one pane close it once.
func (a *app) closing(ctx context.Context, pane string) error {
	out, err := a.tmux.Output(ctx, "display-message", "-p", "-t", pane,
		"#{"+attention.OptClosing+"}\x1f#{@attention}\x1f#{window_id}\x1f#{session_name}\x1f#{window_name}")
	if err != nil {
		return ignoreGone(err)
	}
	f := strings.SplitN(strings.TrimSpace(out), "\x1f", 5)
	if len(f) < 5 || f[0] == "" || f[2] == "" { // no mark, or the pane is gone
		return nil
	}
	if attention.State(f[1]) == attention.Working && !attention.PastDeadline(f[0], time.Now()) {
		return nil
	}
	if _, err := a.tmux.Run(ctx, "set-option", "-pu", "-t", pane, attention.OptClosing); err != nil {
		return ignoreGone(err)
	}
	a.tracef("closing: window %s of %s, its turn over", f[2], pane)
	w := window{id: f[2], session: f[3], name: f[4]}
	if err := a.closeWindow(ctx, w); err != nil {
		return ignoreGone(err)
	}
	ws, err := a.windows(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(ws, func(x window) bool { return x.id == w.id }) {
		a.closedLine(w) // not the last session's, which the core keeps
	}
	return nil
}

// ignoreGone drops an error that says only that the target is gone.
func ignoreGone(err error) error {
	if attention.IsGone(err) {
		return nil
	}
	return err
}

// windowSessions lists every session that holds window id, with sessions
// where it is the only window first so KillSession moves their clients
// before a kill-window from another session destroys them.
func (a *app) windowSessions(ctx context.Context, id string) ([]string, error) {
	out, err := a.tmux.Output(ctx, "list-windows", "-a", "-F", "#{window_id}\x1f#{session_name}\x1f#{session_windows}")
	if err != nil {
		return nil, err
	}
	var only, multi []string
	seen := map[string]bool{}
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(l, "\x1f", 3)
		if len(f) < 3 || f[0] != id || seen[f[1]] {
			continue
		}
		seen[f[1]] = true
		if f[2] == "1" {
			only = append(only, f[1])
		} else {
			multi = append(multi, f[1])
		}
	}
	return append(only, multi...), nil
}

func (a *app) closeWindow(ctx context.Context, w window) error {
	// Re-check which sessions still hold w.id before each pass: kill-window
	// destroys a shared window everywhere, and targeting a missing window ID
	// in another session falls back to that session's current window.
	attempted := map[string]bool{}
	for {
		sessions, err := a.windowSessions(ctx, w.id)
		if err != nil {
			return err
		}
		next := ""
		for _, s := range sessions {
			if !attempted[s] {
				next = s
				break
			}
		}
		if next == "" {
			return nil
		}
		attempted[next] = true
		target := "=" + next + ":" + w.id
		if err := a.evacuate(ctx, target); err != nil {
			if attention.IsGone(err) {
				continue
			}
			return err
		}
		if err := a.core.Kill(ctx, target); err != nil {
			if attention.IsGone(err) {
				continue
			}
			return err
		}
	}
}

func (a *app) printClosed(ws []window, asJSON bool) error {
	if asJSON {
		out := closedJSON{Version: contractVersion, Closed: []windowJSON{}}
		for _, w := range ws {
			out.Closed = append(out.Closed, w.json())
		}
		return json.NewEncoder(a.stdout).Encode(out)
	}
	for _, w := range ws {
		later := ""
		if w.closing != "" {
			later = " (closes at the end of the turn)"
		}
		if _, err := fmt.Fprintf(a.stdout, "%s %s%s\n", w.id, w.name, later); err != nil {
			return err
		}
	}
	return nil
}
