package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// fileAgent reads what its adapter would from a transcript that holds one
// JSON state; a file named after a subagent in the folder "subagents"
// beside it says the subagent ended.
type fileAgent struct{}

type fileState struct {
	Used, Limit int64
	Cut         time.Time
	Title       string
}

func (fileAgent) Name() string           { return "fakeagent" }
func (fileAgent) Command() string        { return "fakeagent" }
func (fileAgent) ProcessNames() []string { return []string{"fakeagent"} }

func (fileAgent) read(transcript string) fileState {
	var s fileState
	if data, err := os.ReadFile(transcript); err == nil {
		_ = json.Unmarshal(data, &s) // a write in progress reads as none
	}
	return s
}

func (f fileAgent) ContextUsed(transcript string) (int64, string, bool) {
	s := f.read(transcript)
	return s.Used, strconv.FormatInt(s.Limit, 10), s.Used > 0
}

func (fileAgent) ContextLimit(model, _, _ string, _ int64, _ func(string) string) int64 {
	limit, _ := strconv.ParseInt(model, 10, 64)
	return limit
}

func (f fileAgent) Interrupted(transcript string) (time.Time, bool) {
	s := f.read(transcript)
	return s.Cut, !s.Cut.IsZero()
}

func (f fileAgent) Title(transcript string) (string, bool) { return f.read(transcript).Title, true }

func (fileAgent) WatchedFiles(transcript string) []string {
	return []string{filepath.Join(filepath.Dir(transcript), "subagents")}
}

// fileStatus is fileAgent's file for its process: when it went idle in
// which session.
type fileStatus struct {
	Session string
	Idle    time.Time
}

func (fileAgent) StatusFile(pid int, getenv func(string) string) string {
	return filepath.Join(getenv("XDG_RUNTIME_DIR"), "status-"+strconv.Itoa(pid)+".json")
}

func (f fileAgent) IdleSince(_ context.Context, pid int, session string, getenv func(string) string) (time.Time, bool) {
	var s fileStatus
	data, err := os.ReadFile(f.StatusFile(pid, getenv))
	if err != nil || json.Unmarshal(data, &s) != nil || s.Session != session || s.Idle.IsZero() {
		return time.Time{}, false
	}
	return s.Idle, true
}

func (fileAgent) SubagentIDs(string) ([]string, error)                         { return nil, nil }
func (fileAgent) ReadSubagent(string, string) (spec.Subagent, error)           { return spec.Subagent{}, nil }
func (fileAgent) SubagentSessions(func(string) string) ([]SessionFiles, error) { return nil, nil }
func (fileAgent) SubagentSize(string, string) (int64, error)                   { return 0, nil }

func (fileAgent) SubagentEnded(transcript, id string) spec.Outcome {
	if _, err := os.Stat(filepath.Join(filepath.Dir(transcript), "subagents", id)); err == nil {
		return spec.OutcomeStopped
	}
	return ""
}

