package attention

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// An agent's row outside git shows the agent's folder on its second line,
// not the folder its pane's process started in.
func TestPanelAgentFolder(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	cmd := s.Display(t, "proj-a:0", "#{pane_current_command}")
	s.MustTmux(t, "set-option", "-p", "-t", "proj-a:0", "@agent", cmd)
	s.MustTmux(t, "set-option", "-p", "-t", "proj-a:0", "@agent_cwd", "/work-x/proj-cwd")
	c := &Core{Tmux: s.Client}
	rows, _, err := c.PickRowsNext(context.Background(), Panel{View: TreeView, Width: 39})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, l, ok := strings.Cut(r.Display(), "\n"); ok {
			if !strings.Contains(l, "proj-cwd") {
				t.Errorf("second line %q, want the agent's folder proj-cwd", l)
			}
			return
		}
	}
	t.Errorf("no agent row with a second line in %+v", rows)
}

// Each field of a row holds what tmux keeps for it, not a neighbour's.
func TestListFields(t *testing.T) {
	t.Parallel()
	s, p1, p2 := panes(t)
	ctx := context.Background()
	now := time.Unix(1_000_000, 0)
	c := &Core{
		Tmux:       s.Client,
		Now:        func() time.Time { return now },
		MoveStep:   func(v string) string { return "step of " + v },
		ModelParts: func(_, model string) (string, int) { return "short " + model, 3 },
	}
	cmd := s.Display(t, p1, "#{pane_current_command}")
	s.MustTmux(t, "select-pane", "-t", p1, "-T", "title-a")
	for opt, v := range map[string]string{
		"@attention": string(Done), "@attention_reason": "reason-a", "@attention_at": "999940",
		"@attention_gone": "gone-a", "@attention_failed": "1", "@agent": cmd, "@agent_cwd": "/cwd-a",
		OptLabels:    `[{"source":"src-a","text":"label-a"}]`,
		OptSubagents: "s1 s2", OptNested: "n1 n2 n3", OptContext: "41", OptContextTokens: "4242",
		OptRole: "role-a", OptNestedRoles: "run-a@999000", OptTask: "src/task-a", OptTaskTitle: "task title",
		OptModel: "model-a", OptOwner: "%999", OptOwnerName: "owner-a", OptHandoffAt: "1000300",
		OptMove: "move-a", OptWarm: "999000 999500 why-a", OptBox: "box-a",
		OptAgentState: string(NeedsYou), OptAsks: "asks-a",
	} {
		s.MustTmux(t, "set-option", "-p", "-t", p1, opt, v)
	}
	s.MustTmux(t, "set-option", "-p", "-t", p2, "@agent", cmd)
	s.MustTmux(t, "set-option", "-p", "-t", p2, OptIdleAt, "999880")

	rows, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPane := map[string]Row{}
	for _, r := range rows {
		byPane[r.Pane] = r
	}
	want := Row{
		Rank: Done.Rank(), Pane: p1, Glyph: FailedGlyph, Window: "w-a", Target: "proj-a:0.0",
		Detail: "reason-a", Age: "1m", State: string(Done), At: 999940, Command: cmd, Session: "proj-a",
		Agent: cmd, Title: "title-a", Gone: "gone-a", Reason: "reason-a", Failed: true, IsAgent: true,
		Labels:    []Label{{Source: "src-a", Text: "label-a"}},
		Subagents: 2, Nested: []string{"n1", "n2", "n3"}, Context: 41, ContextTokens: 4242,
		Role: "role-a", Box: "box-a", Cwd: "/cwd-a", Model: "model-a", ModelName: "short model-a", Effort: 3,
		HandoffAt: 1000300, HandoffIn: "5m",
		WarmSince: 999000, WarmUntil: 999500, Cold: true, ColdWhy: "why-a", WarmAge: 1000,
		AgentState: string(NeedsYou), Asks: "asks-a", Move: "step of move-a",
		Runs: []RoleRun{{Role: "run-a", Start: 999000, Age: "16m"}},
		Task: "src/task-a", TaskTitle: "task title", Owner: "owner-a", OwnerPane: "%999",
		WindowID: s.Display(t, p1, "#{window_id}"), SessionID: s.Display(t, p1, "#{session_id}"),
	}
	if got := byPane[p1]; !reflect.DeepEqual(got, want) {
		t.Errorf("row =\n  %+v\nwant\n  %+v", got, want)
	}
	if got := byPane[p2]; got.IdleAt != 999880 || got.IdleAge != "2m" || got.Target != "proj-a:0.1" ||
		got.Cwd != s.Display(t, p2, "#{pane_current_path}") {
		t.Errorf("idle row = %+v, want idle at 999880 for 2m in its pane's folder", got)
	}
}

