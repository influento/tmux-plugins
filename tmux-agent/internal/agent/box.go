package agent

import (
	"context"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
)

func (e *Env) boxEnv() *proc.BoxEnv {
	return &proc.BoxEnv{
		Tmux: e.Tmux, Store: e.Store, Registry: e.Registry, BoxSlice: e.BoxSlice,
		Now: e.now, Getenv: e.getenv, Logf: e.logf, NotifyLeftover: e.NotifyLeftover,
	}
}

// CallerInAgent is proc.CallerInAgent for the registered agents.
func (e *Env) CallerInAgent(panePid int) bool {
	return proc.CallerInAgent(panePid, e.Registry.ProcessNames(), e.server())
}

// ByAgent is proc.BoxEnv's.
func (e *Env) ByAgent(panePid int) bool { return e.boxEnv().ByAgent(panePid, e.server()) }

// ListBoxes is proc.BoxEnv's List.
func (e *Env) ListBoxes(ctx context.Context, all bool) ([]proc.BoxInfo, error) {
	return e.boxEnv().List(ctx, all)
}

// KillBox is proc.BoxEnv's Kill.
func (e *Env) KillBox(ctx context.Context, box string) error { return e.boxEnv().Kill(ctx, box) }

// GiveBox is proc.BoxEnv's Give.
func (e *Env) GiveBox(srcBox, dstBox string) ([]proc.BoxProcess, error) {
	return e.boxEnv().Give(srcBox, dstBox)
}

// BoxProcesses is proc.BoxEnv's Processes.
func (e *Env) BoxProcesses(box string) ([]proc.BoxProcess, error) {
	return e.boxEnv().Processes(box)
}

// notifyLeftover tells of the processes that the ended session of agent a,
// in the pane read as l, left in box. An unknown agent (nil) has no event.
func (e *Env) notifyLeftover(a Agent, l live, box string) {
	b := e.boxEnv()
	if a != nil {
		b.Emit = func(ev events.Event) {
			ev.Agent = a.Name()
			e.emitFor(l, ev)
		}
	}
	b.Leftover(l.windowName, box)
}
