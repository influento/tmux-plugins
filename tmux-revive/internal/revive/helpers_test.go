package revive

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/foreground"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
)

// fakeProc writes a process table with the given processes: pid → tpgid
// and command line.
func fakeProc(t *testing.T, procs map[int]struct {
	tpgid int
	argv  []string
},
) {
	t.Helper()
	root := t.TempDir()
	for pid, p := range procs {
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		// The command name may hold spaces and parentheses.
		stat := strconv.Itoa(pid) + " (a (b) c) S 1 " + strconv.Itoa(pid) + " " + strconv.Itoa(pid) + " 34816 " + strconv.Itoa(p.tpgid) + " 4194304"
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := strings.Join(p.argv, "\x00") + "\x00"
		if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmd), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = old })
}

type proc = struct {
	tpgid int
	argv  []string
}

func TestProgramAndShell(t *testing.T) {
	fakeProc(t, map[int]proc{
		10: {tpgid: 10, argv: []string{"-zsh"}},
		20: {tpgid: 21, argv: []string{"-zsh"}},
		21: {tpgid: 21, argv: []string{"nvim", "notes file.md"}},
		30: {tpgid: 30, argv: []string{"sh", "-c", "exec tmux-revive paint x"}},
		40: {tpgid: 41, argv: []string{"-zsh"}},
		41: {tpgid: 41, argv: []string{"/usr/bin/make", "-j8"}},
		50: {tpgid: 50, argv: []string{"/bin/bash", "/home/u/bin/slowsh"}},
		60: {tpgid: 0, argv: []string{"-zsh"}},
	})
	allowed := map[string]bool{"nvim": true}
	for _, c := range []struct {
		name    string
		pid     int
		program []string
		shell   bool
	}{
		{"a shell at its prompt", 10, nil, true},
		{"nvim with an argument", 20, []string{"nvim", "notes file.md"}, false},
		{"tmux starting the pane's command", 30, nil, false},
		{"a program not on the list", 40, nil, false},
		{"a shell script run by bash", 50, nil, false},
		{"no foreground group", 60, nil, false},
		{"a process that is gone", 99, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := program(c.pid, allowed); !slices.Equal(got, c.program) {
				t.Errorf("program = %q, want %q", got, c.program)
			}
			if got := foreground.IsShell(procRoot, c.pid, "/usr/bin/zsh"); got != c.shell {
				t.Errorf("IsShell = %v, want %v", got, c.shell)
			}
		})
	}
}

