package agent

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

const sessionA = "11111111-2222-4333-8444-555555555555"

// subAgent stands in for an adapter that reads its subagents' files.
type subAgent struct {
	mu    sync.Mutex
	files map[string]spec.Subagent // by id
	reads []string
}

func (*subAgent) Name() string    { return "fakeagent" }
func (*subAgent) Command() string { return "fakeagent" }

func (f *subAgent) SubagentIDs(string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for id := range f.files {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func (f *subAgent) ReadSubagent(_, id string) (spec.Subagent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, id)
	return f.files[id], nil
}

func (f *subAgent) SubagentSessions(func(string) string) ([]SessionFiles, error) {
	return []SessionFiles{{Session: sessionA, Transcript: "/proj-a/" + sessionA + ".jsonl"}}, nil
}

func (f *subAgent) SubagentEnded(_, id string) spec.Outcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[id].Outcome
}

func (f *subAgent) SubagentSize(_, id string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[id].Size, nil
}

func (f *subAgent) set(id string, s spec.Subagent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[id] = s
}

type fillCall struct {
	session string
	ids     []string
}

// subEnv is an Env on a pane that runs fakeagent in session sessionA, with
// a store in a temp folder; fills are recorded, not run.
func subEnv(t *testing.T) (*Env, *subAgent, *[]fillCall, *tmuxtest.Server) {
	t.Helper()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := agentWindow(t, s)
	a := &subAgent{files: map[string]spec.Subagent{}}
	var fills []fillCall
	e := &Env{
		Tmux: s.Client, Core: &attention.Core{Tmux: s.Client}, Registry: NewRegistry(a), Pane: pane,
		Store:  &store.Store{Dir: t.TempDir()},
		Nested: func([]string, int) bool { return false },
		Fill:   func(_ Agent, sf SessionFiles, ids []string) { fills = append(fills, fillCall{sf.Session, ids}) },
	}
	if err := e.Apply(context.Background(), a, spec.Event{Kind: spec.SessionStart, SessionID: sessionA, Transcript: "/proj-a/" + sessionA + ".jsonl"}); err != nil {
		t.Fatal(err)
	}
	return e, a, &fills, s
}

func running(t *testing.T, s *tmuxtest.Server, pane string) string {
	t.Helper()
	return s.Display(t, pane, "#{"+attention.OptSubagents+"}")
}

// The pane lists the subagents that run: a start adds one, an end takes
// it out, a turn end sets the list. One gone from a turn end's list
// without an end of its own (the user stopped it) ends there.
func TestSubagentsRunning(t *testing.T) {
	e, a, fills, s := subEnv(t)
	ctx := context.Background()
	apply := func(ev spec.Event) {
		t.Helper()
		ev.SessionID = sessionA
		if err := e.Apply(ctx, a, ev); err != nil {
			t.Fatal(err)
		}
	}
	apply(spec.Event{Kind: spec.Working})
	apply(spec.Event{Kind: spec.SubagentStart, By: "a1", Subagent: &spec.Subagent{ID: "a1", Type: "Explore"}})
	apply(spec.Event{Kind: spec.Working, ToolEnd: true, Subagent: &spec.Subagent{ID: "a1", Type: "Explore", Description: "probe", Prompt: "look\nhere", Model: "model-a"}})
	apply(spec.Event{Kind: spec.SubagentStart, By: "a2", Subagent: &spec.Subagent{ID: "a2", Type: "general-purpose"}})
	if got := running(t, s, e.Pane); got != "a1 a2" {
		t.Errorf("running = %q, want a1 a2", got)
	}
	apply(spec.Event{Kind: spec.TurnEnd, Subagents: []string{"a1", "a2"}})
	apply(spec.Event{Kind: spec.SubagentEnd, By: "a1", Subagent: &spec.Subagent{ID: "a1", Type: "Explore", Transcript: "/proj-a/a1.jsonl"}})
	if got := running(t, s, e.Pane); got != "a2" {
		t.Errorf("running after a1's end = %q, want a2", got)
	}
	apply(spec.Event{Kind: spec.TurnEnd}) // a2 no longer runs, with no end of its own
	if got := running(t, s, e.Pane); got != "" {
		t.Errorf("running after the last turn end = %q, want none", got)
	}
	if st, _, _ := e.Core.FlagOf(ctx, e.Pane); st != attention.Done {
		t.Errorf("flag = %s, want done", st)
	}
	want := []fillCall{{sessionA, []string{"a1"}}, {sessionA, []string{"a2"}}}
	if len(*fills) != 2 || !slices.Equal((*fills)[0].ids, want[0].ids) || !slices.Equal((*fills)[1].ids, want[1].ids) {
		t.Errorf("fills = %+v, want %+v", *fills, want)
	}
	r1, ok, err := e.Store.LoadSubagent("fakeagent", sessionA, "a1")
	if err != nil || !ok {
		t.Fatalf("a1's record: %v %v", ok, err)
	}
	if r1.Type != "Explore" || r1.Description != "probe" || r1.Prompt != "look\nhere" || r1.Model != "model-a" ||
		r1.Transcript != "/proj-a/a1.jsonl" || r1.Started == 0 || r1.Ended == 0 || r1.Complete {
		t.Errorf("a1's record = %+v", r1)
	}
	if r2, _, _ := e.Store.LoadSubagent("fakeagent", sessionA, "a2"); r2.Ended == 0 || r2.Type != "general-purpose" {
		t.Errorf("a2's record = %+v, want it ended", r2)
	}
}

