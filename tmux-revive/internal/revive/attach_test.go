package revive_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-revive/internal/revive"
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
)

// restores counts the restores in tmux-revive's log.
func (e *env) restores(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.store.Dir, "log"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), " restore from=")
}

// openedHere counts this process's open files on path.
func openedHere(t *testing.T, path string) int {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, fd := range fds {
		if target, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name())); err == nil && target == path {
			n++
		}
	}
	return n
}

// An attach that read the server as not ready, then waited on the save
// lock while a restore held it, finds the server ready under the lock and
// does not restore on top of that restore.
func TestAttachBehindARestoreDoesNotRestoreAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.mustTmux(t, "new-session", "-d", "-s", "proj-x")
	e.writeSnapshot(t, []snapshot.Session{oneShell("proj-a", "1", e.Home, "")})
	lockDir := filepath.Join(e.RuntimeDir, "tmux-revive")
	saveLock := filepath.Join(lockDir, "save.lock")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, saveLock)
	if err != nil {
		t.Fatal(err)
	}
	r := &revive.Reviver{
		Tmux: e.tmux, Store: e.store, LockDir: lockDir,
		Stopping: func(context.Context) (bool, error) { return false, nil },
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.Attach(ctx, "")
		done <- err
	}()
	// Lock opens the file once and then polls: a second open file is the
	// attach waiting.
	tmuxtest.WaitFor(t, 5*time.Second, "attach to wait on the save lock", func() bool {
		return openedHere(t, saveLock) >= 2
	})
	e.mustTmux(t, "set-option", "-g", revive.OptReady, "1")
	unlock()
	if err := <-done; err != nil {
		t.Fatalf("attach: %v", err)
	}
	if got := e.restores(t); got != 0 {
		t.Errorf("restores = %d, want 0", got)
	}
	if got := e.sessions(t); !slices.Equal(got, []string{"proj-x"}) {
		t.Errorf("sessions = %v, want [proj-x]", got)
	}
}

// clientOn waits for a client on session and returns its tty.
func (e *env) clientOn(t *testing.T, session string) string {
	t.Helper()
	tty := ""
	tmuxtest.WaitFor(t, 10*time.Second, "a client on "+session, func() bool {
		out, err := e.tmux.Output(context.Background(), "list-clients", "-F", "#{client_session} #{client_tty}")
		if err != nil {
			return false
		}
		for line := range strings.SplitSeq(out, "\n") {
			if s, ty, _ := strings.Cut(line, " "); s == session {
				tty = ty
				return true
			}
		}
		return false
	})
	return tty
}

// sessionOf waits for a client on tty and returns its session.
func (e *env) sessionOf(t *testing.T, tty string) string {
	t.Helper()
	session := ""
	tmuxtest.WaitFor(t, 10*time.Second, "a client on "+tty, func() bool {
		out, err := e.tmux.Output(context.Background(), "list-clients", "-F", "#{client_tty} #{client_session}")
		if err != nil {
			return false
		}
		for line := range strings.SplitSeq(out, "\n") {
			if ty, s, _ := strings.Cut(line, " "); ty == tty {
				session = s
				return true
			}
		}
		return false
	})
	return session
}

// clientsBeforeDeath starts proj-a, proj-b and proj-c, opens a terminal on
// each, proj-c's last so that it is the session used last, saves, and
// kills the server. Each terminal runs after[session] once its client
// exits, else keeps its tty open: a new terminal must not get it. It
// returns each session's tty.
func (e *env) clientsBeforeDeath(t *testing.T, after map[string]string) map[string]string {
	t.Helper()
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "new-session", "-d", "-s", "proj-b")
	e.mustTmux(t, "new-session", "-d", "-s", "proj-c")
	ttys := map[string]string{}
	for _, s := range []string{"proj-a", "proj-b", "proj-c"} {
		if s == "proj-c" {
			time.Sleep(1100 * time.Millisecond) // session times have one-second resolution
		}
		then := after[s]
		if then == "" {
			then = "exec cat"
		}
		e.Terminal(t, fmt.Sprintf("tmux attach-session -t =%s; %s", s, then), 100, 30)
		ttys[s] = e.clientOn(t, s)
	}
	e.saveNow(t)
	snap, _ := e.latest(t)
	if len(snap.Clients) != 3 {
		t.Fatalf("saved clients = %+v, want one per session", snap.Clients)
	}
	pid := e.mustTmux(t, "display-message", "-p", "#{pid}")
	e.mustTmux(t, "kill-server")
	// A terminal's attach starts a new server as soon as this one dies.
	tmuxtest.WaitFor(t, 5*time.Second, "the server to go", func() bool {
		now, err := e.tmux.Output(context.Background(), "display-message", "-p", "#{pid}")
		return err != nil || now != pid
	})
	return ttys
}

