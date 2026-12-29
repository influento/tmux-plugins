package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// A turn held by runs the agent started ends when the runs do; a turn the
// agent takes meanwhile is its own, and the runs' end leaves it working.
func TestHeldTurn(t *testing.T) {
	ctx := context.Background()
	hold := func(t *testing.T, e *Env, a *subAgent) {
		t.Helper()
		if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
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
		if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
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
		if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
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
		if ended, err := e.endHooksHeld(ctx, e.Pane, a, l, busy); err != nil || ended {
			t.Fatalf("busy: ended=%v, err=%v; want false, nil", ended, err)
		}
		if st, _ := flag(t, e); st != attention.Working {
			t.Errorf("flag = %s while the agent works, want working", st)
		}
		before := func() (time.Time, bool) { return time.Now().Add(-time.Hour), true }
		if ended, err := e.endHooksHeld(ctx, e.Pane, a, l, before); err != nil || ended {
			t.Fatalf("before: ended=%v, err=%v; want false, nil", ended, err)
		}
		if st, _ := flag(t, e); st != attention.Working {
			t.Errorf("flag = %s for an idle from before the turn, want working", st)
		}
		idle := func() (time.Time, bool) { return time.Now().Add(time.Second), true }
		if ended, err := e.endHooksHeld(ctx, e.Pane, a, l, idle); err != nil || !ended {
			t.Fatalf("idle: ended=%v, err=%v; want true, nil", ended, err)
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
	if err := e.Apply(ctx, a, spec.Event{Kind: spec.Working, SessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	names := e.Registry.ProcessNames()
	const shellPid, agentPid, nestedPid = 100, 200, 300
	runningTree := proc.Tree{
		shellPid: {{PID: agentPid, PPID: shellPid, State: 'S', Comm: "fakeagent"}},
		agentPid: {{PID: nestedPid, PPID: agentPid, State: 'S', Comm: "fakeagent"}},
	}

	pids, changed, ended, err := e.syncNested(ctx, e.Pane, shellPid, nil, "", names, runningTree, func() proc.Tree { return runningTree })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pids, []int{nestedPid}) || !changed || ended {
		t.Fatalf("first sync = (%v, %v, %v), want ([%d], true, false)", pids, changed, ended, nestedPid)
	}
	if got := s.Display(t, e.Pane, "#{"+attention.OptNested+"}"); got != "fakeagent" {
		t.Fatalf("nested = %q, want fakeagent", got)
	}

	pids, changed, ended, err = e.syncNested(ctx, e.Pane, shellPid, []string{"fakeagent"}, "", names, runningTree, func() proc.Tree { return runningTree })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pids, []int{nestedPid}) || changed || ended {
		t.Fatalf("unchanged sync = (%v, %v, %v), want ([%d], false, false)", pids, changed, ended, nestedPid)
	}

	if err := e.paneOpts(ctx, map[string]string{optHeld: heldRuns}); err != nil {
		t.Fatal(err)
	}
	idleTree := proc.Tree{
		shellPid: {{PID: agentPid, PPID: shellPid, State: 'S', Comm: "fakeagent"}},
	}
	pids, changed, ended, err = e.syncNested(ctx, e.Pane, shellPid, []string{"fakeagent"}, heldRuns, names, idleTree, func() proc.Tree { return idleTree })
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

// What a hook wrote after the caller read the pane and the processes stands:
// the sync writes only from a read under the lock.
func TestSyncNestedReadsAgain(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	e, _, _, s := subEnv(t)
	names := []string{"fakeagent"}
	const shellPid, agentPid, nestedPid = 100, 200, 300
	idle := proc.Tree{shellPid: {{PID: agentPid, PPID: shellPid, State: 'S', Comm: "fakeagent"}}}
	running := proc.Tree{
		shellPid: idle[shellPid],
		agentPid: {{PID: nestedPid, PPID: agentPid, State: 'S', Comm: "fakeagent"}},
	}
	e.LockPath = filepath.Join(s.RuntimeDir, "lock")
	fresh := func(tree proc.Tree) func() proc.Tree {
		return func() proc.Tree {
			// Not TryLock: see unlockedGitEnv.
			ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			if unlock, err := lockfile.Lock(ctx, e.LockPath); err == nil {
				unlock()
				t.Error("the processes were read again without the lock")
			}
			return tree
		}
	}
	nested := "#{" + optHeld + "}|#{" + attention.OptNested + "}"

	if err := e.paneOpts(ctx, map[string]string{optHeld: heldRuns, attention.OptNested: "fakeagent"}); err != nil {
		t.Fatal(err)
	}
	pids, changed, ended, err := e.syncNested(ctx, e.Pane, shellPid, nil, heldRuns, names, idle, fresh(running))
	if err != nil || !slices.Equal(pids, []int{nestedPid}) || changed || ended {
		t.Errorf("a run started meanwhile: sync = (%v, %v, %v, %v), want ([%d], false, false, nil)", pids, changed, ended, err, nestedPid)
	}
	if got := s.Display(t, e.Pane, nested); got != heldRuns+"|fakeagent" {
		t.Errorf("a run started meanwhile: held|nested = %q, want both kept", got)
	}

	if err := e.paneOpts(ctx, clearOpts(sessionOpts)); err != nil {
		t.Fatal(err)
	}
	pids, changed, ended, err = e.syncNested(ctx, e.Pane, shellPid, nil, "", names, running, fresh(running))
	if err != nil || len(pids) != 0 || changed || ended {
		t.Errorf("the session ended meanwhile: sync = (%v, %v, %v, %v), want ([], false, false, nil)", pids, changed, ended, err)
	}
	if got := s.Display(t, e.Pane, nested); got != "|" {
		t.Errorf("the session ended meanwhile: held|nested = %q, want none", got)
	}
}

// answerAgent is an agent whose transcript ends with answer.
type answerAgent struct {
	*subAgent
	answer Answer
}

func (answerAgent) ProcessNames() []string         { return []string{"fakeagent"} }
func (a answerAgent) Answers(string, int) []Answer { return []Answer{a.answer} }

// runProcs returns a process tree with one run alive below the pane's agent:
// the test's own process, under the agent's name.
func runProcs(t *testing.T, e *Env) func() proc.Tree {
	t.Helper()
	l, err := e.readLive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	run, err := proc.ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	run.Comm = "fakeagent"
	const agentPid = -1 // in the tree alone
	return func() proc.Tree {
		return proc.Tree{l.panePid: {{PID: agentPid, Comm: "fakeagent"}}, agentPid: {run}}
	}
}

func applyWithRun(t *testing.T, e *Env, a Agent, ev spec.Event) error {
	t.Helper()
	ctx := context.Background()
	l, err := e.readLive(ctx)
	return e.apply(ctx, a, ev, hookRead{live: l, liveErr: err, procs: runProcs(t, e)})
}

// A held turn that ended on a question in prose flags the pane needs-you
// and leaves the agent done, also when the hold set the working flag after
// the answer: the turn's end came at a pane that was not working.
func TestHeldTurnKeepsItsQuestion(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, message, asks string
		own                 attention.State
	}{
		{"a question", "The docs are written. Merge them?", "Merge them?", attention.Done},
		{"asks", "The docs are written.\n\n## Needs you\n\n1. Merge them?\n", "1 ask: Merge them?", attention.NeedsYou},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, sub, _, s := subEnv(t)
			a := answerAgent{sub, Answer{Text: c.message, At: time.Now().Add(-time.Minute)}}
			e.Registry = NewRegistry(a)
			if err := applyWithRun(t, e, a, spec.Event{Kind: spec.TurnEnd, SessionID: sessionA, Answer: c.message}); err != nil {
				t.Fatal(err)
			}
			if got := s.Display(t, e.Pane, "#{@attention}|#{"+optHeld+"}|#{"+optAsks+"}"); got != "working|"+heldRuns+"|"+c.asks {
				t.Fatalf("flag|held|asks = %q while the run lives, want working|%s|%s", got, heldRuns, c.asks)
			}
			if err := e.SweepNested(ctx); err != nil {
				t.Fatal(err)
			}
			wantFlag(t, e, attention.NeedsYou, c.asks)
			if got := s.Display(t, e.Pane, "#{"+optState+"}"); got != string(c.own) {
				t.Errorf("%s = %q, want %q", optState, got, c.own)
			}
		})
	}
}

// A turn the user cuts short is not held by the agent's nested runs.
func TestCanceledTurnNotHeldByRuns(t *testing.T) {
	e, sub, s, _, _ := tasksEnv(t)
	a := answerAgent{subAgent: sub}
	e.Registry = NewRegistry(a)
	if err := applyWithRun(t, e, a, spec.Event{Kind: spec.TurnEnd, SessionID: sessionA, Canceled: true}); err != nil {
		t.Fatal(err)
	}
	wantFlag(t, e, "", "")
	if got := s.Display(t, e.Pane, "#{"+optHeld+"}"); got != "" {
		t.Errorf("held = %q after a cancel, want gone", got)
	}
}