func TestCleanScrollback(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"\n\n", ""},
		{"a  \nb\t \n\n\n", "a\nb\t\n"},
		{"\x1b[31mred\x1b[0m   \n", "\x1b[31mred\x1b[0m\n"},
	} {
		if got := string(cleanScrollback(c.in)); got != c.want {
			t.Errorf("cleanScrollback(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestLastUsed(t *testing.T) {
	t.Parallel()
	skip := func(n string) bool { return strings.HasPrefix(n, "ov-") }
	for _, c := range []struct {
		name     string
		sessions []liveSession
		last     string
	}{
		{"no server", nil, ""},
		{"one session", []liveSession{{name: "main"}}, "main"},
		{"a tie: the first", []liveSession{{name: "main"}, {name: "proj-x"}}, "main"},
		{"attached last wins", []liveSession{
			{name: "proj-a", lastAttached: 20, activity: 1},
			{name: "proj-b", lastAttached: 10, activity: 99},
		}, "proj-a"},
		{"then activity", []liveSession{
			{name: "proj-a", activity: 5},
			{name: "proj-b", activity: 7},
		}, "proj-b"},
		{"overlay never", []liveSession{{name: "ov-nvim", lastAttached: 50}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := lastUsed(c.sessions, skip); got != c.last {
				t.Errorf("lastUsed = %q, want %q", got, c.last)
			}
		})
	}
}

// missing plans only the windows the server lacks: not one that is live
// by its id, nor one with no panes. Only a new session's first planned
// window is marked first, and a pane id that a live pane or an earlier
// planned pane holds is given to no second pane.
func TestMissingWindows(t *testing.T) {
	t.Parallel()
	win := func(index int, id string, panes ...string) snapshot.Window {
		w := snapshot.Window{Index: index, ID: id}
		for i, p := range panes {
			w.Panes = append(w.Panes, snapshot.Pane{Index: i, ID: p})
		}
		return w
	}
	snap := &snapshot.Snapshot{Sessions: []snapshot.Session{
		{Name: "proj-a", Windows: []snapshot.Window{
			win(0, "w-live", "p1"),
			win(1, "w-gone", "p-moved", "p2"),
		}},
		{Name: "proj-b", Windows: []snapshot.Window{
			win(0, "w-empty"),
			win(1, "w-b1", "p3"),
			win(2, "w-b2", "p3", "p4"),
		}},
	}}
	live := liveState{
		sessions: map[string]map[int]bool{"proj-a": {0: true}},
		ids:      map[string]bool{"w-live": true},
		panes:    map[string]bool{"p1": true, "p-moved": true},
	}
	var got []string
	for _, rw := range live.missing(snap) {
		ids := make([]string, len(rw.w.Panes))
		for i, p := range rw.w.Panes {
			ids[i] = p.ID
		}
		if len(rw.panes) != len(rw.w.Panes) {
			t.Errorf("%s: room for %d made panes, want %d", rw.w.ID, len(rw.panes), len(rw.w.Panes))
		}
		got = append(got, rw.session+" "+rw.w.ID+" first="+strconv.FormatBool(rw.first)+" panes="+strings.Join(ids, ","))
	}
	want := []string{
		"proj-a w-gone first=false panes=,p2",
		"proj-b w-b1 first=true panes=p3",
		"proj-b w-b2 first=false panes=,p4",
	}
	if !slices.Equal(got, want) {
		t.Errorf("missing:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if id := snap.Sessions[0].Windows[1].Panes[0].ID; id != "p-moved" {
		t.Errorf("the snapshot's own pane id = %q, want it left as p-moved", id)
	}
}

// build leaves forgotten sessions out, saves a linked window once, and
// keeps a name only when automatic-rename is off.
func TestBuild(t *testing.T) {
	t.Parallel()
	panes := []livePane{
		{session: "proj-a", window: "@1", winIndex: 0, windowID: "w1", windowName: "zsh", autoRename: true, pane: "%1", paneID: "p1"},
		{session: "proj-a", window: "@2", winIndex: 1, windowID: "w2", windowName: "edit", pane: "%2", paneID: "p2"},
		{session: "proj-a", window: "@2", winIndex: 1, windowID: "w2", windowName: "edit", pane: "%3", paneID: "p3", paneIndex: 1},
		{session: "proj-b", window: "@2", winIndex: 4, windowID: "w2", windowName: "edit", pane: "%2", paneID: "p2"},
		{session: "proj-b", window: "@3", winIndex: 5, windowID: "w3", pane: "%4", paneID: "p4"},
		{session: "proj-c", forgotten: true, window: "@5", windowID: "w5", pane: "%5", paneID: "p5"},
	}
	snap := build(panes, nil)
	if len(snap.Sessions) != 2 {
		t.Fatalf("sessions = %+v, want proj-a and proj-b", snap.Sessions)
	}
	a, b := snap.Sessions[0], snap.Sessions[1]
	if len(a.Windows) != 2 || a.Windows[0].Name != "" || a.Windows[1].Name != "edit" || len(a.Windows[1].Panes) != 2 {
		t.Errorf("proj-a = %+v", a)
	}
	if len(b.Windows) != 1 || b.Windows[0].ID != "w3" {
		t.Errorf("proj-b = %+v, want only w3 (w2 is saved with proj-a)", b)
	}
}

// A tmux error reading @revive_snapshots in commit must not look like an
// unset option and prune a larger configured history down to DefaultKeep.
func TestCommitSkipsPruningOnOptionReadFailure(t *testing.T) {
	t.Parallel()
	st := &snapshot.Store{Dir: t.TempDir()}
	base := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)
	existing := snapshot.DefaultKeep + 5
	for i := range existing {
		s := &snapshot.Snapshot{
			Version: snapshot.Version,
			Time:    base.Add(time.Duration(i) * time.Minute),
			Sessions: []snapshot.Session{{
				Name: "proj-a",
				Windows: []snapshot.Window{{
					ID:    "w" + strconv.Itoa(i),
					Panes: []snapshot.Pane{{ID: "p" + strconv.Itoa(i), Cwd: "/a"}},
				}},
			}},
		}
		if _, err := st.Write(s, "", snapshot.DefaultKeep+10); err != nil {
			t.Fatal(err)
		}
	}

	r := &Reviver{
		Tmux:     &tmux.Client{Socket: filepath.Join(t.TempDir(), "missing.sock")},
		Store:    st,
		Stopping: func(context.Context) (bool, error) { return false, nil },
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if got, err := r.intOption(ctx, OptSnapshots, snapshot.DefaultKeep); err == nil || got != snapshot.DefaultKeep {
		t.Fatalf("intOption on canceled ctx = (%d, %v), want (%d, non-nil)", got, err, snapshot.DefaultKeep)
	}

	next := &snapshot.Snapshot{
		Version: snapshot.Version,
		Time:    base.Add(time.Duration(existing) * time.Minute),
		Sessions: []snapshot.Session{{
			Name: "proj-a",
			Windows: []snapshot.Window{{
				ID:    "w-next",
				Panes: []snapshot.Pane{{ID: "p-next", Cwd: "/a"}},
			}},
		}},
	}
	res, err := r.commit(ctx, next)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if res != Written {
		t.Fatalf("commit result = %v, want Written", res)
	}
	es, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != existing+1 {
		t.Errorf("snapshots kept = %d, want %d (must not prune on option read failure)", len(es), existing+1)
	}
}

// A trailing select-layout failure after a split-window that printed its
// pane id must not be dropped when create moves on to the next command.
func TestCreatePreservesTrailingCommandError(t *testing.T) {
	t.Parallel()
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	ctx := context.Background()
	first, err := srv.Client.Output(ctx, "display-message", "-p", "#{pane_id}")
	if err != nil {
		t.Fatal(err)
	}
	r := &Reviver{Tmux: srv.Client}

	t.Run("next command succeeds", func(t *testing.T) {
		cmds := [][]string{
			{"split-window", "-d", "-t", first, "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", first, "bogus-layout"},
			{"split-window", "-d", "-t", first, "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", first, "tiled"},
			{"split-window", "-d", "-t", first, "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", first, "tiled"},
		}
		lines, err := r.create(ctx, cmds)
		if err == nil || !strings.Contains(err.Error(), "bogus-layout") {
			t.Fatalf("create err = %v, want bogus-layout error", err)
		}
		if len(lines) != 3 || lines[0] == "" || lines[1] == "" || lines[2] == "" {
			t.Errorf("lines = %q, want 3 created pane ids", lines)
		}
	})

	t.Run("next command fails with a different error", func(t *testing.T) {
		cmds := [][]string{
			{"split-window", "-d", "-t", first, "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", first, "bogus-layout"},
			{"split-window", "-d", "-t", "%9999", "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", "%9999", "tiled"},
			{"split-window", "-d", "-t", first, "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", first, "tiled"},
		}
		lines, err := r.create(ctx, cmds)
		if err == nil || !strings.Contains(err.Error(), "bogus-layout") || !strings.Contains(err.Error(), "%9999") {
			t.Fatalf("create err = %v, want both bogus-layout and %%9999 errors", err)
		}
		if len(lines) != 3 || lines[0] == "" || lines[1] != "" || lines[2] == "" {
			t.Errorf("lines = %q, want created, empty, created", lines)
		}
	})

	t.Run("normal mid-batch refusal is not duplicated", func(t *testing.T) {
		cmds := [][]string{
			{"split-window", "-d", "-t", first, "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", first, "tiled"},
			{"split-window", "-d", "-t", "%9999", "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", "%9999", "tiled"},
			{"split-window", "-d", "-t", first, "-P", "-F", "#{pane_id}", ";", "select-layout", "-t", first, "tiled"},
		}
		lines, err := r.create(ctx, cmds)
		if err == nil {
			t.Fatal("create err = nil, want %9999 error")
		}
		if got := strings.Count(err.Error(), "can't find pane: %9999"); got != 1 {
			t.Errorf("err = %q, want one refusal (got %d)", err, got)
		}
		if len(lines) != 3 || lines[0] == "" || lines[1] != "" || lines[2] == "" {
			t.Errorf("lines = %q, want created, empty, created", lines)
		}
	})
}

// ready returns an error when @revive_ready cannot be read, rather than
// reporting the server as not restored; a missing server is not an error.
func TestReadyReturnsErrorOnReadFailure(t *testing.T) {
	t.Parallel()
	t.Run("canceled and missing server", func(t *testing.T) {
		t.Parallel()
		r := &Reviver{
			Tmux: &tmux.Client{Socket: filepath.Join(t.TempDir(), "missing.sock")},
		}
		canceled, cancel := context.WithCancel(context.Background())
		cancel()

		if ok, err := r.ready(canceled); ok || !errors.Is(err, context.Canceled) {
			t.Errorf("ready(canceled) = (%v, %v), want (false, context.Canceled)", ok, err)
		}
		if ok, err := r.isReady(canceled, []liveSession{{name: "proj-a"}}); ok || !errors.Is(err, context.Canceled) {
			t.Errorf("isReady(canceled, non-empty) = (%v, %v), want (false, context.Canceled)", ok, err)
		}
		if ok, err := r.isReady(canceled, nil); ok || err != nil {
			t.Errorf("isReady(canceled, nil) = (%v, %v), want (false, nil)", ok, err)
		}
		if ok, err := r.ready(context.Background()); ok || err != nil {
			t.Errorf("ready(no server) = (%v, %v), want (false, nil)", ok, err)
		}
	})

	t.Run("canceled on live ready server", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-x"})
		s.MustTmux(t, "set-option", "-g", OptReady, "1")

		st := &snapshot.Store{Dir: filepath.Join(s.StateHome, "tmux-revive")}
		snap := &snapshot.Snapshot{
			Version: snapshot.Version,
			Time:    time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC),
			Sessions: []snapshot.Session{{
				Name: "proj-a",
				Windows: []snapshot.Window{{
					ID:    "w1",
					Panes: []snapshot.Pane{{ID: "p1", Cwd: s.Home}},
				}},
			}},
		}
		if _, err := st.Write(snap, "", snapshot.DefaultKeep); err != nil {
			t.Fatal(err)
		}

		holdCtx, releaseHold := context.WithCancel(t.Context())
		defer releaseHold()
		var hold atomic.Bool
		hold.Store(true)
		var onReady atomic.Pointer[context.CancelFunc]
		s.Relay(t, func(c tmuxtest.Sent) bool {
			if hold.Load() && slices.Equal(c.Args, []string{"show-options", "-v", "-g", OptReady}) {
				if cancel := onReady.Load(); cancel != nil {
					(*cancel)()
				}
				<-holdCtx.Done()
				return false
			}
			return true
		})

		r := &Reviver{
			Tmux:     &tmux.Client{Socket: s.Socket, Env: s.Environ()},
			Store:    st,
			LockDir:  filepath.Join(s.RuntimeDir, "tmux-revive"),
			Stopping: func(context.Context) (bool, error) { return false, nil },
		}

		readyCtx, cancelReady := context.WithCancel(context.Background())
		defer cancelReady()
		onReady.Store(&cancelReady)
		if ok, err := r.ready(readyCtx); ok || !errors.Is(err, context.Canceled) {
			t.Errorf("ready(canceled) = (%v, %v), want (false, context.Canceled)", ok, err)
		}

		attachCtx, cancelAttach := context.WithCancel(context.Background())
		defer cancelAttach()
		onReady.Store(&cancelAttach)
		if target, err := r.Attach(attachCtx, ""); target != "" || !errors.Is(err, context.Canceled) {
			t.Errorf("Attach(canceled) = (%q, %v), want (\"\", context.Canceled)", target, err)
		}

		hold.Store(false)
		releaseHold()
		if got := strings.Fields(s.MustTmux(t, "list-sessions", "-F", "#{session_name}")); !slices.Equal(got, []string{"proj-x"}) {
			t.Errorf("sessions = %v, want [proj-x] (Attach must not restore on ready cancellation)", got)
		}
	})

	t.Run("canceled under save lock does not mark ready", func(t *testing.T) {
		t.Parallel()
		s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-x"})

		st := &snapshot.Store{Dir: filepath.Join(s.StateHome, "tmux-revive")}
		snap := &snapshot.Snapshot{
			Version: snapshot.Version,
			Time:    time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC),
			Sessions: []snapshot.Session{{
				Name: "proj-a",
				Windows: []snapshot.Window{{
					ID:    "w1",
					Panes: []snapshot.Pane{{ID: "p1", Cwd: s.Home}},
				}},
			}},
		}
		if _, err := st.Write(snap, "", snapshot.DefaultKeep); err != nil {
			t.Fatal(err)
		}

		attachCtx, cancelAttach := context.WithCancel(context.Background())
		defer cancelAttach()
		holdCtx, releaseHold := context.WithCancel(t.Context())
		defer releaseHold()
		var hold atomic.Bool
		hold.Store(true)
		var readyReads atomic.Int32
		s.Relay(t, func(c tmuxtest.Sent) bool {
			if hold.Load() && slices.Equal(c.Args, []string{"show-options", "-v", "-g", OptReady}) {
				// Let Attach's initial isReady check pass (returns unset),
				// then hold the ready check under the save lock in restore.
				if readyReads.Add(1) >= 2 {
					cancelAttach()
					<-holdCtx.Done()
					return false
				}
			}
			return true
		})

		r := &Reviver{
			Tmux:     &tmux.Client{Socket: s.Socket, Env: s.Environ()},
			Store:    st,
			LockDir:  filepath.Join(s.RuntimeDir, "tmux-revive"),
			Stopping: func(context.Context) (bool, error) { return false, nil },
		}

		if target, err := r.Attach(attachCtx, ""); target != "" || !errors.Is(err, context.Canceled) {
			t.Errorf("Attach(canceled under save lock) = (%q, %v), want (\"\", context.Canceled)", target, err)
		}

		hold.Store(false)
		releaseHold()
		if got := strings.Fields(s.MustTmux(t, "list-sessions", "-F", "#{session_name}")); !slices.Equal(got, []string{"proj-x"}) {
			t.Errorf("sessions = %v, want [proj-x] (Attach must not restore)", got)
		}
		c := &tmux.Client{Socket: s.Socket, Env: s.Environ()}
		if v, ok, err := c.Option(context.Background(), "-g", "", OptReady); err != nil || ok || v != "" {
			t.Errorf("@revive_ready = (%q, %v, %v), want (\"\", false, nil) (Attach must not mark ready)", v, ok, err)
		}
	})
}

