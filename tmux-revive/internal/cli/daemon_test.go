package cli

import (
	"io"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

func TestMain(m *testing.M) { tmuxtest.Main(m) }

// tmux sends its run-shell jobs SIGTERM as it exits. The loop then ends,
// also while a tick's save waits on tmux: the signal ends that call.
//
// Not parallel: the signal goes to the whole test process.
func TestScrollbackLoopEndsOnSignal(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{})
	s.MustTmux(t, "set-option", "-g", "@revive_scrollback_interval", "1")

	a := newApp("dev", io.Discard, io.Discard, func(k string) string {
		if k == "TMUX" {
			return s.Socket + ",0,0"
		}
		return ""
	})
	// A call that the relay holds must not end by its own timeout.
	a.tmux = &tmux.Client{Socket: s.Socket, Env: s.Environ(), Timeout: time.Minute}
	a.r.Tmux = a.tmux
	a.store.Dir = t.TempDir()
	a.r.LockDir = t.TempDir()

	// The tick's save reads the panes first: the relay holds that call.
	inTick, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var once sync.Once
	s.Relay(t, func(c tmuxtest.Sent) bool {
		if slices.Contains(c.Args, "list-panes") {
			once.Do(func() { close(inTick) })
			<-release
		}
		return true
	})

	// A loop that does not catch the signal fails this test, and does not
	// kill the test process.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	defer signal.Stop(sig)

	done := make(chan error, 1)
	go func() { done <- a.scrollbackLoop() }()
	select {
	case <-inTick:
	case err := <-done:
		t.Fatalf("the loop ended before its first tick: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no tick after 5 s, with an interval of 1 s")
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("scrollbackLoop = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the loop still runs 2 s after SIGTERM, its tick's save waiting on tmux")
	}
}
