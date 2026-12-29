package scan

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// limitAgent stands in for an adapter that is asked for its limits.
type limitAgent struct {
	spec.Agent
	spec.LimitReader // nil: KeepLimits calls ReadLimits alone
	asks             int
	failed           error
}

func (l *limitAgent) ReadLimits(context.Context) ([]store.Reading, error) {
	l.asks++
	return []store.Reading{{Group: "group-a"}}, l.failed
}

// An agent's limits are asked at most once each limitsEvery, also after an
// ask that failed, and a reading is logged with its time and agent.
func TestKeepLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := &limitAgent{Agent: spec.Generic("fakeagent"), failed: errors.New("no answer")}
	c := testConfig(t)
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }
	if c.AskedLately(a) {
		t.Fatal("asked lately before the first ask")
	}
	if err := c.KeepLimits(ctx, a); !errors.Is(err, a.failed) {
		t.Fatalf("an ask that fails: %v, want %v", err, a.failed)
	}
	a.failed = nil
	now = now.Add(limitsEvery - time.Second)
	if err := c.KeepLimits(ctx, a); err != nil || a.asks != 1 || !c.AskedLately(a) {
		t.Fatalf("%d asks (%v), want none within %s of the first", a.asks, err, limitsEvery)
	}
	now = now.Add(time.Second)
	if err := c.KeepLimits(ctx, a); err != nil || a.asks != 2 {
		t.Fatalf("%d asks (%v), want a second one after %s", a.asks, err, limitsEvery)
	}
	log, err := c.Store.Readings()
	if err != nil || len(log) != 1 || log[0].Agent != "fakeagent" || log[0].Group != "group-a" || !log[0].At.Equal(now) {
		t.Errorf("logged %+v (%v), want the second ask's reading at %s", log, err, now)
	}
}