// A session that starts again, or ends, leaves no subagent listed.
func TestSubagentsGoWithTheSession(t *testing.T) {
	for _, c := range []struct {
		name string
		ev   spec.Event
	}{
		{"new session", spec.Event{Kind: spec.SessionStart, SessionID: sessionA}},
		{"killed", spec.Event{Kind: spec.SessionEnd, SessionID: sessionA, End: spec.EndKilled}},
		{"exited", spec.Event{Kind: spec.SessionEnd, SessionID: sessionA, End: spec.EndExited}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, a, _, s := subEnv(t)
			ctx := context.Background()
			if err := e.Apply(ctx, a, spec.Event{Kind: spec.SubagentStart, SessionID: sessionA, By: "a1", Subagent: &spec.Subagent{ID: "a1", Type: "Explore"}}); err != nil {
				t.Fatal(err)
			}
			if err := e.Apply(ctx, a, c.ev); err != nil {
				t.Fatal(err)
			}
			if got := running(t, s, e.Pane); got != "" {
				t.Errorf("running = %q, want none", got)
			}
		})
	}
}

// A subagent runs on across a /clear, and its later hooks name the new
// session: the pane still lists it, and its record stays in the session
// that started it, whose files the fill reads.
func TestSubagentsAcrossClear(t *testing.T) {
	e, a, fills, s := subEnv(t)
	ctx := context.Background()
	const sessionB = "22222222-2222-4333-8444-555555555555"
	for _, ev := range []spec.Event{
		{Kind: spec.SubagentStart, SessionID: sessionA, By: "a1", Subagent: &spec.Subagent{ID: "a1", Type: "Explore"}},
		{Kind: spec.SessionEnd, SessionID: sessionA, End: spec.EndExited, Clear: true},
		{Kind: spec.SessionStart, SessionID: sessionB, Transcript: "/proj-a/" + sessionB + ".jsonl", Clear: true},
	} {
		if err := e.Apply(ctx, a, ev); err != nil {
			t.Fatal(err)
		}
	}
	if got := running(t, s, e.Pane); got != "a1" {
		t.Errorf("running after the /clear = %q, want a1", got)
	}
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.SubagentEnd, SessionID: sessionB, By: "a1", Subagent: &spec.Subagent{ID: "a1", Type: "Explore"}}); err != nil {
		t.Fatal(err)
	}
	if got := running(t, s, e.Pane); got != "" {
		t.Errorf("running after its end = %q, want none", got)
	}
	if r, ok, err := e.Store.LoadSubagent("fakeagent", sessionA, "a1"); err != nil || !ok || r.Started == 0 || r.Ended == 0 {
		t.Errorf("record in the session that started it = %+v (%v %v), want started and ended", r, ok, err)
	}
	if _, ok, err := e.Store.LoadSubagent("fakeagent", sessionB, "a1"); ok || err != nil {
		t.Errorf("record in the new session: %v %v, want none", ok, err)
	}
	if len(*fills) != 1 || (*fills)[0].session != sessionA {
		t.Errorf("fills = %+v, want one of %s", *fills, sessionA)
	}
}

// A scan fills a record from the files once they say how the subagent
// ended; the files' values win over the hooks', and a complete record is
// not read again.
func TestScanSubagents(t *testing.T) {
	e, a, _, _ := subEnv(t)
	ctx := context.Background()
	if err := e.Apply(ctx, a, spec.Event{
		Kind: spec.Working, SessionID: sessionA, ToolEnd: true,
		Subagent: &spec.Subagent{ID: "a1", Prompt: "from the hook", Model: "model-hook"},
	}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 12, 3, 15, 37, 0, time.UTC)
	a.set("a1", spec.Subagent{ID: "a1", Type: "Explore"}) // still runs
	a.set("a2", spec.Subagent{ID: "a2", Type: "Explore", Outcome: spec.OutcomeStopped, Started: t0, Ended: t0.Add(9 * time.Second)})
	sf := SessionFiles{Session: sessionA, Transcript: "/proj-a/" + sessionA + ".jsonl"}

	n, err := e.ScanSubagents(ctx, a, sf, nil, 0)
	if err != nil || n != 1 {
		t.Fatalf("first scan filled %d (%v), want 1", n, err)
	}
	if r, _, _ := e.Store.LoadSubagent("fakeagent", sessionA, "a1"); r.Complete || r.Prompt != "from the hook" {
		t.Errorf("a1 while it runs = %+v", r)
	}

	// a1 ends while a fill waits for its files.
	go func() {
		time.Sleep(300 * time.Millisecond)
		a.set("a1", spec.Subagent{
			ID: "a1", Type: "Explore", Model: "model-a", Result: "Found it.", Outcome: spec.OutcomeDone,
			Started: t0, Ended: t0.Add(52 * time.Second), Tokens: &spec.Tokens{Input: 3, Output: 30},
		})
	}()
	if n, err := e.ScanSubagents(ctx, a, sf, []string{"a1"}, 5*time.Second); err != nil || n != 1 {
		t.Fatalf("fill filled %d (%v), want 1", n, err)
	}
	r, _, _ := e.Store.LoadSubagent("fakeagent", sessionA, "a1")
	if !r.Complete || r.Outcome != "done" || r.Result != "Found it." || r.Prompt != "from the hook" || r.Model != "model-a" ||
		r.Ended-r.Started != 52 || r.Tokens == nil || r.Tokens.Total() != 33 {
		t.Errorf("a1 filled = %+v", r)
	}

	a.mu.Lock()
	a.reads = nil
	a.mu.Unlock()
	if n, err := e.ScanAllSubagents(ctx, a, func(string) string { return "" }); err != nil || n != 0 {
		t.Errorf("scan of complete records filled %d (%v), want 0", n, err)
	}
	if len(a.reads) != 0 {
		t.Errorf("complete records were read again: %v", a.reads)
	}
}

