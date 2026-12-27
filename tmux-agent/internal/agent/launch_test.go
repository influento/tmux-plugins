package agent

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
)

func TestSigForwardReapedProcessIsLate(t *testing.T) {
	t.Parallel()
	trueBin, err := exec.LookPath("true")
	if err != nil {
		t.Fatalf("look up true: %v", err)
	}
	proc, err := os.StartProcess(trueBin, []string{trueBin}, &os.ProcAttr{
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
	})
	if err != nil {
		t.Fatalf("start process: %v", err)
	}
	t.Cleanup(func() { _ = proc.Release() })

	if _, err := waitAgent(proc.Pid); err != nil {
		t.Fatalf("waitAgent: %v", err)
	}

	// Simulate a signal arriving in the window after waitAgent reaped the child
	// and before fwd.end() runs.
	sigs := make(chan os.Signal, 1)
	tried := make(chan error, 1)
	fwd := startSigForward(sigs, func(s os.Signal) error {
		err := proc.Signal(s)
		tried <- err
		return err
	})

	sigs <- syscall.SIGTERM
	if sigErr := <-tried; !errors.Is(sigErr, os.ErrProcessDone) {
		t.Fatalf("proc.Signal on reaped process = %v, want %v", sigErr, os.ErrProcessDone)
	}

	killed, hungUp := fwd.end()
	close(sigs)
	late := fwd.wait()

	if killed {
		t.Errorf("killed = true, want false")
	}
	if hungUp {
		t.Errorf("hungUp = true, want false")
	}
	if late != syscall.SIGTERM {
		t.Errorf("late = %v, want %v", late, syscall.SIGTERM)
	}
}

func TestSigForwardHangupNotClearedBySIGTERM(t *testing.T) {
	t.Parallel()
	sigs := make(chan os.Signal, 2)
	seen := make(chan os.Signal, 2)
	var got []os.Signal
	fwd := startSigForward(sigs, func(s os.Signal) error {
		got = append(got, s)
		seen <- s
		return nil
	})

	sigs <- syscall.SIGHUP
	<-seen
	sigs <- syscall.SIGTERM
	<-seen

	killed, hungUp := fwd.end()
	close(sigs)
	late := fwd.wait()

	if !killed {
		t.Errorf("killed = false, want true")
	}
	if !hungUp {
		t.Errorf("hungUp = false, want true (SIGTERM must not clear earlier SIGHUP)")
	}
	if late != 0 {
		t.Errorf("late = %v, want 0", late)
	}
	want := []os.Signal{syscall.SIGHUP, syscall.SIGTERM}
	if !slices.Equal(got, want) {
		t.Errorf("forwarded = %v, want %v", got, want)
	}
}

func TestSigForwardAfterEndIsLate(t *testing.T) {
	t.Parallel()
	sigs := make(chan os.Signal, 1)
	called := false
	fwd := startSigForward(sigs, func(os.Signal) error {
		called = true
		return nil
	})

	killed, hungUp := fwd.end()
	sigs <- syscall.SIGHUP
	close(sigs)
	late := fwd.wait()

	if called {
		t.Errorf("signal function called after end")
	}
	if killed {
		t.Errorf("killed = true, want false")
	}
	if hungUp {
		t.Errorf("hungUp = true, want false")
	}
	if late != syscall.SIGHUP {
		t.Errorf("late = %v, want %v", late, syscall.SIGHUP)
	}
}

func TestSigForwardIgnoresOtherSignals(t *testing.T) {
	t.Parallel()
	sigs := make(chan os.Signal, 2)
	called := false
	fwd := startSigForward(sigs, func(os.Signal) error {
		called = true
		return nil
	})

	sigs <- syscall.SIGINT
	sigs <- syscall.SIGQUIT
	close(sigs)
	late := fwd.wait()
	killed, hungUp := fwd.end()

	if called {
		t.Errorf("signal function called for non-TERM/HUP signals")
	}
	if killed || hungUp || late != 0 {
		t.Errorf("got killed=%v hungUp=%v late=%v, want false/false/0", killed, hungUp, late)
	}
}