// If the server exits after restoreLocked succeeds and before markReady,
// Restore must return errNoServer rather than nil.
func TestRestoreReturnsErrorWhenServerDiesBeforeMarkReady(t *testing.T) {
	t.Parallel()
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	ctx := context.Background()
	if _, err := srv.Client.Run(ctx, "set-option", "-w", OptWindowID, "w1"); err != nil {
		t.Fatal(err)
	}
	// Kill the server as soon as keepClients writes OptClients, so
	// restoreLocked succeeds with nil error and markReady sees errNoServer.
	if _, err := srv.Client.Run(ctx, "set-hook", "-g", "after-set-option",
		`if-shell -F "#{!=:#{`+OptClients+`},}" "kill-server"`); err != nil {
		t.Fatal(err)
	}
	st := &snapshot.Store{Dir: t.TempDir()}
	snap := &snapshot.Snapshot{
		Version: snapshot.Version,
		Time:    time.Now(),
		Sessions: []snapshot.Session{{
			Name: "main",
			Windows: []snapshot.Window{{
				ID:    "w1",
				Panes: []snapshot.Pane{{ID: "p1", Cwd: t.TempDir()}},
			}},
		}},
	}
	r := &Reviver{
		Tmux:     srv.Client,
		Store:    st,
		LockDir:  t.TempDir(),
		Stopping: func(context.Context) (bool, error) { return false, nil },
	}
	_, err := r.Restore(ctx, snap, snapshot.Entry{})
	if !errors.Is(err, errNoServer) {
		t.Fatalf("Restore err = %v, want errNoServer", err)
	}
	if _, logErr := os.Stat(filepath.Join(st.Dir, "log")); !os.IsNotExist(logErr) {
		t.Errorf("log stat err = %v, want not-exist (no restore logged)", logErr)
	}
}

