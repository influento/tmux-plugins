package tmuxtest

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Nothing started in a sandbox outlives it: a program left behind, such
// as a notifier a hook starts in the background, could write into the
// sandbox while it is removed.
func TestSandboxStopsLeftovers(t *testing.T) {
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("no /proc")
	}
	var pid int
	t.Run("sandbox", func(t *testing.T) {
		sb := NewSandbox(t)
		out, err := sb.Cmd(t, "sh", "-c", "sleep 60 >/dev/null 2>&1 & echo $!").Output()
		if err != nil {
			t.Fatal(err)
		}
		if pid, err = strconv.Atoi(strings.TrimSpace(string(out))); err != nil {
			t.Fatal(err)
		}
	})
	if pid == 0 {
		t.Fatal("no process started")
	}
	if alive(pid) {
		t.Errorf("process %d outlived its sandbox", pid)
	}
}

// A stub whose sandbox is gone exits and leaves nothing behind: a test can
// end while a stub it started still runs. Such a stub spun forever trying
// to claim a call folder, or made the sandbox's folders again in /tmp.
func TestStubStopsWithoutSandbox(t *testing.T) {
	realMkdir, err := exec.LookPath("mkdir")
	if err != nil {
		t.Skip("no mkdir")
	}
	tests := []struct {
		name  string
		setup func(t *testing.T, sb *Sandbox)
	}{
		{"gone before the call", func(t *testing.T, sb *Sandbox) {
			if err := os.RemoveAll(sb.callsDir); err != nil {
				t.Fatal(err)
			}
		}},
		{"gone during the call", func(t *testing.T, sb *Sandbox) {
			// The calls folder goes right after each folder the stub makes.
			sb.Stub(t, "mkdir", "#!/bin/sh\n"+shellQuote(realMkdir)+" \"$@\" || exit\nrm -rf \"$TMUXTEST_CALLS\"\n")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sb := NewSandbox(t)
			tt.setup(t, sb)
			cmd := sb.Cmd(t, "notify-send", "a title")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill() // it may exit in the meantime
				<-done
				t.Fatal("the stub still ran 5 s after its sandbox went")
			}
			if _, err := os.Stat(sb.callsDir); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the stub made its calls folder again (stat: %v)", err)
			}
		})
	}
}

// inDyingTest tells TestDeadTestsSandboxGoes that it runs as the test
// process that dies.
const inDyingTest = "TMUXTEST_DYING_TEST"

// A test process that dies (a signal, the panic of -test.timeout) runs no
// cleanups: its sandbox, tmux server included, ran on for weeks. The next
// process that makes a sandbox stops it and removes its folders.
func TestDeadTestsSandboxGoes(t *testing.T) {
	if os.Getenv(inDyingTest) != "" {
		sb := NewSandbox(t)
		out, err := sb.Cmd(t, "sh", "-c", "sleep 60 >/dev/null 2>&1 & echo $!").Output()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("sandbox %s %s %s", sb.Dir, sb.RuntimeDir, out)
		time.Sleep(time.Minute)
		return
	}
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("no /proc")
	}
	base, err := os.MkdirTemp(shortTempBase(), "td")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	cmd := exec.Command(os.Args[0], "-test.run=^TestDeadTestsSandboxGoes$")
	cmd.Env = append(os.Environ(), inDyingTest+"=1", "TMPDIR="+base)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var dir, rt string
	var pid int
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		if _, err := fmt.Sscanf(sc.Text(), "sandbox %s %s %d", &dir, &rt, &pid); err == nil {
			break
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait() // killed: the error says so
	if pid == 0 {
		t.Fatal("the dying test made no sandbox")
	}
	t.Cleanup(func() {
		if alive(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL) // the test failed: it may run on
		}
	})

	reapDead(base)

	if alive(pid) {
		t.Errorf("process %d of a dead test's sandbox still runs", pid)
	}
	for _, d := range []string{filepath.Dir(dir), rt} {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("folder %s of a dead test's sandbox is still there (stat: %v)", d, err)
		}
	}
}
