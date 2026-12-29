package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/scan/scantest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

const sessionA = scantest.SessionA

type subAgent = scantest.SubAgent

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
	a := &subAgent{}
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
