package revive_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/layout"
	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-revive/internal/revive"
	"github.com/influento/tmux-plugins/tmux-revive/internal/selftest"
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
)

func TestMain(m *testing.M) { selftest.Main(m) }

// baseConfig is tmux.conf as dotfiles writes it for tmux-revive, with the
// scrollback timer off: tests capture by hand. Shells keep no history
// file, which they would write into the sandbox as it is removed.
const baseConfig = `set -g default-shell /bin/sh
set-environment -g HISTFILE ''
set -g history-limit 5000
set -g base-index 0
set -g @revive_scrollback_interval 0
`

const initLine = "run-shell 'tmux-revive tmux-init'\n"

const sessionUUID = "11111111-2222-4333-8444-555555555555"

// env is a sandbox whose server runs on the default socket, so that
// tmux-revive, run like a terminal or a hook would run it, finds it, and a
// server it starts loads the sandbox's tmux.conf.
type env struct {
	*tmuxtest.Sandbox
	tmux  *tmux.Client
	store *snapshot.Store
}

func newEnv(t *testing.T, config string) *env {
	t.Helper()
	tmuxtest.Require(t, "tmux", "script")
	sb := tmuxtest.NewSandbox(t)
	selftest.Install(t, sb)
	dir := filepath.Join(sb.ConfigHome, "tmux")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tmux.conf"), []byte(baseConfig+config+initLine), 0o600); err != nil {
		t.Fatal(err)
	}
	sockDir := filepath.Join(sb.RuntimeDir, fmt.Sprintf("tmux-%d", os.Getuid()))
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	e := &env{
		Sandbox: sb,
		tmux:    &tmux.Client{Socket: filepath.Join(sockDir, "default"), Env: sb.Environ()},
		store:   &snapshot.Store{Dir: filepath.Join(sb.StateHome, "tmux-revive")},
	}
	return e
}

