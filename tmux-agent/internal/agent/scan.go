package agent

import (
	"context"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/scan"
)

// Scan is what the scanners of the agents' files work with.
func (e *Env) Scan() *scan.Config {
	return &scan.Config{
		Store: e.Store, Registry: e.Registry, Lock: e.lock, RunningSessions: e.runningSessions,
		Now: e.now, Getenv: e.getenv, Logf: e.logf,
	}
}

// runningSessions are the sessions that an agent process runs in a pane
// now. A pane keeps the session of a run that was killed, for a resume.
func (e *Env) runningSessions(ctx context.Context) (map[string]bool, error) {
	panes, err := e.AgentPanes(ctx)
	if err != nil {
		return nil, err
	}
	names, tree := e.Registry.ProcessNames(), proc.ProcessTree()
	out := map[string]bool{}
	for _, p := range panes {
		if p.Session != "" && proc.FirstAgentBelow(p.Pid, names, tree) != 0 {
			out[p.Session] = true
		}
	}
	return out, nil
}

// limits starts, at the end of a turn of an agent that is a LimitReader,
// the background ask of its limits, unless it was asked lately.
func (e *Env) limits(a Agent) {
	if _, ok := a.(LimitReader); !ok || e.Limits == nil || e.Scan().AskedLately(a) {
		return
	}
	e.Limits(a)
}