// A watcher keeps the pane live from what no hook tells: the context
// share, a turn cut short, a subagent stopped, a branch
// switched elsewhere and the runs the agent starts, which hold its turn
// until they end. It is the pane's only one, and it ends the session when
// the agent exits without a word.
func TestWatch(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()

	// The agent, a script named fakeagent run as fakeagent, starts a
	// nested run of one.
	leaf := filepath.Join(s.Dir, "leaf")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sleep, filepath.Join(leaf, "fakeagent")); err != nil {
		t.Fatal(err)
	}
	agentBin := filepath.Join(s.Dir, "fakeagent")
	write(t, agentBin, "#!/bin/sh\n"+leaf+"/fakeagent 600 &\nsleep 600\n")
	if err := os.Chmod(agentBin, 0o700); err != nil {
		t.Fatal(err)
	}
	// The agent is the pane's process, so tmux names the pane after it; the
	// pane stays when it exits.
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a fakeagent sh "+agentBin+"'")
	s.MustTmux(t, "set-option", "-w", "-t", pane, "remain-on-exit", "on")
	panePid, err := strconv.Atoi(s.Display(t, pane, "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"fakeagent"}
	var agentPid, runPid int
	tmuxtest.WaitFor(t, 5*time.Second, "the agent and its run", func() bool {
		tree := proc.ProcessTree()
		agentPid = proc.FirstAgentBelow(panePid, names, tree)
		if runs := proc.NestedProcs(panePid, names, tree); len(runs) == 1 {
			runPid = runs[0].PID
		}
		return agentPid > 0 && runPid > 0
	})

	dir := filepath.Join(s.Dir, "proj-a")
	gitDir := filepath.Join(dir, ".git")
	for _, d := range []string{filepath.Join(dir, "subagents"), gitDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(gitDir, "HEAD"), "main")
	transcript := filepath.Join(dir, sessionA+".jsonl")
	state := func(st fileState) {
		t.Helper()
		data, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		// Renamed into place, so a read never sees half of it.
		write(t, transcript+".tmp", string(data))
		if err := os.Rename(transcript+".tmp", transcript); err != nil {
			t.Fatal(err)
		}
	}
	st := fileState{Used: 20_000, Limit: 200_000}
	state(st)

	server := s.Display(t, pane, "#{pid}")
	getenv := func(k string) string {
		return map[string]string{"TMUX": s.Socket + "," + server + ",0", "XDG_RUNTIME_DIR": s.RuntimeDir}[k]
	}
	a := fileAgent{}
	var hooksRun atomic.Bool // the agent's other turn-end hooks
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
		OtherHooks: func([]string, int) bool { return hooksRun.Load() },
		Store:      &store.Store{Dir: s.StateHome},
		LockPath:   filepath.Join(s.RuntimeDir, "lock"),
		Getenv:     getenv,
		Git: func(_ context.Context, d string) (git.Head, error) {
			if d != dir {
				return git.Head{}, git.ErrNotARepo
			}
			head, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
			return git.Head{Branch: strings.TrimSpace(string(head)), Dir: gitDir}, err
		},
	}
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.SessionStart, SessionID: sessionA, Transcript: transcript, Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	show := func(format string) string { return s.Display(t, pane, format) }
	shows := func(what, format, want string) {
		t.Helper()
		tmuxtest.WaitFor(t, 5*time.Second, what, func() bool { return show(format) == want })
	}
	shows("the share at the start", "#{"+attention.OptContext+"}", "10")

	watchCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- e.Watch(watchCtx, a, agentPid) }()
	tmuxtest.WaitFor(t, 5*time.Second, "the watcher to take wakes", func() bool { return e.wake(pane, wakePing) })
	if err := e.Watch(ctx, a, agentPid); !errors.Is(err, ErrWatched) {
		t.Fatalf("a second watcher: %v, want ErrWatched", err)
	}
	shows("the nested run", "#{"+attention.OptNested+"}", "fakeagent")

	st.Used = 50_000
	state(st)
	shows("the share after a model call", "#{"+attention.OptContext+"}", "25")

	if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	if got := show("#{@attention}"); got != "working" {
		t.Fatalf("flag %q, want working", got)
	}
	st.Cut = time.Now().Add(time.Second)
	state(st)
	shows("the cut turn's flag gone", "#{@attention}", "")
	st.Cut = time.Time{}
	state(st)

	// Esc before the first token: only the file the agent keeps for its
	// process tells, and only of its own session, after the flag.
	status := func(st fileStatus) {
		t.Helper()
		data, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		path := a.StatusFile(agentPid, getenv)
		write(t, path+".tmp", string(data))
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	for i, idle := range []fileStatus{
		{Session: "another-session", Idle: time.Now().Add(time.Second)},
		{Session: sessionA, Idle: time.Now().Add(-time.Hour)},
	} {
		status(idle)
		share := 30 + i // a look after the status
		st.Used = int64(share) * st.Limit / 100
		state(st)
		shows("the share after the status", "#{"+attention.OptContext+"}", strconv.Itoa(share))
		if got := show("#{@attention}"); got != "working" {
			t.Fatalf("flag %q after %+v, want working", got, idle)
		}
	}
	status(fileStatus{Session: sessionA, Idle: time.Now().Add(time.Second)})
	shows("the idle turn's flag gone", "#{@attention}", "")

	// A turn that ends while the agent's other turn-end hooks run (a
	// review that runs an agent of its own) stays working until the
	// agent goes idle: a hook can take the turn on.
	status(fileStatus{Session: sessionA})
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	hooksRun.Store(true)
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.TurnEnd, SessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	hooksRun.Store(false)
	if got := show("#{@attention} #{" + optHeld + "}"); got != "working hook" {
		t.Fatalf("flag and hold %q after a turn end with hooks running, want working hook", got)
	}
	st.Used = 40 * st.Limit / 100
	state(st)
	shows("the share after the hooks' turn end", "#{"+attention.OptContext+"}", "40")
	if got := show("#{@attention}"); got != "working" {
		t.Fatalf("flag %q while the hooks run, want working", got)
	}
	// Idle: the hooks are over. The agent's nested run holds it now.
	status(fileStatus{Session: sessionA, Idle: time.Now().Add(time.Second)})
	shows("the turn held by the run once idle", "#{@attention} #{"+optHeld+"}", "working "+heldRuns)

	if err := e.Apply(ctx, a, spec.Event{Kind: spec.SubagentStart, SessionID: sessionA, By: "sub-a", Subagent: &spec.Subagent{ID: "sub-a"}}); err != nil {
		t.Fatal(err)
	}
	shows("the subagent", "#{"+attention.OptSubagents+"}", "sub-a")
	write(t, filepath.Join(dir, "subagents", "sub-a"), "")
	shows("the stopped subagent gone", "#{"+attention.OptSubagents+"}", "")

	write(t, filepath.Join(gitDir, "HEAD"), "topic")
	tmuxtest.WaitFor(t, 5*time.Second, "the new branch", func() bool { return strings.Contains(show("#{@labels}"), "topic") })

	if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	if err := e.paneOpts(ctx, map[string]string{optHeld: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(runPid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the run's end", func() bool {
		return show("#{"+attention.OptNested+"}|#{"+optHeld+"}|#{@attention}") == "||done"
	})

	if err := syscall.Kill(agentPid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("watch: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher outlived its agent")
	}
	if got := show("#{" + optAgent + "}|#{" + attention.OptContext + "}"); got != "|" {
		t.Errorf("agent|share = %q after the agent went, want the session ended", got)
	}
	if e.wake(pane, wakePing) {
		t.Error("a wake was taken after the watcher ended")
	}
}

// A hook tells the pane's watcher what may change what it follows; a
// session's end tells nothing.
func TestKeepWatched(t *testing.T) {
	dir, err := os.MkdirTemp("", "tw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	getenv := func(k string) string {
		return map[string]string{"TMUX": "/s,4242,0", "XDG_RUNTIME_DIR": dir}[k]
	}
	e := &Env{Getenv: getenv, Pane: "%3", Registry: NewRegistry(fileAgent{})}
	conn, release, err := listenWakes(watchSocket(getenv, "%3"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, tc := range []struct {
		kind spec.Kind
		want string
	}{
		{spec.SessionStart, wakeScan},
		{spec.Working, wakePing},
		{spec.NeedsInput, wakePing},
		{spec.SubagentStart, wakeScan},
		{spec.SubagentEnd, wakePing},
		{spec.TurnEnd, wakeScan},
		{spec.Compacted, wakeScan},
		{spec.SessionEnd, ""},
	} {
		e.keepWatched(fileAgent{}, spec.Event{Kind: tc.kind})
		buf := make([]byte, 16)
		_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, _ := conn.Read(buf)
		if got := string(buf[:n]); got != tc.want {
			t.Errorf("kind %v: wake %q, want %q", tc.kind, got, tc.want)
		}
	}
}

// tmux-init starts a watcher for each agent pane that has none, not for a
// one-turn run's pane or one with a live watcher.
func TestWatchAll(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	script := filepath.Join(s.Dir, "fakeagent")
	write(t, script, "#!/bin/sh\nsleep 600\n")
	agentPane := func(oneShot string) (string, int) {
		t.Helper()
		pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a fakeagent sh "+script+"'")
		s.MustTmux(t, "set-option", "-p", "-t", pane, optAgent, "fakeagent", ";", "set-option", "-p", "-t", pane, optOneShot, oneShot)
		pid, err := strconv.Atoi(s.Display(t, pane, "#{pane_pid}"))
		if err != nil {
			t.Fatal(err)
		}
		tmuxtest.WaitFor(t, 5*time.Second, "the agent", func() bool {
			return proc.FirstAgentBelow(pid, []string{"fakeagent"}, proc.ProcessTree()) == pid
		})
		return pane, pid
	}
	unwatched, pid := agentPane("")
	watched, _ := agentPane("")
	oneShot, _ := agentPane("1")
	s.MustTmux(t, "new-window", "-d") // no agent

	getenv := func(k string) string {
		return map[string]string{"TMUX": s.Socket + "," + s.Display(t, unwatched, "#{pid}") + ",0", "XDG_RUNTIME_DIR": s.RuntimeDir}[k]
	}
	_, release, err := listenWakes(watchSocket(getenv, watched))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var started []string
	e := &Env{
		Tmux: s.Client, Registry: NewRegistry(fileAgent{}), Getenv: getenv,
		Watcher: func(a Agent, pane string, pid int) {
			started = append(started, a.Name()+" "+pane+" "+strconv.Itoa(pid))
		},
	}
	if err := e.WatchAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"fakeagent " + unwatched + " " + strconv.Itoa(pid)}
	if strings.Join(started, ",") != strings.Join(want, ",") {
		t.Errorf("watchers started %q, want %q (one-shot pane %s)", started, want, oneShot)
	}
}

// failShare is a tmux that refuses the first write of the context share.
type failShare struct {
	attention.Tmux
	failed bool
}

func (f *failShare) Run(ctx context.Context, args ...string) (string, error) {
	if !f.failed && slices.Contains(args, attention.OptContext) {
		f.failed = true
		return "", errors.New("refused")
	}
	return f.Tmux.Run(ctx, args...)
}

// A look that fails still follows the transcript: the next model call
// shows, with no hook to wake the watcher.
func TestWatchFollowsAfterAFailedLook(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
	transcript := filepath.Join(s.Dir, sessionA+".jsonl")
	state := func(used int64) {
		t.Helper()
		data, err := json.Marshal(fileState{Used: used, Limit: 200_000})
		if err != nil {
			t.Fatal(err)
		}
		write(t, transcript, string(data))
	}
	state(20_000)
	getenv := func(k string) string {
		return map[string]string{"TMUX": s.Socket + "," + s.Display(t, pane, "#{pid}") + ",0", "XDG_RUNTIME_DIR": s.RuntimeDir}[k]
	}
	a := fileAgent{}
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
		Getenv: getenv,
		Git:    func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
	}
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.SessionStart, SessionID: sessionA, Transcript: transcript, Cwd: s.Dir}); err != nil {
		t.Fatal(err)
	}
	show := func() string { return s.Display(t, pane, "#{"+attention.OptContext+"}") }
	if got := show(); got != "10" {
		t.Fatalf("share at the start %q, want 10", got)
	}

	// A model call before the watcher starts: its first look reads it, and
	// fails to write it.
	state(50_000)
	e.Tmux = &failShare{Tmux: s.Client}
	failed := make(chan string, 1)
	e.Log = func(format string, args ...any) {
		select {
		case failed <- fmt.Sprintf(format, args...):
		default:
		}
	}
	watchCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- e.Watch(watchCtx, a, 0) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("watch: %v", err)
		}
	}()
	select {
	case msg := <-failed:
		if !strings.Contains(msg, "refused") {
			t.Fatalf("logged %q, want the refused write", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first look did not fail")
	}

	state(80_000)
	tmuxtest.WaitFor(t, 5*time.Second, "the share of the next call", func() bool { return show() == "40" })
}

// A session's transcript comes with its first prompt, after the session
// started: the watch reports it when it comes, and its writes from then
// on; another session's file beside it stays quiet.
func TestFollowANewTranscript(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, sessionA+".jsonl")
	files, err := newFileWatch()
	if err != nil {
		t.Fatal(err)
	}
	defer files.close()
	w := &watchState{a: fileAgent{}, files: files}
	w.follow(context.Background(), &Env{}, transcript, "")

	change := func(what string) {
		t.Helper()
		select {
		case p := <-files.changes:
			if p != dir && p != transcript {
				t.Fatalf("%s: change of %q", what, p)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no change", what)
		}
		for { // a write fires more than one event
			select {
			case <-files.changes:
			case <-time.After(50 * time.Millisecond):
				return
			}
		}
	}
	quiet := func(what string) {
		t.Helper()
		select {
		case p := <-files.changes:
			t.Fatalf("%s: change of %q, want none", what, p)
		case <-time.After(100 * time.Millisecond):
		}
	}
	write(t, filepath.Join(dir, "other.jsonl"), "{}")
	quiet("another session's file")
	write(t, transcript, "{}")
	change("the transcript's start")
	write(t, transcript, "{}")
	change("a write before the next look")
	w.follow(context.Background(), &Env{}, transcript, "")
	write(t, transcript, "{}")
	change("a write after it")
	write(t, filepath.Join(dir, "other.jsonl"), "{}")
	quiet("another session's file, the transcript there")
}

// Files not there yet that share a folder, the git folder too, each wake
// the watch when they come.
func TestFollowFilesInOneFolder(t *testing.T) {
	t.Parallel()
	const pid = 42
	a := fileAgent{}
	for _, name := range []string{sessionA + ".jsonl", "status-42.json", "HEAD"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			files, err := newFileWatch()
			if err != nil {
				t.Fatal(err)
			}
			defer files.close()
			e := &Env{
				Getenv: func(k string) string { return map[string]string{"XDG_RUNTIME_DIR": dir}[k] },
				Git:    func(context.Context, string) (git.Head, error) { return git.Head{Dir: dir}, nil },
			}
			w := &watchState{a: a, process: pid, files: files}
			w.follow(t.Context(), e, filepath.Join(dir, sessionA+".jsonl"), dir)

			write(t, filepath.Join(dir, "other"), "")
			quiet(t, files)
			write(t, filepath.Join(dir, name), "")
			changed(t, files, dir)
		})
	}
}