func (e *env) mustTmux(t *testing.T, args ...string) string {
	t.Helper()
	out, err := e.tmux.Output(context.Background(), args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// revive runs tmux-revive as a terminal would: outside tmux.
func (e *env) revive(t *testing.T, args ...string) string {
	t.Helper()
	out, err := e.Cmd(t, "tmux-revive", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("tmux-revive %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// saveNow saves and returns what the save did. A save a hook started may
// be waiting already, and then this one is coalesced into it; saveNow
// waits for it and tries again.
func (e *env) saveNow(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		if err := selftest.WaitIdle(ctx, filepath.Join(e.RuntimeDir, "tmux-revive")); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(e.revive(t, "save", "-v", "--settle", "0")); got != "coalesced" {
			return got
		}
		if ctx.Err() != nil {
			t.Fatal("every save was coalesced")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (e *env) mkdir(t *testing.T, name string) string {
	t.Helper()
	d := filepath.Join(e.Home, name)
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

// start starts the server with one session, then marks it ready the way
// prefix r does on a live server: tmux-init again.
func (e *env) start(t *testing.T, session, dir string) {
	t.Helper()
	e.mustTmux(t, "new-session", "-d", "-s", session, "-c", dir, "-x", "120", "-y", "40")
	e.revive(t, "tmux-init")
}

func (e *env) latest(t *testing.T) (*snapshot.Snapshot, snapshot.Entry) {
	t.Helper()
	snap, en, ok, err := e.store.Latest()
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return nil, en
	}
	return snap, en
}

// protected is the paths of the snapshots the store's protected file names,
// oldest first.
func (e *env) protected(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.store.Dir, "protected"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var paths []string
	for name := range strings.FieldsSeq(string(b)) {
		paths = append(paths, e.store.SnapshotPath(name))
	}
	return paths
}

// waitSnapshot waits for the newest snapshot to pass cond.
func (e *env) waitSnapshot(t *testing.T, what string, cond func(*snapshot.Snapshot) bool) *snapshot.Snapshot {
	t.Helper()
	var snap *snapshot.Snapshot
	tmuxtest.WaitFor(t, 10*time.Second, what, func() bool {
		snap, _ = e.latest(t)
		return snap != nil && cond(snap)
	})
	return snap
}

// waitForeground waits for the pane's foreground program to be name.
func (e *env) waitForeground(t *testing.T, pane, name string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, name+" in "+pane, func() bool {
		out, err := e.tmux.Output(context.Background(), "display-message", "-p", "-t", pane, "#{pane_current_command}")
		return err == nil && out == name
	})
}

func (e *env) waitContent(t *testing.T, pane, text string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, fmt.Sprintf("%q in %s", text, pane), func() bool {
		out, err := e.tmux.Output(context.Background(), "capture-pane", "-p", "-S", "-", "-t", pane)
		return err == nil && strings.Contains(out, text)
	})
}

func (e *env) sessions(t *testing.T) []string {
	t.Helper()
	out, err := e.tmux.Output(context.Background(), "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return nil
	}
	names := strings.Split(out, "\n")
	slices.Sort(names)
	return names
}

func (e *env) serverRunning() bool {
	_, err := e.tmux.Run(context.Background(), "list-sessions")
	return err == nil
}

// paneIDsAre is a layout without its pane ids, which a restored window
// does not keep.
var paneIDsAre = regexp.MustCompile(`"I":"%[0-9]+"`)

// comparableState is snap as a restore must bring it back: layouts without
// pane ids, and no attach times.
func comparableState(snap *snapshot.Snapshot) string {
	c := *snap
	c.Time = time.Time{}
	c.Sessions = slices.Clone(snap.Sessions)
	for i := range c.Sessions {
		s := &c.Sessions[i]
		s.LastAttached = 0
		s.Windows = slices.Clone(s.Windows)
		for j := range s.Windows {
			s.Windows[j].Layout = paneIDsAre.ReplaceAllString(s.Windows[j].Layout, "")
		}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		panic(err) // a Snapshot always marshals
	}
	return string(b)
}

// Save, kill the server, restore, compare: sessions, windows, indexes,
// names, layouts, folders, the active window and pane, zoom, programs,
// @revive_cmd, window and pane ids, and scrollback.
func TestSaveKillRestore(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "set -g @revive_programs 'watchprog'\n")
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	e.Link(t, "watchprog", sleepPath)
	dirA, dirB := e.mkdir(t, "proj-a"), e.mkdir(t, "proj-a/sub dir#1")

	e.start(t, "proj-a", dirA)
	e.mustTmux(t, "rename-window", "-t", "=proj-a:0", "edit")
	e.mustTmux(t, "split-window", "-t", "=proj-a:0", "-c", dirB)
	e.mustTmux(t, "split-window", "-h", "-t", "=proj-a:0.0", "-c", dirA)
	e.mustTmux(t, "select-layout", "-t", "=proj-a:0", "main-vertical")
	e.mustTmux(t, "select-pane", "-t", "=proj-a:0.1")
	e.mustTmux(t, "new-window", "-d", "-t", "=proj-a:3", "-c", dirB)
	e.mustTmux(t, "split-window", "-t", "=proj-a:3", "-c", dirA)
	e.mustTmux(t, "resize-pane", "-Z", "-t", "=proj-a:3.0")
	e.mustTmux(t, "new-window", "-t", "=proj-a:1", "-c", dirA)
	e.mustTmux(t, "send-keys", "-t", "=proj-a:1", "watchprog 1000", "Enter")
	e.waitForeground(t, "=proj-a:1", "watchprog")

	e.mustTmux(t, "new-session", "-d", "-s", "proj-b", "-c", dirB, "-x", "100", "-y", "30")
	e.mustTmux(t, "rename-window", "-t", "=proj-b:0", "w#1")
	e.mustTmux(t, "set-option", "-p", "-t", "=proj-b:0.0", "@revive_cmd", "claude --resume "+sessionUUID)
	e.mustTmux(t, "send-keys", "-t", "=proj-b:0.0", "echo marker-$((6*7))", "Enter")
	e.waitContent(t, "=proj-b:0.0", "marker-42")

	e.saveNow(t) // gives the new panes their ids, which capture needs
	e.revive(t, "capture")
	before := e.waitSnapshot(t, "the full state saved", func(s *snapshot.Snapshot) bool {
		return s.Panes() == 7 && strings.Contains(comparableState(s), `"watchprog"`) && strings.Contains(comparableState(s), sessionUUID)
	})
	_, beforeEntry := e.latest(t)
	for _, want := range []string{`"name": "edit"`, `"name": "w#1"`, `"zoomed": true`, `"index": 3`, `"cwd": "` + dirB + `"`} {
		if !strings.Contains(comparableState(before), want) {
			t.Errorf("snapshot lacks %s:\n%s", want, comparableState(before))
		}
	}

	e.mustTmux(t, "kill-server")
	time.Sleep(500 * time.Millisecond) // for hooks run at shutdown
	if after, en := e.latest(t); en.Path != beforeEntry.Path || !snapshot.Equal(after, before) {
		t.Fatalf("kill-server changed the snapshot: %s → %s", beforeEntry.Path, en.Path)
	}

	out := e.revive(t, "restore")
	if !strings.Contains(out, "new sessions: proj-a, proj-b") {
		t.Errorf("restore said:\n%s", out)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the resume command to run", func() bool { return len(e.Calls("claude")) == 1 })
	e.waitForeground(t, "=proj-a:1", "watchprog")
	after := e.waitSnapshot(t, "the restored state saved", func(s *snapshot.Snapshot) bool {
		return comparableState(s) == comparableState(before)
	})
	if got, want := comparableState(after), comparableState(before); got != want {
		t.Errorf("restored:\n%s\nwant:\n%s", got, want)
	}
	if c := e.Calls("claude"); len(c) != 1 || !slices.Equal(c[0].Args, []string{"--resume", sessionUUID}) {
		t.Errorf("claude calls = %v, want one with --resume %s", c, sessionUUID)
	}
	e.waitContent(t, "=proj-b:0.0", "marker-42")
	if got := e.mustTmux(t, "display-message", "-p", "-t", "=proj-b:0", "#{window_name} #{automatic-rename}"); got != "w#1 0" {
		t.Errorf("window name, automatic-rename = %q, want %q", got, "w#1 0")
	}
}

// A save after kill-server or SIGTERM finds no server and writes nothing,
// whatever hooks tmux runs on the way down.
func TestServerStopKeepsTheSnapshot(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"kill-server", "SIGTERM"} {
		t.Run(stop, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, "")
			e.start(t, "proj-a", e.Home)
			e.mustTmux(t, "new-session", "-d", "-s", "proj-b")
			e.mustTmux(t, "split-window", "-t", "=proj-b:0")
			before := e.waitSnapshot(t, "both sessions saved", func(s *snapshot.Snapshot) bool { return s.Panes() == 3 })
			entries, err := e.store.Entries()
			if err != nil {
				t.Fatal(err)
			}
			if stop == "SIGTERM" {
				pid := e.mustTmux(t, "display-message", "-p", "#{pid}")
				n, err := strconv.Atoi(pid)
				if err != nil {
					t.Fatal(err)
				}
				if err := syscall.Kill(n, syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			} else {
				e.mustTmux(t, "kill-server")
			}
			tmuxtest.WaitFor(t, 5*time.Second, "the server to stop", func() bool { return !e.serverRunning() })
			time.Sleep(time.Second) // for hooks run at shutdown
			if got := e.saveNow(t); got != "no server" {
				t.Errorf("save after %s = %q, want no server", stop, got)
			}
			after, err := e.store.Entries()
			if err != nil {
				t.Fatal(err)
			}
			latest, _ := e.latest(t)
			if !slices.Equal(after, entries) || !snapshot.Equal(latest, before) {
				t.Errorf("%s changed the snapshots: %v → %v", stop, entries, after)
			}
		})
	}
}

// A save that would lose panes while systemd is stopping writes nothing:
// at shutdown, panes may die before tmux does.
func TestShutdownGuard(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	state := filepath.Join(e.Home, "systemd-state")
	e.Stub(t, "systemctl", "#!/bin/sh\ncat \"$HOME/systemd-state\" 2>/dev/null\n")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "split-window", "-t", "=proj-a:0")
	e.mustTmux(t, "split-window", "-t", "=proj-a:0")
	e.waitSnapshot(t, "three panes saved", func(s *snapshot.Snapshot) bool { return s.Panes() == 3 })

	if err := os.WriteFile(state, []byte("stopping\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustTmux(t, "kill-pane", "-t", "=proj-a:0.2")
	if got := e.saveNow(t); got != "stopping" {
		t.Errorf("save while stopping = %q, want stopping", got)
	}
	if snap, _ := e.latest(t); snap.Panes() != 3 {
		t.Errorf("snapshot has %d panes, want the 3 from before the shutdown", snap.Panes())
	}
	if log, _ := os.ReadFile(filepath.Join(e.store.Dir, "log")); !strings.Contains(string(log), "save skipped: shutting down") {
		t.Errorf("log does not record the skipped save:\n%s", log)
	}

	if err := os.WriteFile(state, []byte("running\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustTmux(t, "kill-pane", "-t", "=proj-a:0.1")
	e.waitSnapshot(t, "the closed pane dropped", func(s *snapshot.Snapshot) bool { return s.Panes() == 1 })
}

// When systemctl cannot be reached, a save that would lose panes writes
// nothing rather than failing open; saves that lose nothing still proceed.
func TestShutdownGuardUnknownState(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	state := filepath.Join(e.Home, "systemd-state")
	e.Stub(t, "systemctl", "#!/bin/sh\nif [ -f \"$HOME/systemd-state\" ]; then cat \"$HOME/systemd-state\"; else echo 'Failed to connect to bus' >&2; exit 1; fi\n")
	if err := os.WriteFile(state, []byte("running\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "split-window", "-t", "=proj-a:0")
	e.waitSnapshot(t, "two panes saved", func(s *snapshot.Snapshot) bool { return s.Panes() == 2 })

	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	e.mustTmux(t, "kill-pane", "-t", "=proj-a:0.1")
	if got := e.saveNow(t); got != "shutdown unknown" {
		t.Errorf("save with unreachable systemd = %q, want shutdown unknown", got)
	}
	if snap, _ := e.latest(t); snap.Panes() != 2 {
		t.Errorf("snapshot has %d panes, want the 2 from before", snap.Panes())
	}
	if log, _ := os.ReadFile(filepath.Join(e.store.Dir, "log")); !strings.Contains(string(log), "save skipped: shutdown state unknown") {
		t.Errorf("log does not record the skipped save:\n%s", log)
	}

	if err := os.WriteFile(state, []byte("running\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.saveNow(t)
	e.waitSnapshot(t, "the closed pane dropped once systemd responds", func(s *snapshot.Snapshot) bool { return s.Panes() == 1 })
}

// A save while systemd is stopping that would drop a pane's command writes
// nothing either: an agent can die before tmux does, and its pane would
// come back without it.
func TestShutdownGuardKeepsCommands(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	state := filepath.Join(e.Home, "systemd-state")
	e.Stub(t, "systemctl", "#!/bin/sh\ncat \"$HOME/systemd-state\" 2>/dev/null\n")
	e.start(t, "proj-a", e.Home)
	cmd := "tmux-agent revive claude 11111111-2222-4333-8444-555555555555"
	command := func(s *snapshot.Snapshot) string { return s.Sessions[0].Windows[0].Panes[0].Command }
	e.mustTmux(t, "set-option", "-p", "-t", "=proj-a:0.0", "@revive_cmd", cmd)
	e.waitSnapshot(t, "the command saved", func(s *snapshot.Snapshot) bool { return command(s) == cmd })

	if err := os.WriteFile(state, []byte("stopping\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustTmux(t, "set-option", "-pu", "-t", "=proj-a:0.0", "@revive_cmd")
	if got := e.saveNow(t); got != "stopping" {
		t.Errorf("save while stopping = %q, want stopping", got)
	}
	if snap, _ := e.latest(t); command(snap) != cmd {
		t.Errorf("saved command = %q, want %q from before the shutdown", command(snap), cmd)
	}

	if err := os.WriteFile(state, []byte("running\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.saveNow(t)
	e.waitSnapshot(t, "the command dropped", func(s *snapshot.Snapshot) bool { return command(s) == "" })
}

// A save while systemd is stopping that would drop a pane's program writes
// nothing either: nvim or ssh can die before tmux does, and its pane would
// come back as a plain shell.
func TestShutdownGuardKeepsPrograms(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "set -g @revive_programs 'watchprog'\n")
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	e.Link(t, "watchprog", sleepPath)
	state := filepath.Join(e.Home, "systemd-state")
	e.Stub(t, "systemctl", "#!/bin/sh\ncat \"$HOME/systemd-state\" 2>/dev/null\n")
	e.start(t, "proj-a", e.Home)
	want := []string{"watchprog", "1000"}
	program := func(s *snapshot.Snapshot) []string { return s.Sessions[0].Windows[0].Panes[0].Program }
	e.mustTmux(t, "send-keys", "-t", "=proj-a:0.0", "watchprog 1000", "Enter")
	e.waitForeground(t, "=proj-a:0.0", "watchprog")
	e.saveNow(t)
	e.waitSnapshot(t, "the program saved", func(s *snapshot.Snapshot) bool { return slices.Equal(program(s), want) })

	if err := os.WriteFile(state, []byte("stopping\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustTmux(t, "send-keys", "-t", "=proj-a:0.0", "C-c")
	tmuxtest.WaitFor(t, 10*time.Second, "the program gone", func() bool {
		out, err := e.tmux.Output(context.Background(), "display-message", "-p", "-t", "=proj-a:0.0", "#{pane_current_command}")
		return err == nil && out != "watchprog"
	})
	if got := e.saveNow(t); got != "stopping" {
		t.Errorf("save while stopping = %q, want stopping", got)
	}
	if snap, _ := e.latest(t); !slices.Equal(program(snap), want) {
		t.Errorf("saved program = %q, want %q from before the shutdown", program(snap), want)
	}

	if err := os.WriteFile(state, []byte("running\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.saveNow(t)
	e.waitSnapshot(t, "the program dropped", func(s *snapshot.Snapshot) bool { return len(program(s)) == 0 })
}

// A server attach or restore has not marked never saves, so it cannot
// replace the snapshot a restore still needs.
func TestUnreadyServerSavesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a")
	e.mustTmux(t, "new-window", "-t", "=proj-a:")
	if got := e.saveNow(t); got != "not ready" {
		t.Errorf("save = %q, want not ready", got)
	}
	if es, _ := e.store.Entries(); len(es) != 0 {
		t.Errorf("snapshots = %v, want none", es)
	}
}

// Sessions in @skip_sessions are not saved, and a server with only those
// saves nothing, so the last real state stays.
func TestSaveLeavesOutSkippedSessions(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.mkdir(t, "proj-a"))
	e.mustTmux(t, "new-session", "-d", "-s", "ov-nvim-proj-a")
	e.mustTmux(t, "new-session", "-d", "-s", "ov-shell-proj-a")
	e.saveNow(t) // a hook may have saved first
	snap, _ := e.latest(t)
	if snap == nil || len(snap.Sessions) != 1 || snap.Sessions[0].Name != "proj-a" {
		t.Fatalf("sessions = %+v, want proj-a only", snap)
	}
	if id := e.mustTmux(t, "show-options", "-p", "-qv", "-t", "=ov-nvim-proj-a:", "@revive_pane"); strings.TrimSpace(id) != "" {
		t.Errorf("skipped pane got the id %q", id)
	}

	e.mustTmux(t, "kill-session", "-t", "=proj-a")
	if got := e.saveNow(t); got != "no server" {
		t.Errorf("save with only skipped sessions = %q, want no server", got)
	}
	if after, _ := e.latest(t); after == nil || after.Sessions[0].Name != "proj-a" {
		t.Errorf("latest = %+v, want the proj-a snapshot kept", after)
	}
}

// A pane marked @revive_skip (tmux-agent's sidebar) is not saved, and its
// window's layout is saved without it, scaled to the whole window.
func TestSaveLeavesOutSkippedPanes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "split-window", "-h", "-t", "=proj-a:")
	e.mustTmux(t, "split-window", "-v", "-t", "=proj-a:")
	// Marked in the split's command, as tmux-agent's panel is: the hooks'
	// background save cannot land in between.
	panel := strings.TrimSpace(e.mustTmux(t, "split-window", "-h", "-b", "-f", "-l", "20", "-t", "=proj-a:", "-P", "-F", "#{pane_id}", ";",
		"set-option", "-p", "@revive_skip", "1"))
	e.saveNow(t)
	snap, _ := e.latest(t)
	if snap == nil || snap.Panes() != 3 {
		t.Fatalf("snapshot = %+v, want 3 panes", snap)
	}
	if id := e.mustTmux(t, "show-options", "-p", "-qv", "-t", panel, "@revive_pane"); strings.TrimSpace(id) != "" {
		t.Errorf("the skipped pane got the id %q", id)
	}
	w := snap.Sessions[0].Windows[0]
	l, err := layout.Parse(w.Layout)
	if err != nil {
		t.Fatalf("layout %q: %v", w.Layout, err)
	}
	if ids := l.Panes(); len(ids) != 3 || slices.Contains(ids, panel) {
		t.Errorf("layout panes = %v, want the 3 others", ids)
	}
	if l.Root.X != 0 || l.Root.W != w.Width || l.Root.H != w.Height {
		t.Errorf("layout root = %+v, want the whole %dx%d window", l.Root, w.Width, w.Height)
	}
}

// The hooks tmux-init sets save after structural changes and after
// @revive_cmd changes, without anyone running save.
func TestHooksSave(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.waitSnapshot(t, "the first save", func(s *snapshot.Snapshot) bool { return s.Panes() == 1 })
	e.mustTmux(t, "new-window", "-t", "=proj-a:")
	e.waitSnapshot(t, "a new window saved", func(s *snapshot.Snapshot) bool { return s.Windows() == 2 })
	e.mustTmux(t, "split-window", "-t", "=proj-a:1")
	e.waitSnapshot(t, "a split saved", func(s *snapshot.Snapshot) bool { return s.Panes() == 3 })
	e.mustTmux(t, "set-option", "-p", "-t", "=proj-a:1.0", "@revive_cmd", "nvim notes")
	e.waitSnapshot(t, "@revive_cmd saved", func(s *snapshot.Snapshot) bool {
		return strings.Contains(comparableState(s), `"command": "nvim notes"`)
	})
	e.mustTmux(t, "set-option", "-p", "-t", "=proj-a:1.1", "@revive_cmd", "printf 'a\nb'")
	e.waitSnapshot(t, "a command with a newline saved", func(s *snapshot.Snapshot) bool {
		return strings.Contains(comparableState(s), `"command": "printf 'a\nb'"`)
	})
	e.mustTmux(t, "rename-session", "-t", "=proj-a", "proj-z")
	e.waitSnapshot(t, "a rename saved", func(s *snapshot.Snapshot) bool { return s.Sessions[0].Name == "proj-z" })
	e.mustTmux(t, "kill-window", "-t", "=proj-z:0")
	e.waitSnapshot(t, "a closed window dropped", func(s *snapshot.Snapshot) bool { return s.Windows() == 1 })
}

// tmux-init sets its hooks at [20] only: running it again leaves no
// duplicates, and tmux-agent's [10] and tmux.conf's own [0] stay.
func TestTmuxInitOwnsIndex20(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a")
	e.mustTmux(t, "set-hook", "-g", "session-created[10]", "display-message agent")
	e.mustTmux(t, "set-hook", "-g", "session-created[0]", "display-message mine")
	e.revive(t, "tmux-init")
	e.revive(t, "tmux-init")
	out := e.mustTmux(t, "show-hooks", "-g", "session-created")
	lines := strings.Split(out, "\n")
	if len(lines) != 3 {
		t.Fatalf("session-created hooks:\n%s\nwant [0], [10] and [20]", out)
	}
	for i, idx := range []string{"[0]", "[10]", "[20]"} {
		if !strings.HasPrefix(lines[i], "session-created"+idx) {
			t.Errorf("hook %d = %q, want session-created%s", i, lines[i], idx)
		}
	}
	if !strings.Contains(lines[2], "tmux-revive --tmux-hook save") {
		t.Errorf("[20] = %q, want tmux-revive --tmux-hook save", lines[2])
	}
}

// A hook's save that fails shows nothing in tmux, which prints a background
// job's output or failure into its client's current pane (and tmux 3.8
// crashes when that client's session has no window): its error goes to the
// log alone.
func TestTmuxHookFailureShowsNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	// No save can take the queue's lock, from before the first hook: every
	// save fails.
	lock := filepath.Join(e.RuntimeDir, "tmux-revive", "queue.lock")
	if err := os.MkdirAll(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(lock); err != nil {
			t.Error(err)
		}
	})
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a")
	e.mustTmux(t, "set-option", "-g", revive.OptReady, "1")
	log := filepath.Join(e.store.Dir, "log")
	e.mustTmux(t, "new-window", "-t", "=proj-a:") // its hooks save
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, _ := os.ReadFile(log) // none yet until a save logs
		for l := range strings.SplitSeq(e.mustTmux(t, "list-panes", "-a", "-F", "#{pane_in_mode} #{pane_id}"), "\n") {
			if p, ok := strings.CutPrefix(l, "1 "); ok {
				t.Fatalf("pane %s shows the hook's output: %q", p, e.mustTmux(t, "capture-pane", "-p", "-M", "-t", p))
			}
		}
		if strings.Contains(string(data), "save") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 10s: no error of save in the log %q, and no pane shows anything", data)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A hook's save whose program dies outside Go's error handling (the
// runtime's fatal errors, a shell that cannot run it) shows nothing in
// tmux either.
func TestTmuxHookDeathShowsNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a")
	ran := filepath.Join(e.Home, "ran")
	// tmux-init's own jobs can start after the swap: they get the real
	// program.
	realDir := filepath.Join(e.Dir, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Link before atomic rename so tmux-revive is never absent while tmux-init
	// hooks are still starting.
	if err := os.Link(filepath.Join(e.Bin, "tmux-revive"), filepath.Join(realDir, "tmux-revive")); err != nil {
		t.Fatal(err)
	}
	stubTmp := filepath.Join(e.Bin, ".tmux-revive.stub")
	stubBody := "#!/bin/sh\ncase \"$*\" in *save*) ;; *) exec " + realDir + "/tmux-revive \"$@\" ;; esac\n" +
		"echo fatal error >&2\n: > " + ran + "\nexit 3\n"
	if err := os.WriteFile(stubTmp, []byte(stubBody), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stubTmp, filepath.Join(e.Bin, "tmux-revive")); err != nil {
		t.Fatal(err)
	}
	e.mustTmux(t, "new-window", "-t", "=proj-a:") // its hooks save
	tmuxtest.WaitFor(t, 10*time.Second, "the hook's job to run", func() bool {
		_, err := os.Stat(ran)
		return err == nil
	})
	deadline := time.Now().Add(2 * time.Second) // tmux handles the job's end right after it
	for time.Now().Before(deadline) {
		for l := range strings.SplitSeq(e.mustTmux(t, "list-panes", "-a", "-F", "#{pane_in_mode} #{pane_id}"), "\n") {
			if p, ok := strings.CutPrefix(l, "1 "); ok {
				t.Fatalf("pane %s shows the hook's end: %q", p, e.mustTmux(t, "capture-pane", "-p", "-M", "-t", p))
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// tmux-revive attach in a terminal, with a server that takes connections
// but does not answer (stopped, as a starved one is in effect), exits
// non-zero with the reason instead of hanging, so the terminal's script
// can give the user a shell.
func TestAttachFailsWhenServerDoesNotAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a")
	var pid int
	if _, err := fmt.Sscan(e.mustTmux(t, "display-message", "-p", "#{pid}"), &pid); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGCONT) }) // the server's cleanup needs it to answer
	c := e.Terminal(t, "exec tmux-revive attach", 100, 30)
	tmuxtest.WaitFor(t, 30*time.Second, "tmux-revive attach to exit", func() bool {
		done, _ := c.Exited()
		return done
	})
	_, err := c.Exited()
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 3 {
		t.Errorf("attach exited %v, want exit code 3; output %q", err, c.Output())
	}
	if out := c.Output(); !strings.Contains(out, "tmux-revive attach: tmux does not answer: ") {
		t.Errorf("attach printed %q, want the reason after \"tmux-revive attach: tmux does not answer: \"", out)
	}
}

// writeSnapshot writes a snapshot of one session with one pane.
func (e *env) writeSnapshot(t *testing.T, sessions []snapshot.Session) {
	t.Helper()
	snap := &snapshot.Snapshot{Version: snapshot.Version, Time: time.Now().Add(-time.Minute), Sessions: sessions}
	if _, err := e.store.Write(snap, "", 0); err != nil {
		t.Fatal(err)
	}
}

func oneShell(name, id, dir, command string) snapshot.Session {
	return snapshot.Session{Name: name, Windows: []snapshot.Window{{
		ID: "w" + id, AutoRename: true, Width: 100, Height: 30, Active: true,
		Panes: []snapshot.Pane{{ID: "p" + id, Cwd: dir, Active: true, Command: command}},
	}}}
}

// slowShell starts like a zsh with a slow config: nothing on screen and no
// echo for a while, then it throws away whatever was typed, and only then
// runs a shell with a prompt. Keys sent too early are lost.
const slowShell = `#!/bin/bash
stty -echo
sleep 2.5
while read -r -t 0.2 -n 10000 _; do :; done
stty echo
exec /bin/sh
`

// A restore into a slow shell runs each resume command exactly once.
func TestSlowShellGetsTheCommandOnce(t *testing.T) {
	t.Parallel()
	tmuxtest.Require(t, "bash")
	e := newEnv(t, "")
	shell := filepath.Join(e.Bin, "slowsh")
	if err := os.WriteFile(shell, []byte(slowShell), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(e.ConfigHome, "tmux", "tmux.conf")
	if err := os.WriteFile(conf, []byte(baseConfig+"set -g default-shell "+shell+"\n"+initLine), 0o600); err != nil {
		t.Fatal(err)
	}
	e.writeSnapshot(t, []snapshot.Session{
		oneShell("proj-a", "1", e.Home, "claude --resume "+sessionUUID),
		oneShell("proj-b", "2", e.Home, "claude --resume 99999999-2222-4333-8444-555555555555"),
	})
	out := e.revive(t, "restore")
	if !strings.Contains(out, "commands typed: 2") {
		t.Errorf("restore said:\n%s", out)
	}
	time.Sleep(time.Second) // a second run would show by now
	calls := e.Calls("claude")
	var ids []string
	for _, c := range calls {
		ids = append(ids, strings.Join(c.Args, " "))
	}
	slices.Sort(ids)
	want := []string{"--resume " + sessionUUID, "--resume 99999999-2222-4333-8444-555555555555"}
	if !slices.Equal(ids, want) {
		t.Errorf("claude ran with %q, want each resume once: %q", ids, want)
	}
}

// A pane the user scrolls (copy mode) while restore waits for its shell
// still gets its command, once.
func TestScrolledPaneGetsTheCommand(t *testing.T) {
	t.Parallel()
	tmuxtest.Require(t, "bash")
	e := newEnv(t, "")
	gate := filepath.Join(e.Home, "gate")
	shell := filepath.Join(e.Bin, "gatedsh")
	script := "#!/bin/bash\nuntil [[ -e " + gate + " ]]; do sleep 0.05; done\nexec /bin/sh\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(e.ConfigHome, "tmux", "tmux.conf")
	if err := os.WriteFile(conf, []byte(baseConfig+"set -g default-shell "+shell+"\n"+initLine), 0o600); err != nil {
		t.Fatal(err)
	}
	e.writeSnapshot(t, []snapshot.Session{oneShell("proj-a", "1", e.Home, "claude --resume "+sessionUUID)})
	done := make(chan string, 1)
	go func() {
		out, _ := e.Cmd(t, "tmux-revive", "restore").CombinedOutput()
		done <- string(out)
	}()
	tmuxtest.WaitFor(t, 10*time.Second, "the restored pane", func() bool {
		_, err := e.tmux.Run(context.Background(), "copy-mode", "-t", "proj-a:0.0")
		return err == nil
	})
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out := <-done; !strings.Contains(out, "commands typed: 1") {
		t.Errorf("restore said:\n%s", out)
	}
	time.Sleep(time.Second) // a second run would show by now
	var runs []string
	for _, c := range e.Calls("claude") {
		runs = append(runs, strings.Join(c.Args, " "))
	}
	if want := []string{"--resume " + sessionUUID}; !slices.Equal(runs, want) {
		t.Errorf("claude ran with %q, want %q", runs, want)
	}
}

// prefix X on the last session: forget-session, then kill-session ends
// the server, and the session does not come back.
func TestForgottenLastSessionStaysClosed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.waitSnapshot(t, "the first save", func(s *snapshot.Snapshot) bool { return len(s.Sessions) == 1 })
	e.revive(t, "forget-session", "proj-a")
	e.mustTmux(t, "kill-session", "-t", "=proj-a")
	tmuxtest.WaitFor(t, 5*time.Second, "the server to exit", func() bool { return !e.serverRunning() })
	if snap, _ := e.latest(t); len(snap.Sessions) != 0 {
		t.Fatalf("snapshot still has %d sessions", len(snap.Sessions))
	}
	if out := e.revive(t, "restore"); !strings.Contains(out, "nothing to restore") {
		t.Errorf("restore said:\n%s", out)
	}
	if e.serverRunning() {
		t.Errorf("restore started a server with sessions %v", e.sessions(t))
	}
}

// prefix X with other sessions left: the session stays closed, the others
// come back after kill-server.
func TestForgottenSessionStaysClosed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "new-session", "-d", "-s", "proj-b")
	e.waitSnapshot(t, "both saved", func(s *snapshot.Snapshot) bool { return len(s.Sessions) == 2 })
	e.revive(t, "forget-session", "proj-b")
	e.mustTmux(t, "kill-session", "-t", "=proj-b")
	e.mustTmux(t, "kill-server")
	e.revive(t, "restore")
	if got := e.sessions(t); !slices.Equal(got, []string{"proj-a"}) {
		t.Errorf("sessions = %v, want [proj-a]", got)
	}
}

// Detaching the last client changes nothing in the snapshot.
func TestDetachKeepsEverything(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "new-session", "-d", "-s", "proj-b")
	e.waitSnapshot(t, "both saved", func(s *snapshot.Snapshot) bool { return len(s.Sessions) == 2 })
	c := e.Terminal(t, "exec tmux attach-session -t =proj-a", 100, 30)
	tmuxtest.WaitFor(t, 5*time.Second, "the client", func() bool {
		out, _ := e.tmux.Output(context.Background(), "list-clients")
		return out != ""
	})
	c.Close()
	tmuxtest.WaitFor(t, 5*time.Second, "the client to go", func() bool {
		out, _ := e.tmux.Output(context.Background(), "list-clients")
		return out == ""
	})
	e.saveNow(t)
	if snap, _ := e.latest(t); len(snap.Sessions) != 2 || snap.Panes() != 2 {
		t.Errorf("after detach: %d sessions, %d panes; want 2 and 2", len(snap.Sessions), snap.Panes())
	}
}

// restore adds back only what the server lacks: a window closed since
// comes back from an older snapshot, windows the server has are left.
func TestRestoreAddsOnlyWhatIsMissing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "new-window", "-t", "=proj-a:")
	e.mustTmux(t, "rename-window", "-t", "=proj-a:1", "keep-me")
	e.waitSnapshot(t, "two windows saved", func(s *snapshot.Snapshot) bool {
		return strings.Contains(comparableState(s), `"name": "keep-me"`)
	})
	es, err := e.store.Entries()
	if err != nil {
		t.Fatal(err)
	}
	withWindow := filepath.Base(es[len(es)-1].Path)
	e.mustTmux(t, "kill-window", "-t", "=proj-a:1")
	e.waitSnapshot(t, "the closed window dropped", func(s *snapshot.Snapshot) bool { return s.Windows() == 1 })

	if out := e.revive(t, "restore"); !strings.Contains(out, "nothing to restore") {
		t.Errorf("restore from the newest snapshot said:\n%s", out)
	}
	if out := e.revive(t, "restore", "--from", withWindow); !strings.Contains(out, "restored the snapshot") {
		t.Errorf("restore --from said:\n%s", out)
	}
	got := e.mustTmux(t, "list-windows", "-t", "=proj-a", "-F", "#{window_name}")
	if !strings.Contains(got, "keep-me") || strings.Count(got, "\n") != 1 {
		t.Errorf("windows after restore --from:\n%s\nwant the first and keep-me", got)
	}
}

// A command with a newline in it is not typed: the shell would run its
// first line at once, before the check that the text arrived whole, and
// each retry would run it again.
func TestCommandWithNewlineIsNotTyped(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.writeSnapshot(t, []snapshot.Session{oneShell("proj-a", "1", e.Home, "claude one\nclaude two")})
	out := e.revive(t, "restore")
	if !strings.Contains(out, "not typed") || !strings.Contains(out, "proj-a:0.0") {
		t.Errorf("restore said:\n%s", out)
	}
	time.Sleep(time.Second) // a run would show by now
	if c := e.Calls("claude"); len(c) != 0 {
		t.Errorf("claude ran %d times, want never: %v", len(c), c)
	}
}

// One window tmux refuses costs only that window: the windows after it
// and every split are still made.
func TestRestoreGoesOnPastARefusedWindow(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	two := func(index int, id string) snapshot.Window {
		return snapshot.Window{Index: index, ID: "w" + id, AutoRename: true, Width: 100, Height: 30, Panes: []snapshot.Pane{
			{Index: 0, ID: "p" + id + "a", Cwd: e.Home, Active: true},
			{Index: 1, ID: "p" + id + "b", Cwd: e.Home},
		}}
	}
	refused := two(-1, "2") // tmux: "can't find window: -1"
	e.writeSnapshot(t, []snapshot.Session{{Name: "proj-a", Windows: []snapshot.Window{two(0, "1"), refused, two(2, "3")}}})
	out, err := e.Cmd(t, "tmux-revive", "restore").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "create windows") {
		t.Errorf("restore: err=%v, want the refused window reported:\n%s", err, out)
	}
	got := e.mustTmux(t, "list-panes", "-s", "-t", "=proj-a", "-F", "#{window_index} #{@revive_pane}")
	want := "0 p1a\n0 p1b\n2 p3a\n2 p3b"
	if got != want {
		t.Errorf("panes:\n%s\nwant:\n%s", got, want)
	}
}

// A window whose saved index is already taken by a live window gets a free
// index without colliding with a later saved window's free saved index.
func TestRestoreIndexCollisionKeepsLaterWindow(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "rename-window", "-t", "=proj-a:0", "live")
	e.mustTmux(t, "set-option", "-w", "-t", "=proj-a:0", "@revive_id", "w-live")
	snap := &snapshot.Snapshot{
		Version: snapshot.Version,
		Time:    time.Now().Add(-time.Hour),
		Sessions: []snapshot.Session{{
			Name: "proj-a",
			Windows: []snapshot.Window{
				{Index: 0, ID: "w-collide", Name: "saved-0", Width: 100, Height: 30, Panes: []snapshot.Pane{{Index: 0, ID: "p1", Cwd: e.Home, Active: true}}},
				{Index: 1, ID: "w-free", Name: "saved-1", Width: 100, Height: 30, Panes: []snapshot.Pane{{Index: 0, ID: "p2", Cwd: e.Home, Active: true}}},
			},
		}},
	}
	en, err := e.store.Write(snap, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	e.revive(t, "restore", "--from", filepath.Base(en.Path))
	got := e.mustTmux(t, "list-windows", "-t", "=proj-a", "-F", "#{window_index} #{@revive_id} #{window_name}")
	want := "0 w-live live\n1 w-free saved-1\n2 w-collide saved-0"
	if got != want {
		t.Errorf("windows:\n%s\nwant:\n%s", got, want)
	}
}

// A session tmux refuses is not reported as created: the summary names
// only the sessions the server has.
func TestRestoreReportsOnlyTheSessionsMade(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	refused := oneShell("proj-a", "1", e.Home, "")
	refused.Windows[0].Width = 100000 // tmux: "width too large"
	e.writeSnapshot(t, []snapshot.Session{refused, oneShell("proj-b", "2", e.Home, "")})
	out, err := e.Cmd(t, "tmux-revive", "restore").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "create sessions") {
		t.Errorf("restore: err=%v, want the refused session reported:\n%s", err, out)
	}
	if got := e.mustTmux(t, "list-sessions", "-F", "#{session_name}"); got != "proj-b" {
		t.Fatalf("sessions = %q, want proj-b alone", got)
	}
	if !strings.Contains(string(out), "new sessions: proj-b\n") {
		t.Errorf("restore said:\n%s\nwant \"new sessions: proj-b\"", out)
	}
}

// A restore whose typing runs past its deadline still marks the server
// ready: a server left unmarked never saves again.
func TestRestorePastItsDeadlineMarksReady(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	sleeper := filepath.Join(e.Bin, "noprompt")
	if err := os.WriteFile(sleeper, []byte("#!/bin/sh\nexec sleep 1000\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(e.ConfigHome, "tmux", "tmux.conf")
	if err := os.WriteFile(conf, []byte(baseConfig+"set -g default-shell "+sleeper+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.writeSnapshot(t, []snapshot.Session{oneShell("proj-a", "1", e.Home, "claude --resume "+sessionUUID)})
	snap, en := e.latest(t)
	r := &revive.Reviver{
		Tmux: e.tmux, Store: e.store, LockDir: filepath.Join(e.RuntimeDir, "tmux-revive"),
		Stopping: func(context.Context) (bool, error) { return false, nil },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	rep, _ := r.Restore(ctx, snap, en)
	if len(rep.NotTyped) != 1 {
		t.Errorf("not typed = %v, want the one pane with no shell", rep.NotTyped)
	}
	if got := e.mustTmux(t, "show-options", "-gv", "@revive_ready"); got != "1" {
		t.Errorf("@revive_ready = %q, want 1", got)
	}
}

// The panes a restore could not type into are named in the snapshot's
// order, whichever gave up first: the first pane's shell never shows a
// prompt, so it fails at the deadline, long after the second pane's
// command is refused for its newline.
func TestRestoreNamesNotTypedPanesInOrder(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	sleeper := filepath.Join(e.Bin, "noprompt")
	if err := os.WriteFile(sleeper, []byte("#!/bin/sh\nexec sleep 1000\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(e.ConfigHome, "tmux", "tmux.conf")
	if err := os.WriteFile(conf, []byte(baseConfig+"set -g default-shell "+sleeper+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.writeSnapshot(t, []snapshot.Session{{Name: "proj-a", Windows: []snapshot.Window{{
		ID: "w1", AutoRename: true, Width: 100, Height: 30, Active: true,
		Panes: []snapshot.Pane{
			{Index: 0, ID: "p1a", Cwd: e.Home, Active: true, Command: "claude --resume " + sessionUUID},
			{Index: 1, ID: "p1b", Cwd: e.Home, Command: "claude one\nclaude two"},
		},
	}}}})
	snap, en := e.latest(t)
	r := &revive.Reviver{
		Tmux: e.tmux, Store: e.store, LockDir: filepath.Join(e.RuntimeDir, "tmux-revive"),
		Stopping: func(context.Context) (bool, error) { return false, nil },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	rep, _ := r.Restore(ctx, snap, en)
	if want := []string{"proj-a:0.0", "proj-a:0.1"}; !slices.Equal(rep.NotTyped, want) {
		t.Errorf("not typed = %v, want %v", rep.NotTyped, want)
	}
}

// A restored pane whose id a live pane already has (the pane moved to
// another window since) gets no id of its own: two panes with one id
// would write one scrollback file.
func TestRestoreKeepsPaneIDsUnique(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "set-option", "-p", "-t", "=proj-a:0.0", "@revive_pane", "pdup")
	snap := &snapshot.Snapshot{
		Version: snapshot.Version, Time: time.Now().Add(-time.Hour),
		Sessions: []snapshot.Session{oneShell("proj-b", "dup", e.Home, "")},
	}
	en, err := e.store.Write(snap, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	e.revive(t, "restore", "--from", filepath.Base(en.Path))
	e.saveNow(t)
	got := strings.Split(e.mustTmux(t, "list-panes", "-a", "-F", "#{@revive_pane}"), "\n")
	slices.Sort(got)
	if len(got) != 2 || got[0] == got[1] || !slices.Contains(got, "pdup") {
		t.Errorf("pane ids = %q, want pdup and a new one", got)
	}
}

// A pane with nothing above its prompt has no scrollback: the prompt line
// is not saved, or a restore would show it twice.
func TestCaptureOfAFreshPaneIsEmpty(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.saveNow(t)
	id := e.mustTmux(t, "display-message", "-p", "-t", "=proj-a:0.0", "#{@revive_pane}")
	tmuxtest.WaitFor(t, 10*time.Second, "the prompt", func() bool {
		out, err := e.tmux.Output(context.Background(), "display-message", "-p", "-t", "=proj-a:0.0", "#{cursor_x}")
		return err == nil && out != "0"
	})
	e.revive(t, "capture")
	path, err := e.store.ScrollbackPath(id)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || len(b) != 0 {
		t.Errorf("scrollback = %q, %v; want an empty file", b, err)
	}
}

// A pane that runs a full-screen program when its scrollback is captured
// comes back with what its shell showed before the program: the history
// and the screen the program covers, not the program's own screen.
func TestCaptureOfAFullScreenProgram(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "send-keys", "-t", "=proj-a:0.0", "echo marker-$((6*7))", "Enter")
	e.waitContent(t, "=proj-a:0.0", "marker-42")
	e.mustTmux(t, "send-keys", "-t", "=proj-a:0.0", `printf '\033[?1049h\033[Hfull-screen'; sleep 1000`, "Enter")
	tmuxtest.WaitFor(t, 10*time.Second, "the alternate screen", func() bool {
		out, err := e.tmux.Output(context.Background(), "display-message", "-p", "-t", "=proj-a:0.0", "#{alternate_on}")
		return err == nil && out == "1"
	})
	e.saveNow(t)
	id := e.mustTmux(t, "display-message", "-p", "-t", "=proj-a:0.0", "#{@revive_pane}")
	e.revive(t, "capture")
	path, err := e.store.ScrollbackPath(id)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "marker-42") || strings.Contains(string(b), "full-screen\n") {
		t.Fatalf("scrollback = %q, %v; want the shell's lines, without the program's screen", b, err)
	}

	e.mustTmux(t, "kill-server")
	time.Sleep(500 * time.Millisecond) // for hooks run at shutdown
	e.revive(t, "restore")
	e.waitContent(t, "=proj-a:0.0", "marker-42")
}

// @revive_snapshots sets how many snapshots a save keeps.
func TestSnapshotsOption(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "set -g @revive_snapshots 3\n")
	e.start(t, "proj-a", e.Home)
	for i := range 5 {
		e.mustTmux(t, "new-window", "-d", "-t", "=proj-a:")
		e.saveNow(t)
		e.waitSnapshot(t, "the new window saved", func(s *snapshot.Snapshot) bool { return s.Panes() == i+2 })
	}
	if es, err := e.store.Entries(); err != nil || len(es) != 3 {
		t.Errorf("snapshots kept = %d, %v; want 3", len(es), err)
	}
}

// Forget on a server that is not ready respects @revive_snapshots instead of
// pruning to DefaultKeep.
func TestForgetNotReadyRespectsSnapshotsOption(t *testing.T) {
	t.Parallel()
	const keep = snapshot.DefaultKeep + 5
	e := newEnv(t, fmt.Sprintf("set -g @revive_snapshots %d\n", keep))
	base := time.Now().Add(-time.Hour)
	for i := range snapshot.DefaultKeep + 2 {
		snap := &snapshot.Snapshot{
			Version: snapshot.Version,
			Time:    base.Add(time.Duration(i) * time.Minute),
			Sessions: []snapshot.Session{
				oneShell("proj-a", "a", e.Home, ""),
				oneShell("proj-b", "b", e.Home, ""),
			},
		}
		if _, err := e.store.Write(snap, "", keep); err != nil {
			t.Fatal(err)
		}
	}
	// Not ready: server started without restore, so Forget edits the latest
	// snapshot directly.
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a", "-c", e.Home, "-x", "120", "-y", "40")
	e.revive(t, "forget-session", "proj-a")
	es, err := e.store.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if want := snapshot.DefaultKeep + 3; len(es) != want {
		t.Errorf("snapshots kept = %d, want %d", len(es), want)
	}
	snap, _ := e.latest(t)
	if len(snap.Sessions) != 1 || snap.Sessions[0].Name != "proj-b" {
		t.Errorf("latest sessions = %+v, want only proj-b", snap.Sessions)
	}
}

// paint waits until restore places its pane (gives it its saved id, which
// comes after the window's layout), so the shell it starts reads the pane's
// final width. A split restore makes changes size right after it starts.
func TestPaintWaitsForItsPane(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	dir := e.mkdir(t, "proj-a")
	// Not ready, as a server mid-restore: no save gives the pane its id.
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a", "-c", dir, "-x", "120", "-y", "40")
	file := filepath.Join(dir, "saved.txt")
	if err := os.WriteFile(file, []byte("painted-line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pane := e.mustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "tmux-revive paint "+shell.Quote(file))
	time.Sleep(500 * time.Millisecond)
	if out := e.mustTmux(t, "capture-pane", "-p", "-t", pane); strings.Contains(out, "painted-line") {
		t.Fatal("painted before restore placed the pane")
	}
	e.mustTmux(t, "set-option", "-p", "-t", pane, "@revive_pane", "0123456789ab")
	tmuxtest.WaitFor(t, 2*time.Second, "the scrollback once the pane is placed", func() bool {
		out, err := e.tmux.Output(context.Background(), "capture-pane", "-p", "-t", pane)
		return err == nil && strings.Contains(out, "painted-line")
	})
}

// A Capture that runs right after Restore unlocks, before paint has read
// the scrollback file and printed it, must neither overwrite nor prune the
// pane's scrollback file. Once paint finishes, Capture records the pane
// normally.
func TestRestorePaintProtectedFromCapture(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	dir := e.mkdir(t, "proj-a")
	gateDir := t.TempDir()
	started := filepath.Join(gateDir, "started")
	goFile := filepath.Join(gateDir, "go")
	realSelf := filepath.Join(e.Bin, "tmux-revive")
	wrapper := filepath.Join(gateDir, "gated-revive")
	script := fmt.Sprintf("#!/bin/sh\n: > %s\nwhile [ ! -e %s ]; do sleep 0.02; done\nexec %s \"$@\"\n",
		shell.Quote(started), shell.Quote(goFile), shell.Quote(realSelf))
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	const paneID = "0123456789ab"
	const savedText = "saved-scrollback\n"
	if _, err := e.store.WriteScrollback(paneID, []byte(savedText)); err != nil {
		t.Fatal(err)
	}
	snap := &snapshot.Snapshot{
		Version: snapshot.Version,
		Sessions: []snapshot.Session{{
			Name: "proj-a",
			Windows: []snapshot.Window{{
				ID:     "win-1",
				Index:  0,
				Name:   "sh",
				Width:  80,
				Height: 24,
				Active: true,
				Panes: []snapshot.Pane{{
					ID:     paneID,
					Index:  0,
					Cwd:    dir,
					Active: true,
				}},
			}},
		}},
	}
	r := &revive.Reviver{
		Tmux:    e.tmux,
		Store:   e.store,
		LockDir: filepath.Join(e.RuntimeDir, "tmux-revive"),
		Self:    wrapper,
	}
	if _, err := r.Restore(context.Background(), snap, snapshot.Entry{}); err != nil {
		t.Fatalf("Restore() err = %v", err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "paint wrapper started", func() bool {
		_, err := os.Stat(started)
		return err == nil
	})

	// Capture while paint is still blocked before reading the scrollback file.
	if err := r.Capture(context.Background()); err != nil {
		t.Fatalf("Capture() while paint blocked = %v", err)
	}
	sbPath, err := e.store.ScrollbackPath(paneID)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(sbPath); err != nil || string(b) != savedText {
		t.Fatalf("scrollback while paint blocked = %q, %v; want %q", b, err, savedText)
	}

	// Release paint and wait for it to print the scrollback and clear @revive_painting.
	if err := os.WriteFile(goFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pane := strings.TrimSpace(e.mustTmux(t, "list-panes", "-t", "=proj-a:0", "-F", "#{pane_id}"))
	tmuxtest.WaitFor(t, 5*time.Second, "paint finished and cleared @revive_painting", func() bool {
		v, ok, err := e.tmux.Option(context.Background(), "-p", pane, revive.OptPainting)
		if err != nil || !ok || v != "0" {
			return false
		}
		out, err := e.tmux.Output(context.Background(), "capture-pane", "-p", "-t", pane)
		return err == nil && strings.Contains(out, "saved-scrollback")
	})

	// Now Capture should record the painted scrollback normally.
	if err := r.Capture(context.Background()); err != nil {
		t.Fatalf("Capture() after paint finished = %v", err)
	}
	if b, err := os.ReadFile(sbPath); err != nil || !strings.Contains(string(b), "saved-scrollback") {
		t.Errorf("scrollback after paint finished = %q, %v; want %q", b, err, "saved-scrollback")
	}
}

// When list-panes returns empty output (exit 0), Capture returns early
// without pruning existing scrollback files.
func TestCaptureEmptyListPanesDoesNotPrune(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	called := filepath.Join(t.TempDir(), "list-panes.called")
	fakeTmux := filepath.Join(e.Bin, "tmux")
	script := fmt.Sprintf("#!/bin/sh\nfor a in \"$@\"; do\n  if [ \"$a\" = \"list-panes\" ]; then\n    : > %s\n    exit 0\n  fi\ndone\necho 2000\n",
		shell.Quote(called))
	if err := os.WriteFile(fakeTmux, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.WriteScrollback("saved-p1", []byte("kept\n")); err != nil {
		t.Fatal(err)
	}

	e.revive(t, "capture")

	if _, err := os.Stat(called); err != nil {
		t.Fatalf("fake tmux list-panes was not called: %v", err)
	}
	p, err := e.store.ScrollbackPath("saved-p1")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "kept\n" {
		t.Errorf("saved-p1 scrollback = %q, %v; want %q", b, err, "kept\n")
	}
}

// sizeShell logs, when it runs as a pane's shell (no arguments) in a
// placed pane, the terminal size it starts with and the size tmux gives
// its pane, in a file named after the pane's saved id.
const sizeShell = `#!/bin/sh
if [ $# -eq 0 ]; then
  id=$(tmux display-message -p -t "$TMUX_PANE" '#{@revive_pane}')
  pane=$(tmux display-message -p -t "$TMUX_PANE" '#{pane_height} #{pane_width}')
  [ -n "$id" ] && echo "$(stty size) / $pane" >"$SIZE_LOG/$id"
fi
exec /bin/sh "$@"
`

// A shell that restore starts in a split pane, after its scrollback, reads
// the pane's final size. tmux sets a pane's terminal size a moment after
// its layout: zsh, started at the old width, marks its prompt with "%".
func TestRestoredShellReadsItsPaneSize(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	logDir := e.mkdir(t, "sizes")
	sh := filepath.Join(e.Bin, "sizesh")
	if err := os.WriteFile(sh, []byte(sizeShell), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(e.ConfigHome, "tmux", "tmux.conf")
	config := baseConfig + "set -g default-shell " + sh + "\nset-environment -g SIZE_LOG " + logDir + "\n" + initLine
	if err := os.WriteFile(conf, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := e.mkdir(t, "proj-a")
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a", "-c", dir, "-x", "160", "-y", "40")
	e.revive(t, "tmux-init")
	e.mustTmux(t, "split-window", "-h", "-t", "=proj-a:0", "-c", dir)
	e.mustTmux(t, "split-window", "-v", "-t", "=proj-a:0", "-c", dir)
	panes := strings.Fields(e.mustTmux(t, "list-panes", "-t", "=proj-a:0", "-F", "#{pane_id}"))
	for i, p := range panes {
		e.mustTmux(t, "send-keys", "-t", p, fmt.Sprintf("echo line-%d", i), "Enter")
		e.waitContent(t, p, fmt.Sprintf("line-%d\n", i))
	}
	e.saveNow(t)
	e.revive(t, "capture")
	e.mustTmux(t, "kill-server")
	time.Sleep(500 * time.Millisecond) // for hooks run at shutdown
	if err := os.RemoveAll(logDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}

	e.revive(t, "restore")
	var logs []os.DirEntry
	tmuxtest.WaitFor(t, 10*time.Second, "a size from each restored shell", func() bool {
		var err error
		logs, err = os.ReadDir(logDir)
		return err == nil && len(logs) == len(panes)
	})
	for _, l := range logs {
		b, err := os.ReadFile(filepath.Join(logDir, l.Name()))
		if err != nil {
			t.Fatal(err)
		}
		tty, pane, _ := strings.Cut(strings.TrimSpace(string(b)), " / ")
		if tty != pane {
			t.Errorf("pane %s: the shell started at %s (rows cols), the pane is %s", l.Name(), tty, pane)
		}
	}
}

// A failed restore still marks the server ready, and protects its source
// snapshot so later saves do not push it out; a later successful restore of
// that snapshot clears the protection.
func TestFailedRestoreProtectsSourceSnapshot(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "set -g @revive_snapshots 2\n")
	refused := oneShell("proj-a", "1", e.Home, "")
	refused.Windows[0].Width = 100000 // tmux: "width too large"
	e.writeSnapshot(t, []snapshot.Session{refused, oneShell("proj-b", "2", e.Home, "")})
	_, src := e.latest(t)

	out, err := e.Cmd(t, "tmux-revive", "restore").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "create sessions") {
		t.Fatalf("restore: err=%v, want the refused session reported:\n%s", err, out)
	}
	if got := e.protected(t); !slices.Equal(got, []string{src.Path}) {
		t.Fatalf("Protected = %v, want [%s]", got, src.Path)
	}

	// Write enough new snapshots to push out unprotected history past @revive_snapshots.
	for i := range 4 {
		e.mustTmux(t, "new-window", "-d", "-t", "=proj-b:")
		e.saveNow(t)
		e.waitSnapshot(t, "the new window saved", func(s *snapshot.Snapshot) bool { return s.Panes() == i+2 })
	}
	es, err := e.store.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 3 || es[0].Path != src.Path {
		t.Fatalf("entries = %v, want protected %s plus 2 newest", es, src.Path)
	}
	if _, err := e.store.Load(src.Path); err != nil {
		t.Errorf("protected source snapshot unreadable: %v", err)
	}

	// A successful restore of a protected snapshot clears its protection
	// while leaving other protected snapshots pinned.
	good := oneShell("proj-c", "3", e.Home, "")
	goodSnap := &snapshot.Snapshot{Version: snapshot.Version, Time: time.Now(), Sessions: []snapshot.Session{good}}
	goodEntry, err := e.store.Write(goodSnap, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.Protect(goodEntry.Path); err != nil {
		t.Fatal(err)
	}
	e.revive(t, "restore", "--from", filepath.Base(goodEntry.Path))
	if got := e.protected(t); !slices.Equal(got, []string{src.Path}) {
		t.Errorf("Protected after successful restore = %v, want [%s]", got, src.Path)
	}
}
