package agent

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
)

// gaugeAgent reports what its fields hold, and counts the reads.
type gaugeAgent struct {
	Generic
	used, limit *int64
	reads       *int
	env         *string
	window      *int64 // the window the last read was given
}

func (g gaugeAgent) ContextUsed(string) (int64, string, bool) {
	*g.reads++
	return *g.used, "", *g.used > 0
}

func (g gaugeAgent) ContextLimit(_, _, _ string, window int64, getenv func(string) string) int64 {
	*g.env = getenv("TEST_GAUGE")
	if g.window != nil {
		*g.window = window
	}
	return *g.limit
}

// ReadStatus reads a status line input of the form "SESSION WINDOW".
func (gaugeAgent) ReadStatus(input []byte) (spec.Status, bool) {
	session, window, ok := strings.Cut(string(input), " ")
	n, err := strconv.ParseInt(window, 10, 64)
	return spec.Status{Session: session, Window: n}, ok && err == nil
}

// The context share is read at a session start, a compaction and the main
// agent's turn end, not on a tool call or a subagent's events. It is the
// share of the limit read each time, writes and reloads the panels only
// when it changes, and goes with the session.
func TestContextShare(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: "exec bash -c 'exec -a fakeagent sleep 600'"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	var used, limit int64
	reads, env, reloads := 0, "", 0
	a := gaugeAgent{Generic: "fakeagent", used: &used, limit: &limit, reads: &reads, env: &env}
	e := &Env{
		Tmux: s.Client, Registry: NewRegistry(), Pane: pane,
		Core:   &attention.Core{Tmux: s.Client, Changed: func(context.Context) { reloads++ }},
		Nested: func([]string, int) bool { return false },
		Git:    func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
		Getenv: func(k string) string { return map[string]string{"TEST_GAUGE": "seen"}[k] },
	}
	ctx := context.Background()
	for _, step := range []struct {
		name        string
		ev          spec.Event
		used, limit int64
		want        string
		reads       int
		reload      bool
	}{
		{"start", spec.Event{Kind: spec.SessionStart, SessionID: "s-1"}, 40_000, 400_000, "10", 1, true},
		{"a tool", spec.Event{Kind: spec.Working, SessionID: "s-1"}, 90_000, 400_000, "10", 1, false},
		{"turn end", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 92_000, 400_000, "23", 2, true},
		{"same reading", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 92_000, 400_000, "23", 3, false},
		{"a subagent's turn end", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1", By: "sub-a"}, 300_000, 400_000, "23", 3, false},
		{"resumed, same reading", spec.Event{Kind: spec.SessionStart, SessionID: "s-1", Resume: true}, 92_000, 400_000, "23", 4, false},
		{"compaction", spec.Event{Kind: spec.Compacted, SessionID: "s-1"}, 30_000, 400_000, "8", 5, true},
		{"the limit changed", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 30_000, 200_000, "15", 6, true},
		{"under half a percent", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 100, 200_000, "1", 7, true},
		{"no call yet", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 0, 200_000, "", 8, true},
		{"again", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 190_000, 200_000, "95", 9, true},
		{"end", spec.Event{Kind: spec.SessionEnd, SessionID: "s-1", End: spec.EndExited}, 190_000, 200_000, "", 9, true},
	} {
		used, limit, reloads = step.used, step.limit, 0
		if err := e.Apply(ctx, a, step.ev); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got := s.Display(t, pane, "#{"+attention.OptContext+"}")
		if got != step.want || reads != step.reads {
			t.Errorf("%s: share %q after %d reads, want %q after %d", step.name, got, reads, step.want, step.reads)
		}
		if step.reload && reloads == 0 || !step.reload && step.ev.Kind != spec.SessionStart && step.ev.Kind != spec.Working && reloads != 0 {
			t.Errorf("%s: %d panel reloads, want reload %v", step.name, reloads, step.reload)
		}
	}
	if env != "seen" {
		t.Errorf("the gauge read %q from the environment, want the Env's", env)
	}
}

// The tokens in context, the share's numerator, are kept beside the share:
// written when they change, also within one share, and cleared with it.
func TestShareTokens(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: "exec bash -c 'exec -a fakeagent sleep 600'"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	var used, limit int64
	reads, env, reloads := 0, "", 0
	a := gaugeAgent{Generic: "fakeagent", used: &used, limit: &limit, reads: &reads, env: &env}
	e := &Env{
		Tmux: s.Client, Registry: NewRegistry(), Pane: pane,
		Core:   &attention.Core{Tmux: s.Client, Changed: func(context.Context) { reloads++ }},
		Nested: func([]string, int) bool { return false },
		Git:    func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
		Getenv: func(string) string { return "" },
	}
	ctx := context.Background()
	for _, step := range []struct {
		name               string
		ev                 spec.Event
		used               int64
		wantShare, wantTok string
		reload             bool
	}{
		{"start", spec.Event{Kind: spec.SessionStart, SessionID: "s-1"}, 142_000, "36", "142000", true},
		{"same share, more tokens", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 143_000, "36", "143000", true},
		{"same tokens", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 143_000, "36", "143000", false},
		{"no model call", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 0, "", "", true},
		{"again", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, 142_000, "36", "142000", true},
		{"end", spec.Event{Kind: spec.SessionEnd, SessionID: "s-1", End: spec.EndExited}, 142_000, "", "", true},
	} {
		used, limit, reloads = step.used, 400_000, 0
		if err := e.Apply(ctx, a, step.ev); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		share := s.Display(t, pane, "#{"+attention.OptContext+"}")
		tokens := s.Display(t, pane, "#{"+attention.OptContextTokens+"}")
		if share != step.wantShare || tokens != step.wantTok {
			t.Errorf("%s: share %q, tokens %q; want %q, %q", step.name, share, tokens, step.wantShare, step.wantTok)
		}
		if step.ev.Kind == spec.TurnEnd && (reloads > 0) != step.reload {
			t.Errorf("%s: %d panel reloads, want reload %v", step.name, reloads, step.reload)
		}
	}
}

// The window an agent's status line tells counts for the session it names:
// told before that session's start it waits for it, a session that starts
// without one reads with none, and it goes when the session ends for good,
// not at an end the agent cannot explain. A pane that runs another agent,
// or is gone, takes none.
func TestStatusWindow(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: "exec bash -c 'exec -a fakeagent sleep 600'"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	used, limit, window := int64(40_000), int64(400_000), int64(-1)
	reads, env := 0, ""
	a := gaugeAgent{Generic: "fakeagent", used: &used, limit: &limit, reads: &reads, env: &env, window: &window}
	e := &Env{
		Tmux: s.Client, Registry: NewRegistry(), Pane: pane,
		Core:   &attention.Core{Tmux: s.Client, Changed: func(context.Context) {}},
		Nested: func([]string, int) bool { return false },
		Git:    func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
		Getenv: func(string) string { return "" },
	}
	ctx := context.Background()
	for _, step := range []struct {
		name   string
		status string     // a status line input, or
		ev     spec.Event // an event
		want   int64      // the window the share's read is given; -1 for no read
		held   bool       // the pane holds a window after it
	}{
		{"told before the session's start", "s-1 200000", spec.Event{}, -1, true},
		{"the session's start", "", spec.Event{Kind: spec.SessionStart, SessionID: "s-1"}, 200_000, true},
		{"told again, the same", "s-1 200000", spec.Event{}, -1, true},
		{"another window", "s-1 300000", spec.Event{}, 300_000, true},
		{"another session starts with none told", "", spec.Event{Kind: spec.SessionStart, SessionID: "s-2"}, 0, true},
		{"its window", "s-2 500000", spec.Event{}, 500_000, true},
		{"an end the agent cannot explain", "", spec.Event{Kind: spec.SessionEnd, SessionID: "s-2", End: spec.EndUnknown}, -1, true},
		{"the session ends", "", spec.Event{Kind: spec.SessionEnd, SessionID: "s-2", End: spec.EndExited}, -1, false},
	} {
		window = -1
		var err error
		if step.status != "" {
			err = e.Status(ctx, a, []byte(step.status))
		} else {
			err = e.Apply(ctx, a, step.ev)
		}
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if window != step.want {
			t.Errorf("%s: the share was read with window %d, want %d", step.name, window, step.want)
		}
		if held := s.Display(t, pane, "#{"+optWindow+"}") != ""; held != step.held {
			t.Errorf("%s: the pane holds a window: %v, want %v", step.name, held, step.held)
		}
	}
	s.MustTmux(t, "set-option", "-p", "-t", pane, optAgent, "otheragent")
	if err := e.Status(ctx, a, []byte("s-3 100000")); err != nil {
		t.Fatal(err)
	}
	if got := s.Display(t, pane, "#{"+optWindow+"}"); got != "" {
		t.Errorf("a pane that runs another agent holds the window %q", got)
	}
	s.MustTmux(t, "new-window", "-d", "-t", "proj-a")
	s.MustTmux(t, "kill-pane", "-t", pane)
	if err := e.Status(ctx, a, []byte("s-3 100000")); err != nil {
		t.Errorf("a status for a pane that is gone: %v", err)
	}
}

// modelAgent tells the model its field holds.
type modelAgent struct {
	Generic
	model *string
}

func (m modelAgent) Model(string) string { return *m.model }

func (modelAgent) ProcessNames() []string { return []string{"fakeagent"} }

// The model is read where the share is: it follows the main agent's turn
// ends, writes and reloads the panels only when it changes, and goes with
// the session.
func TestModelFollowsTurns(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: "exec bash -c 'exec -a fakeagent sleep 600'"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	model, reloads := "", 0
	a := modelAgent{Generic: "fakeagent", model: &model}
	e := &Env{
		Tmux: s.Client, Registry: NewRegistry(), Pane: pane,
		Core:   &attention.Core{Tmux: s.Client, Changed: func(context.Context) { reloads++ }},
		Nested: func([]string, int) bool { return false },
		Git:    func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
	}
	ctx := context.Background()
	for _, step := range []struct {
		name, model string
		ev          spec.Event
		want        string
		reload      bool
	}{
		{"start", "opus 5.5 high", spec.Event{Kind: spec.SessionStart, SessionID: "s-1"}, "opus 5.5 high", true},
		{"a tool", "opus 5.5 low", spec.Event{Kind: spec.Working, SessionID: "s-1"}, "opus 5.5 high", false},
		{"turn end", "opus 5.5 low", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, "opus 5.5 low", true},
		{"same model", "opus 5.5 low", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1"}, "opus 5.5 low", false},
		{"a subagent's turn end", "haiku 5.5", spec.Event{Kind: spec.TurnEnd, SessionID: "s-1", By: "sub-a"}, "opus 5.5 low", false},
		{"end", "opus 5.5 low", spec.Event{Kind: spec.SessionEnd, SessionID: "s-1", End: spec.EndExited}, "", true},
	} {
		model, reloads = step.model, 0
		if err := e.Apply(ctx, a, step.ev); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := s.Display(t, pane, "#{"+attention.OptModel+"}"); got != step.want {
			t.Errorf("%s: model %q, want %q", step.name, got, step.want)
		}
		if step.ev.Kind != spec.SessionStart && step.ev.Kind != spec.Working && (reloads > 0) != step.reload {
			t.Errorf("%s: %d panel reloads, want reload %v", step.name, reloads, step.reload)
		}
	}
}

// tmux-init fills the model of an agent pane that has none from its
// transcript; a pane with a model keeps it, and a one-shot run, a pane with
// no agent and a killed run kept for a resume (no agent process) get none.
func TestFillModels(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	script := filepath.Join(s.Dir, "fakeagent")
	write(t, script, "#!/bin/sh\nsleep 600\n")
	idle := s.Display(t, "proj-a:0.0", "#{pane_id}")
	s.MustTmux(t, "respawn-pane", "-k", "-t", idle, "exec bash -c 'exec -a fakeagent sh "+script+"'")
	pid, err := strconv.Atoi(s.Display(t, idle, "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the agent", func() bool {
		return proc.FirstAgentBelow(pid, []string{"fakeagent"}, proc.ProcessTree()) == pid
	})
	for range 4 {
		s.MustTmux(t, "split-window", "-d", "-t", idle)
	}
	panes := strings.Fields(s.MustTmux(t, "list-panes", "-t", "proj-a:0", "-F", "#{pane_id}"))
	others := slices.DeleteFunc(panes, func(p string) bool { return p == idle })
	kept, shot, plain, killed := others[0], others[1], others[2], others[3]
	for _, o := range [][]string{
		{idle, "@agent", "fakeagent"},
		{idle, "@agent_transcript", "/t/idle.jsonl"},
		{kept, "@agent", "fakeagent"},
		{kept, "@agent_transcript", "/t/kept.jsonl"},
		{kept, attention.OptModel, "haiku 5.5 low"},
		{shot, "@agent", "fakeagent"},
		{shot, "@agent_transcript", "/t/shot.jsonl"},
		{shot, "@agent_oneshot", "1"},
		{plain, "@agent_transcript", "/t/plain.jsonl"},
		{killed, "@agent", "fakeagent"},
		{killed, "@agent_transcript", "/t/killed.jsonl"},
	} {
		s.MustTmux(t, "set-option", "-p", "-t", o[0], o[1], o[2])
	}
	model, reloads := "opus 5.5 high", 0
	e := &Env{
		Tmux: s.Client, Registry: NewRegistry(modelAgent{Generic: "fakeagent", model: &model}),
		Core: &attention.Core{Tmux: s.Client, Changed: func(context.Context) { reloads++ }},
	}
	if err := e.FillModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	for pane, want := range map[string]string{idle: "opus 5.5 high", kept: "haiku 5.5 low", shot: "", plain: "", killed: ""} {
		if got := s.Display(t, pane, "#{"+attention.OptModel+"}"); got != want {
			t.Errorf("pane %s: model %q, want %q", pane, got, want)
		}
	}
	if reloads != 1 {
		t.Errorf("%d panel reloads, want 1", reloads)
	}
}

// A window counts only for the agent process that told it: a /clear whose
// new session tells its window before the old session's end keeps it; a
// run of the launcher starts with none, also one that resumes the session
// a killed run told a window for; an agent started inside the pane's agent
// tells none for the pane.
func TestStatusWindowOrders(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Command: "exec bash -c 'exec -a fakeagent sleep 600'"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	tmuxtest.WaitFor(t, 5*time.Second, "the pane to run fakeagent", func() bool {
		return s.Display(t, pane, "#{pane_current_command}") == "fakeagent"
	})
	used, limit, window := int64(40_000), int64(400_000), int64(-1)
	reads, env := 0, ""
	a := gaugeAgent{Generic: "fakeagent", used: &used, limit: &limit, reads: &reads, env: &env, window: &window}
	nested := false
	e := &Env{
		Tmux: s.Client, Registry: NewRegistry(), Pane: pane,
		Core:   &attention.Core{Tmux: s.Client, Changed: func(context.Context) {}},
		Nested: func([]string, int) bool { return nested },
		Git:    func(context.Context, string) (git.Head, error) { return git.Head{}, git.ErrNotARepo },
		Getenv: func(string) string { return "" },
	}
	ctx := context.Background()
	held := func() string { return s.Display(t, pane, "#{"+optWindow+"}") }
	for _, step := range []func() error{
		func() error { return e.Apply(ctx, a, spec.Event{Kind: spec.SessionStart, SessionID: "s-1"}) },
		func() error { return e.Status(ctx, a, []byte("s-1 200000")) },
		func() error { return e.Status(ctx, a, []byte("s-2 500000")) }, // the /clear's new session
		func() error {
			return e.Apply(ctx, a, spec.Event{Kind: spec.SessionEnd, SessionID: "s-1", End: spec.EndExited, Clear: true})
		},
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if got := held(); got != "s-2 500000" {
		t.Errorf("after a /clear whose new session told first: the pane holds %q, want s-2 500000", got)
	}
	window = -1
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.SessionStart, SessionID: "s-2"}); err != nil {
		t.Fatal(err)
	}
	if window != 500_000 {
		t.Errorf("the new session's share was read with window %d, want 500000", window)
	}

	nested = true
	if err := e.Status(ctx, a, []byte("s-9 100000")); err != nil {
		t.Fatal(err)
	}
	if got := held(); got != "s-2 500000" {
		t.Errorf("after an agent inside the pane's agent told its window: the pane holds %q, want s-2 500000", got)
	}

	e.register(a, nil, false)
	if got := held(); got != "" {
		t.Errorf("a new run of the launcher: the pane holds the window %q of the run before", got)
	}
}

type partsGauge struct {
	used       int64
	model      string
	ok         bool
	limit      int64
	limitCalls int
	seenModel  string
}

func (p *partsGauge) ContextUsed(string) (int64, string, bool) { return p.used, p.model, p.ok }
func (p *partsGauge) ContextLimit(model, _, _ string, _ int64, _ func(string) string) int64 {
	p.limitCalls++
	p.seenModel = model
	return p.limit
}

func TestContextHelper(t *testing.T) {
	t.Parallel()
	g := &partsGauge{limit: 400_000}
	if used, limit, ok := spec.Context(g, "t", "", "", 0, nil); ok || used != 0 || limit != 0 {
		t.Fatalf("before first call: Context = (%d, %d, %v), want (0, 0, false)", used, limit, ok)
	}
	if g.limitCalls != 0 {
		t.Fatalf("ContextLimit called %d times when ContextUsed returned false", g.limitCalls)
	}
	g.used, g.model, g.ok = 50_000, "model-a", true
	used, limit, ok := spec.Context(g, "t", "", "", 0, nil)
	if !ok || used != 50_000 || limit != 400_000 || g.seenModel != "model-a" {
		t.Fatalf("Context = (%d, %d, %v), seenModel=%q; want (50000, 400000, true), model-a", used, limit, ok, g.seenModel)
	}
}
