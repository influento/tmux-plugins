package selftest_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-revive/internal/revive"
	"github.com/influento/tmux-plugins/tmux-revive/internal/selftest"
)

func TestMain(m *testing.M) { selftest.Main(m) }

// A save holds its queue lock through its settle time, before it reads
// tmux: one with a long settle time is a save that waits to run.
func TestWaitIdleWaitsForASave(t *testing.T) {
	t.Parallel()
	lockDir := t.TempDir()
	saveCtx, stopSave := context.WithCancel(context.Background())
	defer stopSave()
	saved := make(chan error, 1)
	go func() {
		r := &revive.Reviver{LockDir: lockDir}
		for {
			// A look of WaitIdle's can hold the queue lock at this moment:
			// the save then does nothing, without an error, and starts again.
			if _, err := r.Save(saveCtx, time.Hour); err != nil {
				saved <- err
				return
			}
		}
	}()

	// WaitIdle gives the context's error only for a lock that is held.
	giveUp := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		err := selftest.WaitIdle(ctx, lockDir)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if time.Now().After(giveUp) {
			t.Fatal("WaitIdle returned while a save waited to run")
		}
		time.Sleep(time.Millisecond)
	}

	stopSave()
	if err := <-saved; !errors.Is(err, context.Canceled) {
		t.Fatalf("the save ended with %v, want its context's end", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := selftest.WaitIdle(ctx, lockDir); err != nil {
		t.Fatalf("WaitIdle with no save: %v", err)
	}
}
