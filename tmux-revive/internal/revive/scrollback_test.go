package revive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
)

func setupCapturePanes(t *testing.T, texts ...string) (*tmuxtest.Server, []string) {
	t.Helper()
	cmd := func(text string) string {
		return "sh -c 'printf \"" + text + "\\n\\n\"; sleep 60'"
	}
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: cmd(texts[0])})
	s.MustTmux(t, "set-option", "-g", OptReady, "1")
	panes := make([]string, len(texts))
	panes[0] = s.Display(t, "proj-a:0.0", "#{pane_id}")
	s.MustTmux(t, "set-option", "-p", "-t", panes[0], OptPaneID, "p1")
	for i := 1; i < len(texts); i++ {
		p := strings.TrimSpace(s.MustTmux(t, "new-window", "-d", "-t", "proj-a", "-P", "-F", "#{pane_id}", cmd(texts[i])))
		s.MustTmux(t, "set-option", "-p", "-t", p, OptPaneID, fmt.Sprintf("p%d", i+1))
		panes[i] = p
	}
	for i, p := range panes {
		tmuxtest.WaitFor(t, 5*time.Second, "pane "+p+" output", func() bool {
			out, err := s.Client.Output(context.Background(), "capture-pane", "-p", "-t", p)
			if err != nil || !strings.Contains(out, texts[i]) {
				return false
			}
			y, err := s.Client.Output(context.Background(), "display-message", "-p", "-t", p, "#{cursor_y}")
			return err == nil && strings.TrimSpace(y) != "0"
		})
	}
	return s, panes
}

func captureTarget(args []string) string {
	for i, a := range args {
		if a == "-t" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestIsCaptureGone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"missing pane", &tmux.Error{Stderr: "can't find pane: %9\n"}, true},
		{"no alternate screen", &tmux.Error{Stderr: "no alternate screen\n"}, true},
		{"context canceled", &tmux.Error{Stderr: "server exited unexpectedly", Err: context.Canceled}, false},
		{"context deadline", &tmux.Error{Stderr: "can't find pane: %9", Err: context.DeadlineExceeded}, false},
		{"server exited", &tmux.Error{Stderr: "server exited unexpectedly"}, false},
		{"other tmux error", &tmux.Error{Stderr: "usage: capture-pane"}, false},
		{"non-tmux error", errors.New("can't find pane: %9"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := isCaptureGone(c.err); got != c.want {
				t.Errorf("isCaptureGone(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}

func TestCaptureStopsOnContextCancelWithoutPruning(t *testing.T) {
	t.Parallel()
	s, panes := setupCapturePanes(t, "line-1", "line-2", "line-3")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var captured []string
	s.Relay(t, func(c tmuxtest.Sent) bool {
		if len(c.Args) > 0 && c.Args[0] == "capture-pane" {
			target := captureTarget(c.Args)
			mu.Lock()
			captured = append(captured, target)
			mu.Unlock()
			if target == panes[0] {
				cancel()
			}
		}
		return true
	})

	store := &snapshot.Store{Dir: t.TempDir()}
	for _, id := range []string{"p1", "p2", "p3"} {
		if _, err := store.WriteScrollback(id, []byte("old-"+id+"\n")); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reviver{Tmux: s.Client, Store: store}

	err := r.Capture(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Capture() err = %v, want context.Canceled", err)
	}
	mu.Lock()
	got := append([]string(nil), captured...)
	mu.Unlock()
	if len(got) != 1 || got[0] != panes[0] {
		t.Errorf("capture-pane called for %v, want only [%s]", got, panes[0])
	}
	for _, id := range []string{"p2", "p3"} {
		p, err := store.ScrollbackPath(id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p); err != nil {
			t.Errorf("scrollback for %s was pruned on cancelled capture: %v", id, err)
		}
	}
}

func TestCaptureIgnoresGonePane(t *testing.T) {
	t.Parallel()
	s, panes := setupCapturePanes(t, "line-1", "line-2")

	var killErr error
	var mu sync.Mutex
	s.Relay(t, func(c tmuxtest.Sent) bool {
		if len(c.Args) > 0 && c.Args[0] == "capture-pane" && captureTarget(c.Args) == panes[0] {
			_, err := s.Client.Run(context.Background(), "kill-pane", "-t", panes[0])
			mu.Lock()
			killErr = err
			mu.Unlock()
		}
		return true
	})

	store := &snapshot.Store{Dir: t.TempDir()}
	if _, err := store.WriteScrollback("stale", []byte("old\n")); err != nil {
		t.Fatal(err)
	}
	r := &Reviver{Tmux: s.Client, Store: store}

	if err := r.Capture(context.Background()); err != nil {
		t.Fatalf("Capture() err = %v, want nil", err)
	}
	mu.Lock()
	err := killErr
	mu.Unlock()
	if err != nil {
		t.Fatalf("kill-pane inside relay failed: %v", err)
	}
	p2, err := store.ScrollbackPath("p2")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p2); err != nil || string(b) != "line-2\n" {
		t.Errorf("p2 scrollback = %q, %v; want %q", b, err, "line-2\n")
	}
	stale, err := store.ScrollbackPath("stale")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale scrollback stat err = %v, want ErrNotExist", err)
	}
}

func TestCaptureStopsWhenServerDiesMidCapture(t *testing.T) {
	t.Parallel()
	s, panes := setupCapturePanes(t, "line-1", "line-2", "line-3")

	var mu sync.Mutex
	var captured []string
	s.Relay(t, func(c tmuxtest.Sent) bool {
		if len(c.Args) > 0 && c.Args[0] == "capture-pane" {
			target := captureTarget(c.Args)
			mu.Lock()
			captured = append(captured, target)
			mu.Unlock()
			if target == panes[1] {
				return false
			}
		}
		return true
	})

	store := &snapshot.Store{Dir: t.TempDir()}
	if _, err := store.WriteScrollback("p3", []byte("old-p3\n")); err != nil {
		t.Fatal(err)
	}
	r := &Reviver{Tmux: s.Client, Store: store}

	err := r.Capture(context.Background())
	if err == nil {
		t.Fatal("Capture() err = nil, want server-exited error")
	}
	mu.Lock()
	got := append([]string(nil), captured...)
	mu.Unlock()
	if len(got) != 2 || got[0] != panes[0] || got[1] != panes[1] {
		t.Errorf("capture-pane called for %v, want [%s %s]", got, panes[0], panes[1])
	}
	p3, err := store.ScrollbackPath("p3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p3); err != nil {
		t.Errorf("scrollback for p3 was pruned when server died mid-capture: %v", err)
	}
}
