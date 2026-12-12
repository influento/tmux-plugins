package revive_test

import (
	"errors"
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
