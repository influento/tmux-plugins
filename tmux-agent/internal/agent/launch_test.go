package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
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

type finishBudgetTmux struct {
	liveOut string

	mainDeadline   time.Time
	signalDeadline time.Time
	sweepDeadline  time.Time
	closeDeadline  time.Time
}

func (f *finishBudgetTmux) Run(ctx context.Context, args ...string) (string, error) {
	if slices.Contains(args, "wait-for") {
		f.signalDeadline, _ = ctx.Deadline()
		time.Sleep(15 * time.Millisecond)
	}
	return "", nil
}

func (f *finishBudgetTmux) Output(ctx context.Context, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "display-message" && slices.Contains(args, liveFormat) {
		f.mainDeadline, _ = ctx.Deadline()
		time.Sleep(15 * time.Millisecond)
		return f.liveOut, nil
	}
	if len(args) > 0 && args[0] == "list-panes" {
		f.sweepDeadline, _ = ctx.Deadline()
		time.Sleep(15 * time.Millisecond)
		return "", nil
	}
	return "", nil
}

func (f *finishBudgetTmux) Option(ctx context.Context, scope, target, name string) (string, bool, error) {
	if name == attention.OptClosing {
		f.closeDeadline, _ = ctx.Deadline()
		return "1", true, nil
	}
	return "", false, nil
}

func (f *finishBudgetTmux) LoadBuffer(context.Context, string, []byte) error { return nil }

func fakeLiveOut(fields map[string]string) string {
	parts := make([]string, len(liveSpec)+handoff.OptsFields)
	for i, col := range liveSpec {
		parts[i] = fields[col.format]
	}
	return strings.Join(parts, "\x1f")
}

func TestFinishFinalStepsHaveOwnTimeouts(t *testing.T) {
	t.Parallel()
	channel := NewStartChannel()
	ft := &finishBudgetTmux{
		liveOut: fakeLiveOut(map[string]string{
			"#{pane_id}":             "%1",
			"#{" + optRun + "}":      strconv.Itoa(os.Getpid()),
			"#{" + optAgent + "}":    "fakeagent",
			"#{" + OptStarting + "}": channel,
		}),
	}
	var closedPane string
	e := &Env{
		Tmux:     ft,
		Pane:     "%1",
		Registry: NewRegistry(),
		Core: &attention.Core{
			Tmux:    ft,
			Changed: func(context.Context) {},
			Close:   func(pane string) { closedPane = pane },
		},
	}

	e.finish(Generic("fakeagent"), false, false, 0, "exit 0")

	if closedPane != "%1" {
		t.Errorf("closedPane = %q, want %%1", closedPane)
	}
	if ft.mainDeadline.IsZero() {
		t.Fatal("readLive did not receive a deadline")
	}
	if !ft.signalDeadline.After(ft.mainDeadline) {
		t.Errorf("signalStart deadline %v is not after main deadline %v", ft.signalDeadline, ft.mainDeadline)
	}
	if !ft.sweepDeadline.After(ft.signalDeadline) {
		t.Errorf("sweepOwners deadline %v is not after signalStart deadline %v", ft.sweepDeadline, ft.signalDeadline)
	}
	if !ft.closeDeadline.After(ft.sweepDeadline) {
		t.Errorf("CloseMarked deadline %v is not after sweepOwners deadline %v", ft.closeDeadline, ft.sweepDeadline)
	}
}

func TestFinishSweepOwnersHasOwnTimeoutWhenPaneGone(t *testing.T) {
	t.Parallel()
	ft := &finishBudgetTmux{liveOut: ""}
	e := &Env{
		Tmux:     ft,
		Pane:     "%1",
		Registry: NewRegistry(),
		Core: &attention.Core{
			Tmux:    ft,
			Changed: func(context.Context) {},
		},
	}

	e.finish(Generic("fakeagent"), false, false, 0, "exit 0")

	if ft.mainDeadline.IsZero() {
		t.Fatal("readLive did not receive a deadline")
	}
	if !ft.sweepDeadline.After(ft.mainDeadline) {
		t.Errorf("sweepOwners deadline %v is not after main deadline %v", ft.sweepDeadline, ft.mainDeadline)
	}
}