func TestSystemdStopping(t *testing.T) {
	writeStub := func(t *testing.T, script string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
	}

	t.Run("no systemctl", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		stopping, err := SystemdStopping(context.Background())
		if stopping || err != nil {
			t.Errorf("SystemdStopping = (%v, %v), want (false, nil)", stopping, err)
		}
	})

	for _, tc := range []struct {
		name         string
		script       string
		wantStopping bool
		wantErr      bool
	}{
		{
			name:         "running",
			script:       "echo running\n",
			wantStopping: false,
		},
		{
			name:         "degraded exits non-zero",
			script:       "echo degraded; exit 1\n",
			wantStopping: false,
		},
		{
			name:         "offline skips user bus",
			script:       "case \"$1\" in --user) echo 'Failed to connect to bus' >&2; exit 1 ;; *) echo offline; exit 1 ;; esac\n",
			wantStopping: false,
		},
		{
			name:         "system stopping",
			script:       "echo stopping; exit 1\n",
			wantStopping: true,
		},
		{
			name:         "user stopping",
			script:       "case \"$1\" in --user) echo stopping; exit 1 ;; *) echo running ;; esac\n",
			wantStopping: true,
		},
		{
			name:         "system error but user stopping",
			script:       "case \"$1\" in --user) echo stopping; exit 1 ;; *) echo 'Failed to connect to bus' >&2; exit 1 ;; esac\n",
			wantStopping: true,
		},
		{
			name:    "unknown state",
			script:  "echo unknown; exit 1\n",
			wantErr: true,
		},
		{
			name:    "empty stdout exits zero",
			script:  "exit 0\n",
			wantErr: true,
		},
		{
			name:    "system bus unreachable",
			script:  "case \"$1\" in --user) echo running ;; *) echo 'Failed to connect to bus' >&2; exit 1 ;; esac\n",
			wantErr: true,
		},
		{
			name:         "no user scope bus",
			script:       "case \"$1\" in --user) echo 'Failed to connect to user scope bus via local transport: $DBUS_SESSION_BUS_ADDRESS and $XDG_RUNTIME_DIR not defined' >&2; exit 1 ;; *) echo running ;; esac\n",
			wantStopping: false,
		},
		{
			name:    "user unknown state",
			script:  "case \"$1\" in --user) echo unknown; exit 1 ;; *) echo running ;; esac\n",
			wantErr: true,
		},
		{
			name:    "user non-connect error",
			script:  "case \"$1\" in --user) echo 'Access denied' >&2; exit 1 ;; *) echo running ;; esac\n",
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
			writeStub(t, tc.script)
			stopping, err := SystemdStopping(context.Background())
			if stopping != tc.wantStopping || (err != nil) != tc.wantErr {
				t.Errorf("SystemdStopping = (%v, %v), want (%v, err=%v)", stopping, err, tc.wantStopping, tc.wantErr)
			}
		})
	}

	t.Run("missing user bus env skips --user", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
		writeStub(t, "case \"$1\" in --user) echo 'Access denied' >&2; exit 1 ;; *) echo running ;; esac\n")
		stopping, err := SystemdStopping(context.Background())
		if stopping || err != nil {
			t.Errorf("SystemdStopping = (%v, %v), want (false, nil)", stopping, err)
		}
	})

	t.Run("timeout returns unknown error", func(t *testing.T) {
		sleepPath, err := exec.LookPath("sleep")
		if err != nil {
			t.Skip("no sleep")
		}
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
		writeStub(t, "exec "+sleepPath+" 10\n")
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		stopping, err := SystemdStopping(ctx)
		if stopping || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("SystemdStopping on timeout = (%v, %v), want (false, DeadlineExceeded)", stopping, err)
		}
	})

	t.Run("per-call timeout budget lets user check answer stopping", func(t *testing.T) {
		sleepPath, err := exec.LookPath("sleep")
		if err != nil {
			t.Skip("no sleep")
		}
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
		writeStub(t, "case \"$1\" in --user) echo stopping; exit 1 ;; *) exec "+sleepPath+" 10 ;; esac\n")
		stopping, err := systemdStopping(context.Background(), 50*time.Millisecond)
		if !stopping || err != nil {
			t.Errorf("systemdStopping = (%v, %v), want (true, nil)", stopping, err)
		}
	})
}