// A checkout git did not read in time is read again, with nothing else to
// wake the watcher, and a branch switched elsewhere then shows.
func TestWatchReadsASlowCheckoutAgain(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := t.Context()
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.Mkdir(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	head := filepath.Join(gitDir, "HEAD")
	write(t, head, "main")
	transcript := filepath.Join(dir, sessionA+".jsonl")
	write(t, transcript, "{}")
	tmuxEnv := s.Socket + "," + s.Display(t, pane, "#{pid}") + ",0"
	var slow atomic.Bool
	var reads atomic.Int32 // since slow
	a := fileAgent{}
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
		Getenv: func(k string) string {
			return map[string]string{"TMUX": tmuxEnv, "XDG_RUNTIME_DIR": s.RuntimeDir}[k]
		},
		Git: func(context.Context, string) (git.Head, error) {
			reads.Add(1)
			if slow.Swap(false) {
				return git.Head{}, errors.Join(git.ErrNotARepo, context.DeadlineExceeded)
			}
			branch, err := os.ReadFile(head)
			return git.Head{Branch: string(branch), Dir: gitDir}, err
		},
		gitRetry: 50 * time.Millisecond,
	}
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.SessionStart, SessionID: sessionA, Transcript: transcript, Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	reads.Store(0)
	slow.Store(true)
	watchCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- e.Watch(watchCtx, a, 0) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("watch: %v", err)
		}
	}()
	// The slow read, the one again, and the label's, after the git folder
	// is watched.
	tmuxtest.WaitFor(t, 5*time.Second, "the checkout read again", func() bool { return reads.Load() >= 3 })
	write(t, head, "topic")
	tmuxtest.WaitFor(t, 5*time.Second, "the new branch", func() bool {
		return strings.Contains(s.Display(t, pane, "#{@labels}"), "topic")
	})
}

