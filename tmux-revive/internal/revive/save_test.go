package revive

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSaveThatFailsNamesNoResult(t *testing.T) {
	t.Parallel()

	r := &Reviver{LockDir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := r.Save(ctx, time.Hour)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Save on a canceled ctx: err = %v, want context.Canceled", err)
	}
	for _, named := range []SaveResult{Coalesced, NoServer, NotReady, Unchanged, Stopping, Written, Replaced} {
		if res == named {
			t.Errorf("a save that failed returned %q, a real result", named)
		}
	}
	if got := res.String(); got != "unknown" {
		t.Errorf("result of a save that failed prints %q, want %q", got, "unknown")
	}
}
