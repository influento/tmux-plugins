package agent

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// fakeAgent stands in for an adapter that reads its transcript.
type fakeAgent struct {
	cut   time.Time // when the user last cut a turn short; zero for never
	title string
	sure  bool
}

func (fakeAgent) Name() string    { return "fakeagent" }
func (fakeAgent) Command() string { return "fakeagent" }

func (f fakeAgent) Interrupted(string) (time.Time, bool) { return f.cut, !f.cut.IsZero() }
func (f fakeAgent) Title(string) (string, bool)          { return f.title, f.sure }

// agentWindow starts a window that runs fakeagent and returns its pane.
func agentWindow(t *testing.T, s *tmuxtest.Server) string {
	t.Helper()
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "exec bash -c 'exec -a fakeagent sleep 600'")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	return pane
}

// A turn the user cut short after its flag was set clears a working or
// needs-you flag; an older interrupt, or a done flag, leaves it.
func TestSweepTurnsClearsCutTurns(t *testing.T) {
	t0 := time.Date(2026, 11, 6, 20, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		flag   attention.State
		cut    time.Time
		want   attention.State
		flagAt time.Duration // after t0
	}{
		{"declined permission", attention.NeedsYou, t0.Add(2 * time.Second), attention.Idle, 0},
		{"esc while working", attention.Working, t0.Add(500 * time.Millisecond), attention.Idle, 0},
		{"interrupt before the flag", attention.NeedsYou, t0.Add(-10 * time.Second), attention.NeedsYou, 0},
		{"done stays", attention.Done, t0.Add(2 * time.Second), attention.Done, 0},
		{"never interrupted", attention.Working, time.Time{}, attention.Working, 0},
		{"interrupt in the flag's second, before it", attention.Working, t0.Add(200 * time.Millisecond), attention.Working, 600 * time.Millisecond},
	}
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pane := agentWindow(t, s)
			core := &attention.Core{Tmux: s.Client, Now: func() time.Time { return t0.Add(c.flagAt) }}
			e := &Env{Tmux: s.Client, Core: core, Registry: NewRegistry(fakeAgent{cut: c.cut}), Pane: pane}
			s.MustTmux(t, "set-option", "-p", "-t", pane, optAgent, "fakeagent", ";",
				"set-option", "-p", "-t", pane, optTranscript, "/proj-a/t.jsonl", ";",
				"set-option", "-p", "-t", pane, optState, string(c.flag))
			if _, _, err := core.Set(ctx, pane, attention.Flag{State: c.flag, Owner: "fakeagent", Quiet: true}); err != nil {
				t.Fatal(err)
			}
			if err := e.SweepTurns(ctx); err != nil {
				t.Fatal(err)
			}
			got, _, err := core.FlagOf(ctx, pane)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("flag = %s, want %s", got, c.want)
			}
			if state := s.Display(t, pane, "#{"+optState+"}"); c.want == attention.Idle && state != "" {
				t.Errorf("%s = %q after the flag went, want unset", optState, state)
			}
		})
	}
}

func TestCanceledTurnEndClearsFlag(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	pane := agentWindow(t, s)
	core := &attention.Core{Tmux: s.Client}
	a := fakeAgent{}
	e := &Env{Tmux: s.Client, Core: core, Registry: NewRegistry(a), Pane: pane}

	if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.TurnEnd, SessionID: "sess-1", Canceled: true}); err != nil {
		t.Fatal(err)
	}
	got, _, err := core.FlagOf(ctx, pane)
	if err != nil {
		t.Fatal(err)
	}
	if got != attention.Idle {
		t.Errorf("flag after canceled TurnEnd = %s, want idle", got)
	}
	if state := s.Display(t, pane, "#{"+optState+"}"); state != "" {
		t.Errorf("%s = %q after canceled TurnEnd, want unset", optState, state)
	}
}

type fakeApprovalAgent struct {
	fakeAgent
	reason  string
	waiting bool
}

func (f *fakeApprovalAgent) ApprovalPrompt(string) (string, bool) {
	return f.reason, f.waiting
}

// With no prompt on the screen, the looks after a tool start come at once,
// 0.5 s later and 1.5 s after that, then stop.
func TestApprovalCheckSchedule(t *testing.T) {
	t.Parallel()
	var got []time.Duration
	for left := approvalChecks - 1; left > 0; left-- {
		got = append(got, approvalDelay(left))
	}
	want := []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}
	if !slices.Equal(got, want) {
		t.Errorf("delays between looks = %v, want %v", got, want)
	}
}