// chatAgent is fileAgent whose screen shows a new, empty chat: one that
// sends no hook before its first prompt, as agy's /new. Each screen it
// reads goes to read, when the test listens.
type chatAgent struct {
	fileAgent
	read chan bool
}

const emptyChatMark = "EMPTY-CHAT"

func (c chatAgent) EmptyChat(screen string) bool {
	empty := strings.Contains(screen, emptyChatMark)
	select {
	case c.read <- empty:
	default:
	}
	return empty
}

// An idle agent's new chat sends no hook: the watcher, woken by a file the
// agent writes, sees it on the screen and lets the old session's state go.
// The pane stays the agent's, in its repository.
func TestWatchClearsEmptyChat(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	// The agent is a shell named fakeagent: tmux names the pane after it,
	// and its screen is what the test prints.
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a fakeagent bash --norc --noprofile -i'")
	// Under the shell's own name a sweep takes the agent for gone.
	tmuxtest.WaitFor(t, 5*time.Second, "the agent's name on the pane", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	dir := filepath.Join(s.Dir, "proj-a")
	if err := os.MkdirAll(filepath.Join(dir, "subagents"), 0o700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(dir, sessionA+".jsonl")
	state := func(used int64) {
		t.Helper()
		data, err := json.Marshal(fileState{Used: used, Limit: 200_000})
		if err != nil {
			t.Fatal(err)
		}
		write(t, transcript+".tmp", string(data))
		if err := os.Rename(transcript+".tmp", transcript); err != nil {
			t.Fatal(err)
		}
	}
	state(20_000)
	getenv := func(k string) string {
		return map[string]string{"TMUX": s.Socket + "," + s.Display(t, pane, "#{pid}") + ",0", "XDG_RUNTIME_DIR": s.RuntimeDir}[k]
	}
	a := chatAgent{read: make(chan bool)}
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
		OtherHooks: func([]string, int) bool { return false },
		Store:      &store.Store{Dir: s.StateHome},
		LockPath:   filepath.Join(s.RuntimeDir, "lock"),
		Getenv:     getenv,
		Git: func(_ context.Context, d string) (git.Head, error) {
			if d != dir {
				return git.Head{}, git.ErrNotARepo
			}
			return git.Head{Branch: "main", Repo: "proj-a"}, nil
		},
	}
	for _, ev := range []spec.Event{
		{Kind: spec.SessionStart, SessionID: sessionA, Transcript: transcript, Cwd: dir},
		{Kind: spec.Working, SessionID: sessionA, Submitted: true},
	} {
		if err := e.Apply(ctx, a, ev); err != nil {
			t.Fatal(err)
		}
	}
	show := func(format string) string { return s.Display(t, pane, format) }
	shows := func(what, format, want string) {
		t.Helper()
		tmuxtest.WaitFor(t, 5*time.Second, what, func() bool { return show(format) == want })
	}
	// screen prints text alone on the pane's screen; the mark goes in two
	// parts, so the command line typed never shows it.
	screen := func(text string) {
		t.Helper()
		head, tail, _ := strings.Cut(text, "-")
		s.MustTmux(t, "send-keys", "-t", pane, "clear; printf '%s-%s\\n' "+head+" "+tail, "Enter")
		tmuxtest.WaitFor(t, 5*time.Second, "the screen", func() bool {
			out := s.MustTmux(t, "capture-pane", "-p", "-t", pane)
			return strings.HasPrefix(strings.TrimSpace(out), text)
		})
	}

	watchCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- e.Watch(watchCtx, a, 0) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("watch: %v", err)
		}
	}()
	tmuxtest.WaitFor(t, 5*time.Second, "the watcher to take wakes", func() bool { return e.wake(pane, wakePing) })

	// While a turn works, the screen tells nothing: a look leaves the
	// session.
	screen(emptyChatMark)
	state(30_000)
	shows("the share in the turn", "#{"+attention.OptContext+"}", "15")
	if got := show("#{" + optSession + "}|#{@attention}"); got != sessionA+"|working" {
		t.Fatalf("session|flag %q after a look in a working turn, want %s|working", got, sessionA)
	}

	// Idle, with the conversation on the screen: the session stays.
	screen("a-conversation")
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.TurnEnd, SessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	state(40_000)
	shows("the share after the turn", "#{"+attention.OptContext+"}", "20")
	if got := show("#{" + optSession + "}|#{@attention}"); got != sessionA+"|done" {
		t.Fatalf("session|flag %q with a conversation on screen, want %s|done", got, sessionA)
	}

	// The new chat: the agent writes a file of its own, and no hook, and
	// draws the empty chat only after the look that write woke.
	write(t, filepath.Join(dir, "subagents", "history"), "/new")
	select {
	case empty := <-a.read:
		if empty {
			t.Fatal("the look before the new chat was drawn read an empty chat")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no look read the screen after the write")
	}
	screen(emptyChatMark)
	keep := "#{" + optAgent + "}|#{" + optCwd + "}"
	gone := "#{" + optSession + "}|#{" + optTranscript + "}|#{" + attention.OptContext + "}|#{" +
		attention.OptContextTokens + "}|#{" + attention.OptModel + "}|#{" + optState + "}|#{@attention}|#{@attention_at}|#{@attention_idle_at}"
	shows("the old session's state gone", gone, "||||||||")
	if got := show(keep); got != "fakeagent|"+dir {
		t.Errorf("agent|folder %q, want fakeagent|%s", got, dir)
	}
	if got := show("#{@labels}"); !strings.Contains(got, `"repo":"proj-a"`) {
		t.Errorf("labels %q, want the git label of proj-a", got)
	}
	// The record ends last in the look, after the options went.
	tmuxtest.WaitFor(t, 5*time.Second, "the old session's record to end", func() bool {
		r, ok, err := e.Store.Load("fakeagent", sessionA)
		if err != nil {
			t.Fatal(err)
		}
		return ok && r.End == string(spec.EndExited)
	})
}

