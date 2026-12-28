package cli

import (
	"context"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-revive/internal/revive"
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

// A hook's save that waits out its settle holds the queue. The save before
// a capture must not leave its work to that one: the capture runs first,
// and skips each pane that has no id yet.
func TestSaveAndCaptureSavesBehindAQueuedSave(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Command: "echo line-one; exec cat"})
	s.MustTmux(t, "set-option", "-g", revive.OptReady, "1")
	pane := strings.TrimSpace(s.Display(t, "=main:", "#{pane_id}"))
	s.WaitForContent(t, pane, "line-one")

	a := newApp("dev", io.Discard, io.Discard, func(string) string { return "" })
	a.tmux = &tmux.Client{Socket: s.Socket, Env: s.Environ(), Timeout: 5 * time.Second}
	a.r.Tmux = a.tmux
	a.store.Dir = t.TempDir()
	a.r.LockDir = t.TempDir()

	unqueue, ok, err := lockfile.TryLock(filepath.Join(a.r.LockDir, "queue.lock"))
	if err != nil || !ok {
		t.Fatalf("the queue's lock: ok=%v, err=%v", ok, err)
	}
	defer unqueue()

	a.saveAndCapture(context.Background(), 10*time.Second, "shutdown")

	id := strings.TrimSpace(s.Display(t, pane, "#{"+revive.OptPaneID+"}"))
	if id == "" {
		t.Fatal("the pane has no id: the save left it to the queued one")
	}
	path, err := a.store.ScrollbackPath(id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the pane's scrollback: %v", err)
	}
	if !strings.Contains(string(got), "line-one") {
		t.Errorf("scrollback = %q, want line-one in it", got)
	}
}
