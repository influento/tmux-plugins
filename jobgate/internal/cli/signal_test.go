package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// trapped writes a script that notes its parent, jobgate, in began and each
// SIGINT in ints, and ends at a SIGTERM.
func trapped(t *testing.T, sb *tmuxtest.Sandbox) (script, began, ints string) {
	t.Helper()
	script, began, ints = filepath.Join(sb.Dir, "trapped"), filepath.Join(sb.Dir, "began"), filepath.Join(sb.Dir, "ints")
	body := "trap 'echo int >> " + ints + "' INT\ntrap 'exit 0' TERM\n" +
		"echo $PPID > " + began + ".new; mv " + began + ".new " + began + "\n" +
		"while :; do sleep 0.05; done\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return script, began, ints
}

func TestTerminalInterruptReachesCommandOnce(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	script, began, ints := trapped(t, sb)
	// A shell stays above jobgate: script(1) stops with its own child.
	term := sb.Terminal(t, "jobgate run -- sh "+script+"; true", 80, 24)
	tmuxtest.WaitFor(t, 3*time.Second, "the command", exists(began))
	b, err := os.ReadFile(began)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	// jobgate stands still until the command took the terminal's SIGINT, so
	// one it passes on is a second one, not merged with the first.
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	term.Type(t, "\x03")
	tmuxtest.WaitFor(t, 3*time.Second, "the command's SIGINT", exists(ints))
	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	// jobgate takes signals in order: once its SIGTERM reached the command,
	// it is done with the SIGINT.
	tmuxtest.WaitFor(t, 3*time.Second, "the command's end", func() bool {
		if ended, _ := term.Exited(); ended {
			return true
		}
		_ = syscall.Kill(pid, syscall.SIGTERM) // gone already is fine
		return false
	})
	if b, err = os.ReadFile(ints); err != nil || string(b) != "int\n" {
		t.Errorf("one Ctrl-C gave the command %q (%v), want one SIGINT", b, err)
	}
}

// timeout(1) runs its command in a process group of its own, which the
// terminal's Ctrl-C does not reach.
func TestTerminalInterruptReachesOtherGroup(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	script, began, ints := trapped(t, sb)
	term := sb.Terminal(t, "exec jobgate run -- timeout 20 sh "+script, 80, 24)
	tmuxtest.WaitFor(t, 3*time.Second, "the command", exists(began))
	term.Type(t, "\x03")
	tmuxtest.WaitFor(t, 3*time.Second, "the command's SIGINT", exists(ints))
}

func TestInterruptWithoutTerminalPassedOn(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	script, began, ints := trapped(t, sb)
	cmd := sb.Cmd(t, "jobgate", "run", "--", "sh", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // the tests may run in a terminal
	j := startCmd(t, cmd)
	tmuxtest.WaitFor(t, 3*time.Second, "the command", exists(began))
	if err := j.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 3*time.Second, "the command's SIGINT", exists(ints))
}
