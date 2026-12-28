package cli

import (
	"context"
	"testing"
	"time"
)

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
