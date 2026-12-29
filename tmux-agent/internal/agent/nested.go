package agent

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// An agent can start other agents outside its own subagents: a script of
// claude -p runs from a shell in the background, say. Their hooks are
// dropped (proc.NestedHook), so the pane learns of them from the process tree.
// A pane lists them in attention.OptNested, and a turn that ends while
// they run leaves the pane working and held (optHeld): the agent waits on
// them, not on the user. When the last one ends, the turn is done.

// nestedRuns are the agent processes that run below the agent of the pane
// whose shell is pid; none when the process table cannot be read.
func (e *Env) nestedRuns(pid int) []proc.Proc {
	return e.nestedRunsIn(pid, proc.ProcessTree)
}

// nestedRunsAt is nestedRuns for a hook that can have read the tree ahead:
// a run that ended while the hook waited for the lock is none.
func (e *Env) nestedRunsAt(pid int, procs func() proc.Tree) []proc.Proc {
	if procs == nil {
		return e.nestedRuns(pid)
	}
	return slices.DeleteFunc(e.nestedRunsIn(pid, procs), func(r proc.Proc) bool {
		now, err := proc.ReadProc(r.PID)
		return err != nil || now.Start != r.Start || now.State == 'Z'
	})
}

func (e *Env) nestedRunsIn(pid int, tree func() proc.Tree) []proc.Proc {
	if pid <= 0 {
		return nil
	}
	procs := tree()
	if procs == nil {
		return nil
	}
	return proc.NestedProcs(pid, e.Registry.ProcessNames(), procs)
}

// holdFor marks the pane's ended turn as held by runs, and lists them.
func (e *Env) holdFor(ctx context.Context, pane string, l live, runs []proc.Proc) error {
	opts := map[string]string{optHeld: heldRuns}
	names, roles := e.runsOf(runs)
	listed := slices.Equal(l.nested, names)
	if !listed {
		opts[attention.OptNested] = strings.Join(names, " ")
		opts[attention.OptNestedRoles] = roles
	}
	if err := e.optsOf(ctx, pane, opts); err != nil {
		return err
	}
	if !listed {
		e.changed(ctx)
	}
	return nil
}

func (e *Env) changed(ctx context.Context) {
	if e.Core.Changed != nil {
		e.Core.Changed(ctx)
	}
}

// syncNested brings pane's list of nested runs up to date, and ends its held
// turn when they all ended. listed, heldBy and tree are what the caller read
// without the lock: they only tell whether there is something to do. What is
// written comes from the pane and from fresh, a new read of the processes,
// under the lock. It returns the running nested processes' pids, whether the
// pane's listed runs changed, and whether a held turn was ended.
func (e *Env) syncNested(ctx context.Context, pane string, panePid int, listed []string, heldBy string, names []string, tree proc.Tree, fresh func() proc.Tree) (pids []int, changed, ended bool, err error) {
	procs := proc.NestedProcs(panePid, names, tree)
	runs, _ := e.runsOf(procs)
	if slices.Equal(runs, listed) && (heldBy != heldRuns || len(runs) > 0) {
		return pidsOf(procs), false, false, nil
	}
	defer e.lock(ctx)()
	l, err := e.liveOf(ctx, pane)
	if err != nil || l.agent == "" {
		return nil, false, false, err
	}
	if tree = fresh(); tree == nil {
		return nil, false, false, nil
	}
	procs = proc.NestedProcs(panePid, names, tree)
	runs, roles := e.runsOf(procs)
	if !slices.Equal(runs, l.nested) {
		if err := e.optsOf(ctx, pane, map[string]string{attention.OptNested: strings.Join(runs, " "), attention.OptNestedRoles: roles}); err != nil {
			return nil, false, false, err
		}
		changed = true
	}
	if l.heldBy == heldRuns && len(runs) == 0 {
		pe := *e
		pe.Pane = pane
		if err := pe.markTurnEnd(ctx, e.Registry.Get(l.agent), l.heldEnd(), l, l.session, nil); err != nil {
			return nil, changed, false, err
		}
		ended = true
	}
	return pidsOf(procs), changed, ended, nil
}

func pidsOf(procs []proc.Proc) []int {
	var pids []int
	for _, p := range procs {
		pids = append(pids, p.PID)
	}
	return pids
}

// SweepNested brings each agent pane's list of nested runs up to date,
// and ends the held turn of a pane whose runs all ended.
func (e *Env) SweepNested(ctx context.Context) error {
	format := strings.Join([]string{
		"#{pane_id}", "#{pane_pid}", "#{" + optAgent + "}", "#{" + attention.OptNested + "}", "#{" + optHeld + "}",
	}, "\x1f")
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", format)
	if err != nil {
		return err
	}
	type pane struct {
		id, heldBy string
		nested     []string
		pid        int
	}
	var panes []pane
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(l, "\x1f", 5)
		if len(f) < 5 || f[2] == "" {
			continue
		}
		panes = append(panes, pane{id: f[0], pid: atoi(f[1]), nested: strings.Fields(f[3]), heldBy: f[4]})
	}
	if len(panes) == 0 {
		return nil
	}
	tree := proc.ProcessTree()
	if tree == nil {
		return nil
	}
	names := e.Registry.ProcessNames()
	listed := false
	for _, p := range panes {
		_, ch, _, err := e.syncNested(ctx, p.id, p.pid, p.nested, p.heldBy, names, tree, proc.ProcessTree)
		if ch {
			listed = true
		}
		if err != nil && !isGone(err) {
			return err
		}
		if p.heldBy == heldHooks {
			// A watcher ends it when the agent goes idle; this is for a
			// pane whose watcher is gone.
			if err := e.endHooksHeldIdle(ctx, p.id, proc.FirstAgentBelow(p.pid, names, tree)); err != nil && !isGone(err) {
				return err
			}
		}
	}
	if listed {
		e.changed(ctx)
	}
	return nil
}

// endHooksHeldIdle ends the turn of pane held by its agent's turn-end
// hooks, once its agent, process pid, went idle after the flag.
func (e *Env) endHooksHeldIdle(ctx context.Context, pane string, pid int) error {
	if pid <= 0 {
		return nil
	}
	pe := *e
	pe.Pane = pane
	before, err := pe.readLive(ctx)
	if err != nil || before.heldBy != heldHooks {
		return err
	}
	asked := e.askIdle(ctx, e.Registry.Get(before.agent), pid, before)
	defer e.lock(ctx)()
	l, err := pe.readLive(ctx)
	if err != nil || l.heldBy != heldHooks || l.agent != before.agent {
		return err
	}
	a := e.Registry.Get(l.agent)
	id, ok := a.(spec.Idler)
	if !ok {
		return nil
	}
	_, err = e.endHooksHeld(ctx, pane, a, l, func() (time.Time, bool) { return e.idleSince(ctx, a, id, pid, l, asked) })
	return err
}

// atoi is n, or 0 for no number.
func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}
