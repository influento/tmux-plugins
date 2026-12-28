package revive_test

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// stoppedMark is the file stop leaves for the windows that were open.
func (e *env) stoppedMark() string {
	return filepath.Join(e.RuntimeDir, "tmux-revive", "stopped")
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestStopWithNoServer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	out, err := e.Cmd(t, "tmux-revive", "stop").CombinedOutput()
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 1 {
		t.Errorf("stop with no server: err = %v, want exit 1\n%s", err, out)
	}
	if !strings.Contains(string(out), "no tmux server") {
		t.Errorf("stop with no server says %q, want no tmux server", out)
	}
	if exists(t, e.stoppedMark()) {
		t.Error("stop wrote its mark")
	}
}

func TestStopRefusesAnAgentPane(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	pane := strings.TrimSpace(e.mustTmux(t, "display-message", "-p", "-t", "=proj-a:", "#{pane_id}"))
	e.mustTmux(t, "set-option", "-p", "-t", pane, "@agent", "claude")
	cmd := e.Cmd(t, "tmux-revive", "stop")
	cmd.Env = append(cmd.Env, "TMUX_PANE="+pane)
	out, err := cmd.CombinedOutput()
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 1 {
		t.Errorf("stop from an agent's pane: err = %v, want exit 1\n%s", err, out)
	}
	if !strings.Contains(string(out), "agent's pane") {
		t.Errorf("stop from an agent's pane says %q, want the refusal's reason", out)
	}
	if exists(t, e.stoppedMark()) {
		t.Error("stop wrote its mark")
	}
	if !e.serverRunning() {
		t.Error("the server is gone")
	}
}

func TestStopRefusesWhenNotReady(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.mustTmux(t, "new-session", "-d", "-s", "proj-a", "-c", e.Home)
	out, err := e.Cmd(t, "tmux-revive", "stop").CombinedOutput()
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 1 {
		t.Errorf("stop on a server that is not ready: err = %v, want exit 1\n%s", err, out)
	}
	if !strings.Contains(string(out), "not ready") {
		t.Errorf("stop says %q, want the refusal's reason", out)
	}
	if exists(t, e.stoppedMark()) {
		t.Error("stop wrote its mark")
	}
	if !e.serverRunning() {
		t.Error("the server is gone")
	}
}

func TestStopRefusesWhenStopping(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.mustTmux(t, "new-window", "-t", "=proj-a:")
	e.saveNow(t)
	e.Stub(t, "systemctl", "#!/bin/sh\necho stopping\nexit 1\n")
	e.mustTmux(t, "kill-window", "-t", "=proj-a:1")
	out, err := e.Cmd(t, "tmux-revive", "stop").CombinedOutput()
	if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 1 {
		t.Errorf("stop while shutting down: err = %v, want exit 1\n%s", err, out)
	}
	if !strings.Contains(string(out), "stopping") {
		t.Errorf("stop says %q, want the refusal's reason", out)
	}
	if exists(t, e.stoppedMark()) {
		t.Error("stop wrote its mark")
	}
	if !e.serverRunning() {
		t.Error("the server is gone")
	}
}

func TestStopWithOnlySkippedSessions(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "ov-scratch", e.Home)
	e.revive(t, "stop")
	tmuxtest.WaitFor(t, 5*time.Second, "the server to go", func() bool { return !e.serverRunning() })
	if !exists(t, e.stoppedMark()) {
		t.Error("stop did not write its mark")
	}
}

func TestStopThenReattachDoesNotRestore(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	rc := filepath.Join(e.Home, "rc")
	e.Terminal(t, "tmux attach-session -t =proj-a; tmux-revive attach --reattach; echo $? >rc.tmp; mv rc.tmp rc; exec cat", 100, 30)
	e.clientOn(t, "proj-a")
	e.saveNow(t)
	e.revive(t, "stop")
	tmuxtest.WaitFor(t, 10*time.Second, "attach --reattach to exit", func() bool { return exists(t, rc) })
	if b, err := os.ReadFile(rc); err != nil || strings.TrimSpace(string(b)) != "0" {
		t.Errorf("attach --reattach exit = %q (%v), want 0", b, err)
	}
	if e.serverRunning() {
		t.Errorf("a server runs, with %v", e.sessions(t))
	}
	if got := e.restores(t); got != 0 {
		t.Errorf("restores = %d, want 0", got)
	}
}

// A stop puts a new mark in the old one's place and never rewrites the
// old one: an attach --reattach that reads the mark meanwhile gets one of
// the two whole, never an empty file, which it would take for no stop.
func TestStopReplacesTheMarkWhole(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.saveNow(t)
	const old = "1\n"
	if err := os.WriteFile(e.stoppedMark(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(e.stoppedMark())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})
	e.revive(t, "stop")
	if b, err := os.ReadFile(e.stoppedMark()); err != nil || string(b) == old {
		t.Fatalf("the mark after the stop = %q (%v), want the stop's time", b, err)
	}
	b, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != old {
		t.Errorf("a reader that opened the mark before the stop reads %q, want %q", b, old)
	}
}

func TestNewTerminalAfterStopRestores(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.start(t, "proj-a", e.Home)
	e.saveNow(t)
	e.revive(t, "stop")
	tmuxtest.WaitFor(t, 5*time.Second, "the server to go", func() bool { return !e.serverRunning() })
	e.Terminal(t, "exec tmux-revive attach", 100, 30)
	e.clientOn(t, "proj-a")
	if got := e.restores(t); got != 1 {
		t.Errorf("restores = %d, want 1", got)
	}
	if exists(t, e.stoppedMark()) {
		t.Error("the mark is still there")
	}
}