// After the server died, each terminal's attach --reattach lands on the
// session its tty had; the first restores, the others do not; a tty no
// saved client had lands on the session used last.
func TestReattachLandsOnTheTtysSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	gate := filepath.Join(e.Home, "go-b")
	ttys := e.clientsBeforeDeath(t, map[string]string{
		"proj-a": "exec tmux-revive attach --reattach",
		"proj-b": fmt.Sprintf("while [ ! -e %s ]; do sleep 0.05; done; exec tmux-revive attach --reattach", gate),
	})
	if s := e.sessionOf(t, ttys["proj-a"]); s != "proj-a" {
		t.Errorf("proj-a's terminal on %q, want proj-a", s)
	}
	// proj-a is now the only session a client attached to.
	e.Terminal(t, "exec tmux-revive attach --reattach", 100, 30)
	other := ""
	tmuxtest.WaitFor(t, 10*time.Second, "a new terminal to attach", func() bool {
		out, err := e.tmux.Output(context.Background(), "list-clients", "-F", "#{client_tty} #{client_session}")
		if err != nil {
			return false
		}
		for line := range strings.SplitSeq(out, "\n") {
			if ty, s, _ := strings.Cut(line, " "); ty != ttys["proj-a"] {
				other = s
				return true
			}
		}
		return false
	})
	if other != "proj-a" {
		t.Errorf("a new terminal on %q, want proj-a, the session used last", other)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if s := e.sessionOf(t, ttys["proj-b"]); s != "proj-b" {
		t.Errorf("proj-b's terminal on %q, want proj-b", s)
	}
	if got := e.restores(t); got != 1 {
		t.Errorf("restores = %d, want 1", got)
	}
}

// Without --reattach the tty counts for nothing: Linux reuses a tty, and a
// new window must not take an old client's session.
func TestAttachWithoutReattachIgnoresTheTty(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	ttys := e.clientsBeforeDeath(t, map[string]string{"proj-b": "exec tmux-revive attach"})
	if s := e.sessionOf(t, ttys["proj-b"]); s != "proj-c" {
		t.Errorf("proj-b's terminal on %q, want proj-c, the session used last", s)
	}
}

// gatedShell starts like slowShell, but stays slow until its gate file
// exists: no echo, and whatever was typed meanwhile is thrown away.
const gatedShell = `#!/bin/bash
stty -echo
while [ ! -e %s ]; do sleep 0.05; done
while read -r -t 0.2 -n 10000 _; do :; done
stty echo
exec /bin/sh
`

// A terminal attaches once the layout is back: a shell that is slow to
// start delays its own command, not the terminal. The save lock stays held
// until the command is typed, so no save sees the shell without it.
func TestAttachDoesNotWaitForASlowShell(t *testing.T) {
	t.Parallel()
	tmuxtest.Require(t, "bash")
	e := newEnv(t, "")
	gate := filepath.Join(e.Home, "shell-go")
	shell := filepath.Join(e.Bin, "gatedsh")
	if err := os.WriteFile(shell, fmt.Appendf(nil, gatedShell, gate), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(e.ConfigHome, "tmux", "tmux.conf")
	if err := os.WriteFile(conf, []byte(baseConfig+"set -g default-shell "+shell+"\n"+initLine), 0o600); err != nil {
		t.Fatal(err)
	}
	e.writeSnapshot(t, []snapshot.Session{oneShell("proj-a", "1", e.Home, "claude --resume "+sessionUUID)})

	e.Terminal(t, "exec tmux-revive attach", 100, 30)
	e.clientOn(t, "proj-a")
	if c := e.Calls("claude"); len(c) != 0 {
		t.Errorf("claude calls = %v before the shell started, want none", c)
	}
	unlock, free, err := lockfile.TryLock(filepath.Join(e.RuntimeDir, "tmux-revive", "save.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if free {
		unlock()
		t.Error("the save lock is free before the command is typed")
	}

	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the resume command to run", func() bool { return len(e.Calls("claude")) == 1 })
	tmuxtest.WaitFor(t, 10*time.Second, "the restore's log line", func() bool { return e.restores(t) == 1 })
	data, err := os.ReadFile(filepath.Join(e.store.Dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), " typed=1 not_typed=0") {
		t.Errorf("the log lacks \"typed=1 not_typed=0\":\n%s", data)
	}
	// The process that typed is a child of the terminal's tmux client,
	// which must not keep it, defunct, for as long as the terminal is open.
	pid := e.mustTmux(t, "list-clients", "-F", "#{client_pid}")
	tmuxtest.WaitFor(t, 10*time.Second, "the client to have no child left", func() bool {
		kids, err := os.ReadFile(filepath.Join("/proc", pid, "task", pid, "children"))
		return err == nil && strings.TrimSpace(string(kids)) == ""
	})
}

// When no other process takes the typing, attach types the commands
// itself before it returns.
func TestAttachTypesItselfWhenNoProcessTakesIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.writeSnapshot(t, []snapshot.Session{oneShell("proj-a", "1", e.Home, "claude --resume "+sessionUUID)})
	asked := 0
	r := &revive.Reviver{
		Tmux: e.tmux, Store: e.store, LockDir: filepath.Join(e.RuntimeDir, "tmux-revive"),
		Stopping: func(context.Context) (bool, error) { return false, nil },
		TypeLater: func(*os.File, []byte) error {
			asked++
			return errors.New("no process")
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	target, err := r.Attach(ctx, "")
	if target != "proj-a" || err != nil {
		t.Fatalf("Attach = (%q, %v), want (proj-a, nil)", target, err)
	}
	if asked != 1 {
		t.Errorf("TypeLater ran %d times, want 1", asked)
	}
	data, err := os.ReadFile(filepath.Join(e.store.Dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), " typed=1 not_typed=0") {
		t.Errorf("the log lacks \"typed=1 not_typed=0\" once attach returned:\n%s", data)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the resume command to run", func() bool { return len(e.Calls("claude")) == 1 })
}