// The watcher's idle look ends a working turn, but not a turn held by
// the agent's background tasks: the agent idles while they run.
func TestWatchKeepsTasksHold(t *testing.T) {
	ctx := context.Background()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	runtime := t.TempDir()
	a := fileAgent{}
	getenv := func(k string) string { return map[string]string{"XDG_RUNTIME_DIR": runtime}[k] }
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: agentWindow(t, s),
		Store:  &store.Store{Dir: t.TempDir()},
		Nested: func([]string, int) bool { return false },
		Getenv: getenv,
	}
	apply := func(ev spec.Event) {
		t.Helper()
		ev.SessionID = sessionA
		if err := e.Apply(ctx, a, ev); err != nil {
			t.Fatal(err)
		}
	}
	const agentPid = 4242
	w := &watchState{a: a, process: agentPid, again: time.NewTimer(time.Hour)}
	defer w.again.Stop()
	look := func() {
		t.Helper()
		data, err := json.Marshal(fileStatus{Session: sessionA, Idle: time.Now().Add(time.Second)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(a.StatusFile(agentPid, getenv), data, 0o600); err != nil {
			t.Fatal(err)
		}
		l, err := e.readLive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.wentIdle(ctx, w, l); err != nil {
			t.Fatal(err)
		}
	}
	flag := func() string { return s.Display(t, e.Pane, "#{@attention}") }

	apply(spec.Event{Kind: spec.SessionStart})
	apply(spec.Event{Kind: spec.Working, Submitted: true, Prompt: "run the gate"})
	look()
	if got := flag(); got != "" {
		t.Fatalf("flag %q after an idle look at a working turn, want it gone", got)
	}

	apply(spec.Event{Kind: spec.Working, Submitted: true, Prompt: "run the gate"})
	apply(spec.Event{Kind: spec.TurnEnd, Awaits: 1})
	look()
	if got := flag(); got != "done" {
		t.Errorf("flag %q after an idle look at a turn held by tasks, want done", got)
	}
	if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != heldTasks {
		t.Errorf("held = %q, want %q", got, heldTasks)
	}
}

type noStatusIdler struct{ fileAgent }

func (noStatusIdler) StatusFile(int, func(string) string) string { return "" }
func (noStatusIdler) IdleSince(context.Context, int, string, func(string) string) (time.Time, bool) {
	return time.Time{}, false
}

// serverIdler asks a server when it went idle, as agy does: ask stands for
// the call.
type serverIdler struct {
	fileAgent
	ask func(context.Context) time.Time
}

func (serverIdler) StatusFile(int, func(string) string) string { return "" }
func (a serverIdler) IdleSince(ctx context.Context, _ int, _ string, _ func(string) string) (time.Time, bool) {
	return a.ask(ctx), true
}

// A server that stalls must not keep the hooks waiting: the watcher and the
// sweep ask it before they take the lock. What a hook changed meanwhile
// stands.
func TestIdleAskedWithoutTheLock(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	look := func(ctx context.Context, t *testing.T, e *Env, a Agent) error {
		t.Helper()
		files, err := newFileWatch()
		if err != nil {
			t.Fatal(err)
		}
		defer files.close()
		timer := func() *time.Timer {
			tm := time.NewTimer(time.Hour)
			t.Cleanup(func() { tm.Stop() })
			return tm
		}
		w := &watchState{a: a, process: os.Getpid(), files: files, again: timer(), moveLook: timer(), heldLook: timer(), gitAgain: timer()}
		return e.look(ctx, w, false, false)
	}
	sweep := func(ctx context.Context, _ *testing.T, e *Env, _ Agent) error {
		return e.endHooksHeldIdle(ctx, e.Pane, os.Getpid())
	}
	for _, tc := range []struct {
		name      string
		held      string
		run       func(context.Context, *testing.T, *Env, Agent) error
		meanwhile map[string]string // pane options a hook sets during the call
		want      attention.State
	}{
		{name: "look, turn cut short", run: look, want: ""},
		{name: "look, turn held by hooks", held: heldHooks, run: look, want: attention.Done},
		{name: "look, new session meanwhile", run: look, meanwhile: map[string]string{optSession: sessionB}, want: attention.Working},
		{name: "sweep", held: heldHooks, run: sweep, want: attention.Done},
		{name: "sweep, new session meanwhile", held: heldHooks, run: sweep, meanwhile: map[string]string{optSession: sessionB}, want: attention.Working},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			e := &Env{
				Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Pane: agentWindow(t, s),
				Store:    &store.Store{Dir: t.TempDir()},
				Nested:   func([]string, int) bool { return false },
				Getenv:   func(string) string { return "" },
				LockPath: filepath.Join(dir, "lock"),
			}
			asks := 0
			a := serverIdler{ask: func(ctx context.Context) time.Time {
				asks++
				// Not TryLock: see unlockedGitEnv.
				lctx, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				unlock, err := lockfile.Lock(lctx, e.LockPath)
				if err != nil {
					t.Errorf("the server was asked under the lock: %v", err)
					return time.Time{}
				}
				unlock()
				if tc.meanwhile != nil {
					if err := e.paneOpts(ctx, tc.meanwhile); err != nil {
						t.Error(err)
					}
				}
				return time.Now().Add(time.Second)
			}}
			e.Registry = NewRegistry(a)
			transcript := filepath.Join(dir, sessionA+".jsonl")
			write(t, transcript, "{}")
			if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA, Transcript: transcript}); err != nil {
				t.Fatal(err)
			}
			if err := e.paneOpts(ctx, map[string]string{optHeld: tc.held}); err != nil {
				t.Fatal(err)
			}
			if err := tc.run(ctx, t, e, a); err != nil {
				t.Fatal(err)
			}
			if asks != 1 {
				t.Errorf("the server was asked %d times, want 1", asks)
			}
			if got := s.Display(t, e.Pane, "#{@attention}"); got != string(tc.want) {
				t.Errorf("flag = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWentIdleHeldHooks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	runtime := t.TempDir()
	getenv := func(k string) string { return map[string]string{"XDG_RUNTIME_DIR": runtime}[k] }
	const agentPid = 4242

	t.Run("no status file schedules retry while not idle", func(t *testing.T) {
		a := noStatusIdler{}
		e := &Env{
			Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: agentWindow(t, s),
			Store:  &store.Store{Dir: t.TempDir()},
			Nested: func([]string, int) bool { return false },
			Getenv: getenv,
		}
		if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
			t.Fatal(err)
		}
		if err := e.paneOpts(ctx, map[string]string{optHeld: heldHooks}); err != nil {
			t.Fatal(err)
		}
		l, err := e.readLive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		again := time.NewTimer(time.Hour)
		again.Stop()
		defer again.Stop()
		w := &watchState{a: a, process: agentPid, again: again}
		if err := e.wentIdle(ctx, w, l); err != nil {
			t.Fatal(err)
		}
		if !again.Stop() {
			t.Errorf("again timer not armed for Idler with no StatusFile")
		}
		if got := s.Display(t, e.Pane, "#{@attention}"); got != string(attention.Working) {
			t.Errorf("flag = %q, want working", got)
		}
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != heldHooks {
			t.Errorf("held = %q, want %q", got, heldHooks)
		}
	})

	t.Run("status file ends hook-held turn once idle", func(t *testing.T) {
		a := fileAgent{}
		e := &Env{
			Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: agentWindow(t, s),
			Store:  &store.Store{Dir: t.TempDir()},
			Nested: func([]string, int) bool { return false },
			Getenv: getenv,
		}
		if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
			t.Fatal(err)
		}
		if err := e.paneOpts(ctx, map[string]string{optHeld: heldHooks}); err != nil {
			t.Fatal(err)
		}
		l, err := e.readLive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		again := time.NewTimer(time.Hour)
		again.Stop()
		defer again.Stop()
		w := &watchState{a: a, process: agentPid, again: again}

		// Still busy: stays working and does not arm retry timer (StatusFile is watched).
		if err := e.wentIdle(ctx, w, l); err != nil {
			t.Fatal(err)
		}
		if again.Stop() {
			t.Errorf("again timer armed for Idler with StatusFile")
		}
		if got := s.Display(t, e.Pane, "#{@attention}"); got != string(attention.Working) {
			t.Errorf("flag = %q while busy, want working", got)
		}

		// Idle after flag: ends hook-held turn as done.
		data, err := json.Marshal(fileStatus{Session: sessionA, Idle: time.Now().Add(time.Second)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(a.StatusFile(agentPid, getenv), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.wentIdle(ctx, w, l); err != nil {
			t.Fatal(err)
		}
		if again.Stop() {
			t.Errorf("again timer armed after turn ended")
		}
		if got := s.Display(t, e.Pane, "#{@attention}"); got != string(attention.Done) {
			t.Errorf("flag = %q once idle, want done", got)
		}
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
			t.Errorf("held = %q once idle, want empty", got)
		}
	})
}

// look unlocks on every exit path (no agent, agent without transcript, and
// readLive error), updates watched paths, and resets held-prompt state when
// another agent or none owns the pane.
func TestLookPaths(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
	dir := t.TempDir()
	a := fileAgent{}
	files, err := newFileWatch()
	if err != nil {
		t.Fatal(err)
	}
	defer files.close()
	exits := newExitWatch()
	defer exits.close()
	newTimer := func() *time.Timer {
		tm := time.NewTimer(time.Hour)
		tm.Stop()
		t.Cleanup(func() { tm.Stop() })
		return tm
	}
	w := &watchState{
		a:        a,
		files:    files,
		exits:    exits,
		again:    newTimer(),
		moveLook: newTimer(),
		heldLook: newTimer(),
		gitAgain: newTimer(),
	}
	e := &Env{
		Tmux:     s.Client,
		Core:     &attention.Core{Tmux: s.Client},
		Registry: NewRegistry(a),
		Pane:     pane,
		LockPath: filepath.Join(s.RuntimeDir, "lock"),
		Git: func(_ context.Context, d string) (git.Head, error) {
			if d != dir {
				return git.Head{}, git.ErrNotARepo
			}
			return git.Head{Branch: "main", Repo: "proj-a"}, nil
		},
	}
	assertUnlocked := func(where string) {
		t.Helper()
		lctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		unlock := e.lock(lctx)
		if lctx.Err() != nil {
			t.Fatalf("%s: lock was not released", where)
		}
		unlock()
	}

	// No agent on pane: clears watches and held-prompt state.
	w.transcript, w.cwd = "/old.jsonl", "/old"
	w.heldTyped = true
	w.noBoxSince = time.Now()
	if err := e.look(ctx, w, true, true); err != nil {
		t.Fatalf("look without agent: %v", err)
	}
	assertUnlocked("no agent")
	if w.transcript != "" || w.cwd != "" {
		t.Errorf("watched = (%q, %q), want empty", w.transcript, w.cwd)
	}
	if w.heldTyped || !w.noBoxSince.IsZero() {
		t.Errorf("held state not reset: heldTyped=%v noBoxSince=%v", w.heldTyped, w.noBoxSince)
	}

	// Agent present without transcript: follows cwd and reports git label.
	s.MustTmux(t, "set-option", "-p", "-t", pane, optAgent, a.Name())
	s.MustTmux(t, "set-option", "-p", "-t", pane, optCwd, dir)
	if err := e.look(ctx, w, true, true); err != nil {
		t.Fatalf("look without transcript: %v", err)
	}
	assertUnlocked("no transcript")
	if w.transcript != "" || w.cwd != dir {
		t.Errorf("watched = (%q, %q), want (%q, %q)", w.transcript, w.cwd, "", dir)
	}
	if got := s.Display(t, pane, "#{@labels}"); !strings.Contains(got, `"branch":"main"`) {
		t.Errorf("labels = %q, want main branch", got)
	}

	// readLive error: keeps existing watches and releases lock.
	w.transcript, w.cwd = filepath.Join(dir, "keep.jsonl"), dir
	e.Pane = "%999999"
	if err := e.look(ctx, w, true, false); err == nil {
		t.Fatal("look on missing pane: got nil error, want non-nil")
	}
	assertUnlocked("readLive error")
	if w.transcript != filepath.Join(dir, "keep.jsonl") || w.cwd != dir {
		t.Errorf("watched after error = (%q, %q), want kept", w.transcript, w.cwd)
	}
}

// The watcher reads the checkout before it takes the lock, which hooks wait
// for. What a hook changed meanwhile stands, and the checkout is read again.
func TestLookReadsGitUnlocked(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	hookLabel := attention.Label{Source: GitSource, Text: "from-hook"}
	for _, tc := range []struct {
		name       string
		transcript bool
		meanwhile  func(ctx context.Context, e *Env) error // a hook's work during the read
		want       string                                  // in the pane's labels
		again      bool
	}{
		{name: "no session yet", want: "from-watcher"},
		{name: "a session", transcript: true, want: "from-watcher"},
		{
			name: "label set meanwhile", transcript: true, want: "from-hook", again: true,
			meanwhile: func(ctx context.Context, e *Env) error { return e.Report(ctx, e.Pane, hookLabel) },
		},
		{
			name: "folder changed meanwhile", transcript: true, again: true,
			meanwhile: func(ctx context.Context, e *Env) error {
				return e.paneOpts(ctx, map[string]string{optCwd: "/elsewhere"})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
			dir := t.TempDir()
			files, err := newFileWatch()
			if err != nil {
				t.Fatal(err)
			}
			defer files.close()
			timer := func() *time.Timer {
				tm := time.NewTimer(time.Hour)
				t.Cleanup(func() { tm.Stop() })
				return tm
			}
			a := fileAgent{}
			w := &watchState{a: a, files: files, again: timer(), moveLook: timer(), heldLook: timer(), gitAgain: timer()}
			reads := 0
			e := &Env{
				Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
				Store:    &store.Store{Dir: t.TempDir()},
				Getenv:   func(string) string { return "" },
				LockPath: filepath.Join(dir, "lock"),
			}
			e.Git = func(ctx context.Context, _ string) (git.Head, error) {
				reads++
				unlock, ok, err := lockfile.TryLock(e.LockPath)
				if err != nil || !ok {
					t.Errorf("git read %d ran under the lock (%v)", reads, err)
					return git.Head{}, git.ErrNotARepo
				}
				unlock()
				if reads == 2 && tc.meanwhile != nil { // the label's read, after the git folder's
					if err := tc.meanwhile(ctx, e); err != nil {
						t.Error(err)
					}
				}
				return git.Head{Branch: "from-watcher", Dir: dir}, nil
			}
			opts := map[string]string{optAgent: a.Name(), optCwd: dir}
			if tc.transcript {
				opts[optSession], opts[optTranscript] = sessionA, filepath.Join(dir, sessionA+".jsonl")
				write(t, opts[optTranscript], "{}")
			}
			if err := e.paneOpts(ctx, opts); err != nil {
				t.Fatal(err)
			}
			if err := e.look(ctx, w, false, true); err != nil {
				t.Fatal(err)
			}
			if reads != 2 {
				t.Errorf("%d git reads, want 2", reads)
			}
			got := s.Display(t, pane, "#{@labels}")
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Errorf("labels %q, want %q", got, tc.want)
			}
			if tc.again {
				select {
				case <-w.gitAgain.C:
				case <-time.After(2 * time.Second):
					t.Error("no other read asked for")
				}
			} else if !w.gitAgain.Stop() {
				t.Error("another read asked for")
			}
		})
	}
}

// A standalone watcher still sees its agent exit when a burst of nested runs
// fills the nested exit channel while the watcher is busy in look.
func TestWatchAgentExitNotDropped(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})

	leaf := filepath.Join(s.Dir, "leaf")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sleep, filepath.Join(leaf, "fakeagent")); err != nil {
		t.Fatal(err)
	}
	const runCount = 20
	agentBin := filepath.Join(s.Dir, "fakeagent")
	write(t, agentBin, fmt.Sprintf("#!/bin/sh\ni=0\nwhile [ \"$i\" -lt %d ]; do\n  %s/fakeagent 600 &\n  i=$((i + 1))\ndone\nsleep 600\n", runCount, leaf))
	if err := os.Chmod(agentBin, 0o700); err != nil {
		t.Fatal(err)
	}

	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a fakeagent sh "+agentBin+"'")
	s.MustTmux(t, "set-option", "-w", "-t", pane, "remain-on-exit", "on")
	panePid, err := strconv.Atoi(s.Display(t, pane, "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"fakeagent"}
	var agentPid int
	var runPids []int
	tmuxtest.WaitFor(t, 5*time.Second, "the agent and its nested runs", func() bool {
		tree := proc.ProcessTree()
		agentPid = proc.FirstAgentBelow(panePid, names, tree)
		runs := proc.NestedProcs(panePid, names, tree)
		if agentPid <= 0 || len(runs) != runCount {
			return false
		}
		runPids = make([]int, len(runs))
		for i, r := range runs {
			runPids[i] = r.PID
		}
		return true
	})

	dir := filepath.Join(s.Dir, "proj-a")
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(gitDir, "HEAD"), "main")
	transcript := filepath.Join(dir, sessionA+".jsonl")
	write(t, transcript, `{"Used":1000,"Limit":10000}`)

	server := s.Display(t, pane, "#{pid}")
	getenv := func(k string) string {
		return map[string]string{"TMUX": s.Socket + "," + server + ",0", "XDG_RUNTIME_DIR": s.RuntimeDir}[k]
	}

	var blockGit atomic.Bool
	inLook := make(chan struct{})
	releaseLook := make(chan struct{})
	var blockOnce sync.Once
	t.Cleanup(func() {
		select {
		case <-releaseLook:
		default:
			close(releaseLook)
		}
	})

	a := fileAgent{}
	e := &Env{
		Tmux:     s.Client,
		Core:     &attention.Core{Tmux: s.Client},
		Registry: NewRegistry(a),
		Pane:     pane,
		Store:    &store.Store{Dir: s.StateHome},
		LockPath: filepath.Join(s.RuntimeDir, "lock"),
		Getenv:   getenv,
		Git: func(_ context.Context, d string) (git.Head, error) {
			if d != dir {
				return git.Head{}, git.ErrNotARepo
			}
			if blockGit.Load() {
				blockOnce.Do(func() {
					close(inLook)
					<-releaseLook
				})
			}
			head, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
			return git.Head{Branch: strings.TrimSpace(string(head)), Dir: gitDir}, err
		},
	}
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.SessionStart, SessionID: sessionA, Transcript: transcript, Cwd: dir}); err != nil {
		t.Fatal(err)
	}

	watchCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- e.Watch(watchCtx, a, agentPid) }()
	tmuxtest.WaitFor(t, 5*time.Second, "the watcher to register nested runs", func() bool {
		return e.wake(pane, wakePing) && s.Display(t, pane, "#{"+attention.OptNested+"}") != ""
	})

	// Hold the watcher inside look so exit reports queue up unread.
	blockGit.Store(true)
	write(t, filepath.Join(gitDir, "HEAD"), "topic")
	select {
	case <-inLook:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not enter look")
	}

	// Exit more nested runs than exitWatch's buffer, then exit the agent.
	for _, pid := range runPids {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	for _, pid := range runPids {
		WaitExit(ctx, pid)
	}
	time.Sleep(50 * time.Millisecond)
	if err := syscall.Kill(agentPid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	WaitExit(ctx, agentPid)
	close(releaseLook)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("watch: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher missed its agent's exit")
	}
}