func TestApprovalCheckFlagsAndClears(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	pane := agentWindow(t, s)
	core := &attention.Core{Tmux: s.Client}
	a := &fakeApprovalAgent{reason: "confirm edit", waiting: false}
	e := &Env{Tmux: s.Client, Core: core, Registry: NewRegistry(a), Pane: pane}

	if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	again := time.NewTimer(time.Hour)
	again.Stop()
	defer again.Stop()
	w := &watchState{a: a, again: again, approvalChecks: approvalChecks}

	// While working with no prompt yet, approvalCheck schedules the next delayed check.
	l, err := e.readLive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.approvalCheck(ctx, w, l); err != nil {
		t.Fatal(err)
	}
	if !again.Stop() {
		t.Fatal("expected approvalCheck to schedule retry while waiting for prompt")
	}

	// Once the approval prompt appears, approvalCheck flags needs-you and schedules a recheck.
	a.waiting = true
	l, err = e.readLive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.approvalCheck(ctx, w, l); err != nil {
		t.Fatal(err)
	}
	if !again.Stop() {
		t.Fatal("expected approvalCheck to schedule recheck while prompt is shown")
	}
	flag, reason, err := core.FlagOf(ctx, pane)
	if err != nil {
		t.Fatal(err)
	}
	if flag != attention.NeedsYou || reason != "confirm edit" || !w.approvalWait {
		t.Fatalf("after approval prompt: flag=%s reason=%q approvalWait=%v", flag, reason, w.approvalWait)
	}

	// While the prompt stays on screen, approvalCheck keeps scheduling rechecks.
	l, err = e.readLive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.approvalCheck(ctx, w, l); err != nil {
		t.Fatal(err)
	}
	if !again.Stop() {
		t.Fatal("expected approvalCheck to keep rechecking while prompt remains")
	}

	// Once the approval prompt disappears from the screen, approvalCheck flips back to working.
	a.waiting = false
	l, err = e.readLive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.approvalCheck(ctx, w, l); err != nil {
		t.Fatal(err)
	}
	if again.Stop() {
		t.Fatal("expected no recheck after approval prompt cleared")
	}
	flag, _, err = core.FlagOf(ctx, pane)
	if err != nil {
		t.Fatal(err)
	}
	if flag != attention.Working || w.approvalWait {
		t.Fatalf("after approval cleared: flag=%s approvalWait=%v", flag, w.approvalWait)
	}
}

// A needs-you that replaced the approval prompt's between two looks is not
// the watcher's: it stays when the screen shows no prompt.
func TestApprovalCheckKeepsAnotherNeedsYou(t *testing.T) {
	t.Parallel()
	const approval = "Möchten Sie fortfahren?" // not ASCII: compared as tmux gives it back
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	cases := []struct {
		name     string
		next     spec.Event // none for the zero Event
		want     string
		wantFlag attention.State
	}{
		{"no other flag", spec.Event{}, "", attention.Working},
		{"the turn's asks", spec.Event{Kind: spec.TurnEnd, Answer: "Ready.\n\n## 🔴 Needs you\n\n1. Merge?"}, "1 ask: Merge?", attention.NeedsYou},
		{"asks in the prompt's words", spec.Event{Kind: spec.TurnEnd, Answer: approval}, approval, attention.NeedsYou},
		{"a question of the agent's", spec.Event{Kind: spec.NeedsInput, Reason: "question: Deploy?"}, "question: Deploy?", attention.NeedsYou},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			pane := agentWindow(t, s)
			core := &attention.Core{Tmux: s.Client}
			a := &fakeApprovalAgent{reason: approval, waiting: true}
			e := &Env{Tmux: s.Client, Core: core, Registry: NewRegistry(a), Pane: pane}
			again := time.NewTimer(time.Hour)
			again.Stop()
			defer again.Stop()
			w := &watchState{a: a, again: again, approvalChecks: approvalChecks}
			check := func() {
				t.Helper()
				l, err := e.readLive(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if err := e.approvalCheck(ctx, w, l); err != nil {
					t.Fatal(err)
				}
			}

			if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: "sess-1"}); err != nil {
				t.Fatal(err)
			}
			check()
			if flag, reason, err := core.FlagOf(ctx, pane); err != nil || flag != attention.NeedsYou || reason != approval {
				t.Fatalf("at the approval prompt: flag=%s reason=%q err=%v", flag, reason, err)
			}

			if c.next.Kind != 0 {
				c.next.SessionID = "sess-1"
				if err := e.Apply(ctx, a, c.next); err != nil {
					t.Fatal(err)
				}
			}
			a.waiting = false
			check()
			if flag, reason, err := core.FlagOf(ctx, pane); err != nil || flag != c.wantFlag || reason != c.want {
				t.Errorf("after the recheck: flag=%s reason=%q err=%v, want %s %q", flag, reason, err, c.wantFlag, c.want)
			}
		})
	}
}
