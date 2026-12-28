package cli

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunGuardExitReasons(t *testing.T) {
	t.Parallel()

	t.Run("replaced is not re-checked after teardown", func(t *testing.T) {
		t.Parallel()
		ctx, stop := context.WithCancel(context.Background())
		var replacedCalls atomic.Int32
		replaced := func() bool {
			// Returns true once to trigger exit, then false as if a transient
			// stat failure or second rebuild occurred during teardown.
			return replacedCalls.Add(1) == 1
		}
		var workerStopped atomic.Bool
		worker := func(ctx context.Context) {
			<-ctx.Done()
			workerStopped.Store(true)
		}

		err := runGuard(ctx, stop, func() bool { return true }, replaced, time.Hour, worker)
		if !errors.Is(err, errReplaced) {
			t.Fatalf("runGuard = %v, want errReplaced", err)
		}
		if !workerStopped.Load() {
			t.Error("worker did not finish before runGuard returned")
		}
		if got := replacedCalls.Load(); got != 1 {
			t.Errorf("replaced() called %d times, want 1", got)
		}
	})

	t.Run("server end does not re-exec even if replaced", func(t *testing.T) {
		t.Parallel()
		ctx, stop := context.WithCancel(context.Background())
		var replacedCalls atomic.Int32
		replaced := func() bool {
			replacedCalls.Add(1)
			return true
		}
		var workerStopped atomic.Bool
		worker := func(ctx context.Context) {
			<-ctx.Done()
			workerStopped.Store(true)
		}

		err := runGuard(ctx, stop, func() bool { return false }, replaced, time.Hour, worker)
		if err != nil {
			t.Fatalf("runGuard = %v, want nil", err)
		}
		if !workerStopped.Load() {
			t.Error("worker did not finish before runGuard returned")
		}
		if got := replacedCalls.Load(); got != 0 {
			t.Errorf("replaced() called %d times, want 0", got)
		}
	})

	t.Run("cancelled context does not re-exec even if replaced", func(t *testing.T) {
		t.Parallel()
		ctx, stop := context.WithCancel(context.Background())
		var replacedCalls atomic.Int32
		replaced := func() bool {
			// False on first tick so loop enters sleepCtx; true thereafter.
			return replacedCalls.Add(1) > 1
		}
		inWorker := make(chan struct{})
		worker := func(ctx context.Context) {
			close(inWorker)
			<-ctx.Done()
		}

		done := make(chan error, 1)
		go func() {
			done <- runGuard(ctx, stop, func() bool { return true }, replaced, time.Hour, worker)
		}()
		<-inWorker
		stop()

		if err := <-done; err != nil {
			t.Fatalf("runGuard = %v, want nil", err)
		}
		if got := replacedCalls.Load(); got > 1 {
			t.Errorf("replaced() called %d times, want at most 1", got)
		}
	})
}

// The lock's loop sleeps its backoff's delay, which is 0 after a lock that
// held: no wait, so no timer, and a context that ended still ends the loop.
//
// Not parallel: AllocsPerRun counts the whole process's allocations.
func TestSleepCtxWithoutDelay(t *testing.T) {
	ctx := context.Background()
	ended, cancel := context.WithCancel(ctx)
	cancel()
	for _, d := range []time.Duration{0, -time.Second} {
		allocs := testing.AllocsPerRun(100, func() {
			if !sleepCtx(ctx, d) {
				t.Fatalf("sleepCtx(%v) = false with a live context", d)
			}
		})
		if allocs != 0 {
			t.Errorf("sleepCtx(%v): %v allocations, want 0", d, allocs)
		}
		if sleepCtx(ended, d) {
			t.Errorf("sleepCtx(%v) = true with an ended context", d)
		}
	}
}
