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
	if Alive(pid) {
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
			t.Helper()
			if err := os.RemoveAll(sb.callsDir); err != nil {
				t.Fatal(err)
			}
		}},
		{"gone during the call", func(t *testing.T, sb *Sandbox) {
			t.Helper()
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
			done := make(chan struct{})
			go func() {
				_ = cmd.Wait() // only that it ends counts
				close(done)
			}()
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
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDeadTestsSandboxGoes$")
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
		if Alive(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL) // the test failed: it may run on
		}
	})

	reapDead(base)

	if Alive(pid) {
		t.Errorf("process %d of a dead test's sandbox still runs", pid)
	}
	for _, d := range []string{filepath.Dir(dir), rt} {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("folder %s of a dead test's sandbox is still there (stat: %v)", d, err)
		}
	}
}

// On a throttled machine the first look for a sandbox's processes can take
// all the time their end has. They ran on for hours: nothing killed them,
// and the runtime folder that the next run finds them by was gone.
func TestSandboxOutOfTimeGoes(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("no /proc")
	}
	base := t.TempDir()
	rt := filepath.Join(base, "tt1")
	dir := filepath.Join(base, "TestDead", "001")
	calls := filepath.Join(dir, "calls")
	for _, d := range []string{rt, calls} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(rt, sandboxDirFile), []byte(dir), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sleep", "60")
	cmd.Env = append(os.Environ(), "TMUXTEST_CALLS="+calls)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait() // killed: the error says so
		close(ended)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill() // gone already unless the test failed
		<-ended
	})

	endSandbox(rt, calls, 0)

	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the sandbox's process was not killed")
	}
	reapDead(base)
	for _, d := range []string{filepath.Dir(dir), rt} {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("folder %s is still there after the next run (stat: %v)", d, err)
		}
	}
}

func TestSystemctlStub(t *testing.T) {
	t.Parallel()
	sb := NewSandbox(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"is-system-running"}, "running\n"},
		{[]string{"--user", "is-system-running"}, "running\n"},
		{[]string{"--user", "daemon-reload"}, ""},
		{[]string{"--user", "start", "foo.timer"}, ""},
	} {
		out, err := sb.Cmd(t, "systemctl", tc.args...).Output()
		if err != nil {
			t.Fatalf("systemctl %v: %v", tc.args, err)
		}
		if string(out) != tc.want {
			t.Errorf("systemctl %v = %q, want %q", tc.args, out, tc.want)
		}
	}
	if got := len(sb.Calls("systemctl")); got != 4 {
		t.Errorf("recorded systemctl calls = %d, want 4", got)
	}
}