// A complete record an older version filled is filled again once, for
// what that version did not keep (the effort).
func TestScanSubagentsOlderVersion(t *testing.T) {
	e, a, _, _ := subEnv(t)
	ctx := context.Background()
	if err := e.Store.UpdateSubagent("fakeagent", sessionA, "a1", func(r *store.Subagent) {
		r.Type, r.Model, r.Outcome, r.Complete = "Explore", "model-a", "done", true
		r.Tokens = &store.Tokens{Output: 30}
	}); err != nil {
		t.Fatal(err)
	}
	a.set("a1", spec.Subagent{ID: "a1", Type: "Explore", Model: "model-a", Effort: "high", Outcome: spec.OutcomeDone, Tokens: &spec.Tokens{Output: 30}})
	getenv := func(string) string { return "" }
	if n, err := e.ScanAllSubagents(ctx, a, getenv); err != nil || n != 1 {
		t.Fatalf("scan filled %d (%v), want 1", n, err)
	}
	r, _, _ := e.Store.LoadSubagent("fakeagent", sessionA, "a1")
	if r.Effort != "high" || r.Version != SubagentVersion || !r.Complete || r.Tokens.Output != 30 {
		t.Errorf("a1 filled again = %+v", r)
	}
	if n, err := e.ScanAllSubagents(ctx, a, getenv); err != nil || n != 0 {
		t.Errorf("second scan filled %d (%v), want 0", n, err)
	}
}

// An older version's complete record that its files cannot fill again
// stays as it was, and is tried once, not on each pass.
func TestScanSubagentsOlderVersionOnce(t *testing.T) {
	e, a, _, _ := subEnv(t)
	ctx := context.Background()
	if err := e.Store.UpdateSubagent("fakeagent", sessionA, "a1", func(r *store.Subagent) {
		r.Type, r.Outcome, r.Complete, r.Result = "Explore", "done", true, "Found it."
	}); err != nil {
		t.Fatal(err)
	}
	a.set("a1", spec.Subagent{ID: "a1", Type: "Explore"}) // its files no longer say how it ended
	getenv := func(string) string { return "" }
	if n, _ := e.ScanAllSubagents(ctx, a, getenv); n != 0 {
		t.Errorf("first scan filled %d, want 0", n)
	}
	r, _, _ := e.Store.LoadSubagent("fakeagent", sessionA, "a1")
	if !r.Complete || r.Result != "Found it." || r.Version != SubagentVersion {
		t.Errorf("a1 = %+v", r)
	}
	a.mu.Lock()
	a.reads = nil
	a.mu.Unlock()
	if _, err := e.ScanAllSubagents(ctx, a, getenv); err != nil || len(a.reads) != 0 {
		t.Errorf("second scan read %v (%v), want nothing", a.reads, err)
	}
}

// A complete record whose history grows (SubagentSize increases) is read again.
func TestScanSubagentsGrew(t *testing.T) {
	e, a, _, _ := subEnv(t)
	ctx := context.Background()
	sf := SessionFiles{Session: sessionA, Transcript: "/proj-a/" + sessionA + ".jsonl"}
	a.set("a1", spec.Subagent{ID: "a1", Type: "Explore", Result: "first", Outcome: spec.OutcomeDone, Size: 100})
	if n, err := e.ScanSubagents(ctx, a, sf, nil, 0); err != nil || n != 1 {
		t.Fatalf("first scan = %d (%v), want 1", n, err)
	}
	a.set("a1", spec.Subagent{ID: "a1", Type: "Explore", Result: "second", Outcome: spec.OutcomeDone, Size: 250})
	if n, err := e.ScanSubagents(ctx, a, sf, nil, 0); err != nil || n != 1 {
		t.Fatalf("rescan after growth = %d (%v), want 1", n, err)
	}
	r, _, _ := e.Store.LoadSubagent("fakeagent", sessionA, "a1")
	if r.Result != "second" || r.Size != 250 {
		t.Errorf("a1 after growth = %+v, want result=second size=250", r)
	}
}
