package agent

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// A turn held by runs the agent started ends when the runs do; a turn the
// agent takes meanwhile is its own, and the runs' end leaves it working.
func TestHeldTurn(t *testing.T) {
	ctx := context.Background()
	hold := func(t *testing.T, e *Env, a *subAgent) {
		t.Helper()
		if err := e.Apply(ctx, a, Event{Kind: Working, SessionID: sessionA}); err != nil {
			t.Fatal(err)
		}
		// As a turn end with runs below would leave it; the test has no
		// agent process for them to run below.
		if err := e.paneOpts(ctx, map[string]string{optHeld: "1", attention.OptNested: "fakeagent"}); err != nil {
			t.Fatal(err)
		}
	}
	flag := func(t *testing.T, e *Env) (attention.State, string) {
		t.Helper()
		st, reason, err := e.Core.FlagOf(ctx, e.Pane)
		if err != nil {
			t.Fatal(err)
		}
		return st, reason
	}

	t.Run("runs end", func(t *testing.T) {
		e, a, _, s := subEnv(t)
		hold(t, e, a)
		if err := e.SweepNested(ctx); err != nil {
			t.Fatal(err)
		}
		if st, reason := flag(t, e); st != attention.Done || reason != "turn ended" {
			t.Errorf("flag = %s %q, want done, turn ended", st, reason)
		}
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}|#{"+attention.OptNested+"}"); got != "|" {
			t.Errorf("held|nested = %q, want both gone", got)
		}
	})
	t.Run("a new turn", func(t *testing.T) {
		e, a, _, s := subEnv(t)
		hold(t, e, a)
		if err := e.Apply(ctx, a, Event{Kind: Working, SessionID: sessionA}); err != nil {
			t.Fatal(err)
		}
		if err := e.SweepNested(ctx); err != nil {
			t.Fatal(err)
		}
		if st, _ := flag(t, e); st != attention.Working {
			t.Errorf("flag = %s, want working: the agent's own turn goes on", st)
		}
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
			t.Errorf("held = %q, want gone with the new turn", got)
		}
	})
	t.Run("hooks end", func(t *testing.T) {
		e, a, _, s := subEnv(t)
		if err := e.Apply(ctx, a, Event{Kind: Working, SessionID: sessionA}); err != nil {
			t.Fatal(err)
		}
		if err := e.paneOpts(ctx, map[string]string{optHeld: heldHooks}); err != nil {
			t.Fatal(err)
		}
		l, err := e.readLive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		busy := func() (time.Time, bool) { return time.Time{}, false }
		if err := e.endHooksHeld(ctx, e.Pane, a, l, busy); err != nil {
			t.Fatal(err)
		}
		if st, _ := flag(t, e); st != attention.Working {
			t.Errorf("flag = %s while the agent works, want working", st)
		}
		before := func() (time.Time, bool) { return time.Now().Add(-time.Hour), true }
		if err := e.endHooksHeld(ctx, e.Pane, a, l, before); err != nil {
			t.Fatal(err)
		}
		if st, _ := flag(t, e); st != attention.Working {
			t.Errorf("flag = %s for an idle from before the turn, want working", st)
		}
		idle := func() (time.Time, bool) { return time.Now().Add(time.Second), true }
		if err := e.endHooksHeld(ctx, e.Pane, a, l, idle); err != nil {
			t.Fatal(err)
		}
		if st, reason := flag(t, e); st != attention.Done || reason != "turn ended" {
			t.Errorf("flag = %s %q once idle, want done, turn ended", st, reason)
		}
		if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
			t.Errorf("held = %q, want gone", got)
		}
	})
}

func TestSyncNested(t *testing.T) {
	ctx := context.Background()
	e, _, _, s := subEnv(t)
	a := fileAgent{}
	e.Registry = NewRegistry(a)
	if err := e.Apply(ctx, a, Event{Kind: Working, SessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	names := e.Registry.ProcessNames()
	const shellPid, agentPid, nestedPid = 100, 200, 300
	runningTree := map[int][]proc{
		shellPid: {{pid: agentPid, ppid: shellPid, state: 'S', comm: "fakeagent"}},
		agentPid: {{pid: nestedPid, ppid: agentPid, state: 'S', comm: "fakeagent"}},
	}

	pids, changed, ended, err := e.syncNested(ctx, e.Pane, shellPid, nil, "", names, runningTree)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pids, []int{nestedPid}) || !changed || ended {
		t.Fatalf("first sync = (%v, %v, %v), want ([%d], true, false)", pids, changed, ended, nestedPid)
	}
	if got := s.Display(t, e.Pane, "#{"+attention.OptNested+"}"); got != "fakeagent" {
		t.Fatalf("nested = %q, want fakeagent", got)
	}

	pids, changed, ended, err = e.syncNested(ctx, e.Pane, shellPid, []string{"fakeagent"}, "", names, runningTree)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pids, []int{nestedPid}) || changed || ended {
		t.Fatalf("unchanged sync = (%v, %v, %v), want ([%d], false, false)", pids, changed, ended, nestedPid)
	}

	if err := e.paneOpts(ctx, map[string]string{optHeld: heldRuns}); err != nil {
		t.Fatal(err)
	}
	idleTree := map[int][]proc{
		shellPid: {{pid: agentPid, ppid: shellPid, state: 'S', comm: "fakeagent"}},
	}
	pids, changed, ended, err = e.syncNested(ctx, e.Pane, shellPid, []string{"fakeagent"}, heldRuns, names, idleTree)
	if err != nil {
		t.Fatal(err)
	}
	if len(pids) != 0 || !changed || !ended {
		t.Fatalf("ended sync = (%v, %v, %v), want ([], true, true)", pids, changed, ended)
	}
	if got := s.Display(t, e.Pane, "#{"+optHeld+"}|#{"+attention.OptNested+"}"); got != "|" {
		t.Errorf("held|nested = %q, want both gone", got)
	}
	if st, reason, err := e.Core.FlagOf(ctx, e.Pane); err != nil || st != attention.Done || reason != "turn ended" {
		t.Errorf("flag = %s %q (err=%v), want done, turn ended", st, reason, err)
	}
}