func TestSkipper(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	c := &Core{Tmux: s.Client}

	skip, err := c.Skipper(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !skip("ov-1") || skip("proj-a") {
		t.Errorf("default skipper: ov-1=%v proj-a=%v, want true false", skip("ov-1"), skip("proj-a"))
	}

	s.MustTmux(t, "set-option", "-g", "@skip_sessions", "tmp-* scratch")
	skip, err = c.Skipper(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !skip("tmp-1") || !skip("scratch") || skip("ov-1") || skip("proj-a") {
		t.Errorf("custom skipper: tmp-1=%v scratch=%v ov-1=%v proj-a=%v, want true true false false",
			skip("tmp-1"), skip("scratch"), skip("ov-1"), skip("proj-a"))
	}

	s.MustTmux(t, "set-option", "-g", "@skip_sessions", "")
	skip, err = c.Skipper(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if skip("ov-1") || skip("proj-a") {
		t.Errorf("empty skipper: ov-1=%v proj-a=%v, want false false", skip("ov-1"), skip("proj-a"))
	}
}

func TestJumpSkipsBoxesAndJobs(t *testing.T) {
	t.Parallel()
	s, p1, p2 := panes(t)
	ctx := context.Background()
	s.MustTmux(t, "select-pane", "-t", p1)
	s.MustTmux(t, "set-option", "-p", "-t", p2, OptBox, "box-a")

	var boxesCalls, jobsCalls int
	c := &Core{
		Tmux: s.Client,
		Boxes: func(context.Context, int64) (map[string][]BoxProc, []DetachedBox) {
			boxesCalls++
			return map[string][]BoxProc{"box-a": {{PID: 42, Command: "sleep 1"}}}, nil
		},
		Jobs: func(context.Context, int64) map[string][]PaneJob {
			jobsCalls++
			return map[string][]PaneJob{p2: {{Summary: "job-a"}}}
		},
	}
	if _, _, err := c.Set(ctx, p2, Flag{State: NeedsYou, Reason: "ask", Quiet: true}); err != nil {
		t.Fatal(err)
	}

	if err := c.Jump(ctx); err != nil {
		t.Fatal(err)
	}
	if boxesCalls != 0 || jobsCalls != 0 {
		t.Errorf("Jump called Boxes %d times, Jobs %d times; want 0, 0", boxesCalls, jobsCalls)
	}
	if got := s.Display(t, "proj-a:0", "#{pane_id}"); got != p2 {
		t.Errorf("active pane after Jump = %q, want %q", got, p2)
	}

	rows, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if boxesCalls != 1 || jobsCalls != 1 {
		t.Errorf("List called Boxes %d times, Jobs %d times; want 1, 1", boxesCalls, jobsCalls)
	}
	for _, r := range rows {
		if r.Pane == p2 {
			if len(r.Procs) != 1 || r.Procs[0].PID != 42 {
				t.Errorf("List row Procs = %+v, want PID 42", r.Procs)
			}
			if len(r.Jobs) != 1 || r.Jobs[0].Summary != "job-a" {
				t.Errorf("List row Jobs = %+v, want job-a", r.Jobs)
			}
			return
		}
	}
	t.Fatalf("pane %s not found in List rows", p2)
}

func TestPickRowsNextBoxes(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	ctx := context.Background()
	pane := s.Display(t, "proj-a:0", "#{pane_id}")
	s.MustTmux(t, "set-option", "-p", "-t", pane, OptBox, "box-live")
	const now = 10_000

	for _, tc := range []struct {
		name     string
		live     map[string][]BoxProc
		detached []DetachedBox
		want     int64
	}{
		{
			name: "detached box age",
			detached: []DetachedBox{{
				Box: "box-det", Commands: []string{"node"}, Age: "2m", Started: now - 130,
			}},
			want: now + 50,
		},
		{
			name: "detached box proc age earlier than box",
			detached: []DetachedBox{{
				Box: "box-det", Commands: []string{"node"}, Age: "1h", Started: now - 4000,
				Procs: []BoxProc{{PID: 10, Command: "node", Age: "5s", Started: now - 5}},
			}},
			want: now + 1,
		},
		{
			name: "detached box without start times",
			detached: []DetachedBox{{
				Box: "box-det", Commands: []string{"node"},
				Procs: []BoxProc{{PID: 10, Command: "node"}},
			}},
			want: 0,
		},
		{
			name: "live box proc age",
			live: map[string][]BoxProc{
				"box-live": {{PID: 20, Command: "esbuild", Age: "2m", Started: now - 130}},
			},
			want: now + 50,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Core{
				Tmux: s.Client,
				Now:  func() time.Time { return time.Unix(now, 0) },
				Boxes: func(context.Context, int64) (map[string][]BoxProc, []DetachedBox) {
					return tc.live, tc.detached
				},
			}
			_, got, err := c.PickRowsNext(ctx, Panel{View: TreeView, Width: 39})
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("PickRowsNext next = %d, want %d", got, tc.want)
			}
		})
	}
}