func TestCommitSkipsOnUnknownShutdownState(t *testing.T) {
	t.Parallel()
	st := &snapshot.Store{Dir: t.TempDir()}
	base := time.Date(2026, 11, 3, 14, 0, 0, 0, time.UTC)
	twoPanes := &snapshot.Snapshot{
		Version: snapshot.Version,
		Time:    base,
		Sessions: []snapshot.Session{{
			Name: "proj-a",
			Windows: []snapshot.Window{{
				ID: "w1",
				Panes: []snapshot.Pane{
					{ID: "p1", Cwd: "/a"},
					{ID: "p2", Cwd: "/b"},
				},
			}},
		}},
	}
	if _, err := st.Write(twoPanes, "", snapshot.DefaultKeep); err != nil {
		t.Fatal(err)
	}

	r := &Reviver{
		Tmux:  &tmux.Client{Socket: filepath.Join(t.TempDir(), "missing.sock")},
		Store: st,
		Now:   func() time.Time { return base.Add(time.Minute) },
		Stopping: func(context.Context) (bool, error) {
			return false, errors.New("systemctl --user is-system-running: bus unreachable")
		},
	}

	onePane := &snapshot.Snapshot{
		Version: snapshot.Version,
		Time:    base.Add(time.Minute),
		Sessions: []snapshot.Session{{
			Name: "proj-a",
			Windows: []snapshot.Window{{
				ID:    "w1",
				Panes: []snapshot.Pane{{ID: "p1", Cwd: "/a"}},
			}},
		}},
	}
	res, err := r.commit(context.Background(), onePane)
	if err != nil {
		t.Fatalf("commit losing pane: %v", err)
	}
	if res != ShutdownUnknown {
		t.Fatalf("commit losing pane = %v, want ShutdownUnknown", res)
	}
	latest, _, ok, err := st.Latest()
	if err != nil || !ok || latest.Panes() != 2 {
		t.Fatalf("latest after skipped commit = (%v, %v, panes=%d), want 2 panes kept", ok, err, latest.Panes())
	}
	log, err := os.ReadFile(filepath.Join(st.Dir, "log"))
	if err != nil || !strings.Contains(string(log), "shutdown state unknown") {
		t.Errorf("log = %q, want shutdown state unknown entry", log)
	}

	threePanes := &snapshot.Snapshot{
		Version: snapshot.Version,
		Time:    base.Add(2 * time.Minute),
		Sessions: []snapshot.Session{{
			Name: "proj-a",
			Windows: []snapshot.Window{{
				ID: "w1",
				Panes: []snapshot.Pane{
					{ID: "p1", Cwd: "/a"},
					{ID: "p2", Cwd: "/b"},
					{ID: "p3", Cwd: "/c"},
				},
			}},
		}},
	}
	res, err = r.commit(context.Background(), threePanes)
	if err != nil {
		t.Fatalf("commit adding pane: %v", err)
	}
	if res != Written {
		t.Fatalf("commit adding pane = %v, want Written", res)
	}
}

