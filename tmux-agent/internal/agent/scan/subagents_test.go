package scan

import (
	"context"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/scan/scantest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// A scan fills a record from the files once they say how the subagent
// ended; the files' values win over the hooks', and a complete record is
// not read again.
func TestScanSubagents(t *testing.T) {
	c, a := testConfig(t), &scantest.SubAgent{}
	ctx := context.Background()
	if err := c.Store.UpdateSubagent("fakeagent", scantest.SessionA, "a1", func(r *store.Subagent) {
		r.Prompt, r.Model = "from the hook", "model-hook"
	}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 12, 3, 15, 37, 0, time.UTC)
	a.Set("a1", spec.Subagent{ID: "a1", Type: "Explore"}) // still runs
	a.Set("a2", spec.Subagent{ID: "a2", Type: "Explore", Outcome: spec.OutcomeStopped, Started: t0, Ended: t0.Add(9 * time.Second)})
	sf := spec.SessionFiles{Session: scantest.SessionA, Transcript: "/proj-a/" + scantest.SessionA + ".jsonl"}

	n, err := c.ScanSubagents(ctx, a, sf, nil, 0)
	if err != nil || n != 1 {
		t.Fatalf("first scan filled %d (%v), want 1", n, err)
	}
	if r, _, _ := c.Store.LoadSubagent("fakeagent", scantest.SessionA, "a1"); r.Complete || r.Prompt != "from the hook" {
		t.Errorf("a1 while it runs = %+v", r)
	}

	// a1 ends while a fill waits for its files.
	go func() {
		time.Sleep(300 * time.Millisecond)
		a.Set("a1", spec.Subagent{
			ID: "a1", Type: "Explore", Model: "model-a", Result: "Found it.", Outcome: spec.OutcomeDone,
			Started: t0, Ended: t0.Add(52 * time.Second), Tokens: &spec.Tokens{Input: 3, Output: 30},
		})
	}()
	if n, err := c.ScanSubagents(ctx, a, sf, []string{"a1"}, 5*time.Second); err != nil || n != 1 {
		t.Fatalf("fill filled %d (%v), want 1", n, err)
	}
	r, _, _ := c.Store.LoadSubagent("fakeagent", scantest.SessionA, "a1")
	if !r.Complete || r.Outcome != "done" || r.Result != "Found it." || r.Prompt != "from the hook" || r.Model != "model-a" ||
		r.Ended-r.Started != 52 || r.Tokens == nil || r.Tokens.Total() != 33 {
		t.Errorf("a1 filled = %+v", r)
	}

	a.TakeReads()
	if n, err := c.ScanAllSubagents(ctx, a); err != nil || n != 0 {
		t.Errorf("scan of complete records filled %d (%v), want 0", n, err)
	}
	if reads := a.TakeReads(); len(reads) != 0 {
		t.Errorf("complete records were read again: %v", reads)
	}
}

// A complete record an older version filled is filled again once, for
// what that version did not keep (the effort).
func TestScanSubagentsOlderVersion(t *testing.T) {
	c, a := testConfig(t), &scantest.SubAgent{}
	ctx := context.Background()
	if err := c.Store.UpdateSubagent("fakeagent", scantest.SessionA, "a1", func(r *store.Subagent) {
		r.Type, r.Model, r.Outcome, r.Complete = "Explore", "model-a", "done", true
		r.Tokens = &store.Tokens{Output: 30}
	}); err != nil {
		t.Fatal(err)
	}
	a.Set("a1", spec.Subagent{ID: "a1", Type: "Explore", Model: "model-a", Effort: "high", Outcome: spec.OutcomeDone, Tokens: &spec.Tokens{Output: 30}})
	if n, err := c.ScanAllSubagents(ctx, a); err != nil || n != 1 {
		t.Fatalf("scan filled %d (%v), want 1", n, err)
	}
	r, _, _ := c.Store.LoadSubagent("fakeagent", scantest.SessionA, "a1")
	if r.Effort != "high" || r.Version != SubagentVersion || !r.Complete || r.Tokens.Output != 30 {
		t.Errorf("a1 filled again = %+v", r)
	}
	if n, err := c.ScanAllSubagents(ctx, a); err != nil || n != 0 {
		t.Errorf("second scan filled %d (%v), want 0", n, err)
	}
}

// An older version's complete record that its files cannot fill again
// stays as it was, and is tried once, not on each pass.
func TestScanSubagentsOlderVersionOnce(t *testing.T) {
	c, a := testConfig(t), &scantest.SubAgent{}
	ctx := context.Background()
	if err := c.Store.UpdateSubagent("fakeagent", scantest.SessionA, "a1", func(r *store.Subagent) {
		r.Type, r.Outcome, r.Complete, r.Result = "Explore", "done", true, "Found it."
	}); err != nil {
		t.Fatal(err)
	}
	a.Set("a1", spec.Subagent{ID: "a1", Type: "Explore"}) // its files no longer say how it ended
	if n, _ := c.ScanAllSubagents(ctx, a); n != 0 {
		t.Errorf("first scan filled %d, want 0", n)
	}
	r, _, _ := c.Store.LoadSubagent("fakeagent", scantest.SessionA, "a1")
	if !r.Complete || r.Result != "Found it." || r.Version != SubagentVersion {
		t.Errorf("a1 = %+v", r)
	}
	a.TakeReads()
	_, err := c.ScanAllSubagents(ctx, a)
	if reads := a.TakeReads(); err != nil || len(reads) != 0 {
		t.Errorf("second scan read %v (%v), want nothing", reads, err)
	}
}

// A complete record whose history grows (SubagentSize increases) is read again.
func TestScanSubagentsGrew(t *testing.T) {
	c, a := testConfig(t), &scantest.SubAgent{}
	ctx := context.Background()
	sf := spec.SessionFiles{Session: scantest.SessionA, Transcript: "/proj-a/" + scantest.SessionA + ".jsonl"}
	a.Set("a1", spec.Subagent{ID: "a1", Type: "Explore", Result: "first", Outcome: spec.OutcomeDone, Size: 100})
	if n, err := c.ScanSubagents(ctx, a, sf, nil, 0); err != nil || n != 1 {
		t.Fatalf("first scan = %d (%v), want 1", n, err)
	}
	a.Set("a1", spec.Subagent{ID: "a1", Type: "Explore", Result: "second", Outcome: spec.OutcomeDone, Size: 250})
	if n, err := c.ScanSubagents(ctx, a, sf, nil, 0); err != nil || n != 1 {
		t.Fatalf("rescan after growth = %d (%v), want 1", n, err)
	}
	r, _, _ := c.Store.LoadSubagent("fakeagent", scantest.SessionA, "a1")
	if r.Result != "second" || r.Size != 250 {
		t.Errorf("a1 after growth = %+v, want result=second size=250", r)
	}
}