// A failed resize-pane -Z in finish must not abort zooming subsequent
// windows or unzoom earlier ones.
func TestFinishZoomContinuesPastFailure(t *testing.T) {
	t.Parallel()
	srv := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()

	makeTwoPaneWindow := func(index int) (string, string) {
		t.Helper()
		p0 := strings.TrimSpace(srv.MustTmux(t, "new-window", "-d", "-t", "=proj-a:"+strconv.Itoa(index), "-P", "-F", "#{pane_id}"))
		p1 := strings.TrimSpace(srv.MustTmux(t, "split-window", "-d", "-t", p0, "-P", "-F", "#{pane_id}"))
		return p0, p1
	}

	p1a, p1b := makeTwoPaneWindow(1)
	p2a := strings.TrimSpace(srv.MustTmux(t, "new-window", "-d", "-t", "=proj-a:2", "-P", "-F", "#{pane_id}"))
	p3a, p3b := makeTwoPaneWindow(3)

	wins := []*restoreWindow{
		{
			session: "proj-a",
			w: snapshot.Window{
				Index: 1, ID: "w1", Zoomed: true,
				Panes: []snapshot.Pane{{Index: 0, ID: "p1a", Active: true}, {Index: 1, ID: "p1b"}},
			},
			panes:    []string{p1a, p1b},
			painting: make([]bool, 2),
		},
		{
			session: "proj-a",
			w: snapshot.Window{
				Index: 2, ID: "w2", Zoomed: true,
				Panes: []snapshot.Pane{{Index: 0, ID: "p2a"}, {Index: 1, ID: "p2b", Active: true}},
			},
			panes:    []string{p2a, "%9999"},
			painting: make([]bool, 2),
		},
		{
			session: "proj-a",
			w: snapshot.Window{
				Index: 3, ID: "w3", Zoomed: true,
				Panes: []snapshot.Pane{{Index: 0, ID: "p3a", Active: true}, {Index: 1, ID: "p3b"}},
			},
			panes:    []string{p3a, p3b},
			painting: make([]bool, 2),
		},
	}

	r := &Reviver{Tmux: srv.Client}
	_, _, err := r.finish(ctx, &snapshot.Snapshot{}, wins, Report{Sessions: []string{"proj-a"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "zoom:") || !strings.Contains(err.Error(), "%9999") {
		t.Fatalf("finish err = %v, want zoom error mentioning %%9999", err)
	}
	if got := srv.MustTmux(t, "display-message", "-p", "-t", p1a, "#{window_zoomed_flag}"); got != "1" {
		t.Errorf("window 1 zoomed = %q, want 1 (must stay zoomed)", got)
	}
	if got := srv.MustTmux(t, "display-message", "-p", "-t", p3a, "#{window_zoomed_flag}"); got != "1" {
		t.Errorf("window 3 zoomed = %q, want 1 (must still be zoomed after window 2 fails)", got)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := r.zoomPanes(canceled, []string{p1a, p3a}); !errors.Is(err, context.Canceled) {
		t.Errorf("zoomPanes(canceled) = %v, want context.Canceled", err)
	}
}
