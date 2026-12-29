package agent

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

// handoffEnv is what package handoff works with, for e's pane.
func (e *Env) handoffEnv() *handoff.Env {
	he := &handoff.Env{
		Tmux: e.Tmux, Core: e.Core, Store: e.Store, Registry: e.Registry, Pane: e.Pane, Host: handoffHost{e},
		Now: e.now, Getenv: e.getenv, Logf: e.logf, Debugf: e.debugf, Emit: e.emit, PrepEnv: outsidePane,
	}
	if e.Reply != nil {
		he.Reply = e.reply
	}
	return he
}

// handoffHost is the agent layer as package handoff sees it (handoff.Host).
type handoffHost struct{ e *Env }

var _ handoff.Host = handoffHost{}

func (h handoffHost) Lock(ctx context.Context) func() { return h.e.lock(ctx) }

func (h handoffHost) Live(ctx context.Context, pane string) (handoff.Live, error) {
	l, err := h.e.liveOf(ctx, pane)
	if err != nil {
		return handoff.Live{}, err
	}
	return l.forHandoff(), nil
}

func (h handoffHost) SetOpts(ctx context.Context, pane string, opts map[string]string) error {
	return h.e.optsOf(ctx, pane, opts)
}

func (h handoffHost) Changed(ctx context.Context) { h.e.changed(ctx) }

func (h handoffHost) Wake(pane string) bool { return h.e.wake(pane, wakeLook) }

func (h handoffHost) TypeIn(ctx context.Context, pane string, in handoff.Input) (why string, err error) {
	pe := *h.e
	pe.Pane = pane
	// What readyFor asks of a pane's record.
	l := live{
		session: in.Live.Session, transcript: in.Live.Transcript, subagents: in.Live.Subagents,
		inMode: in.Live.InMode, closing: in.Live.Closing,
	}
	return pe.typeIn(ctx, in.Agent, in.Pid, l, in.Text, in.Before, in.First...)
}

func (h handoffHost) SendText(ctx context.Context, a spec.Agent, pane, text string, first ...string) error {
	return h.e.SendText(ctx, a, pane, text, first...)
}

func (h handoffHost) Screen(ctx context.Context, pane string) (string, error) {
	return h.e.screen(ctx, pane)
}

func (h handoffHost) Typing(ctx context.Context, pane string) (bool, error) {
	return h.e.typing(ctx, pane)
}

func (h handoffHost) HoldsDraft(ctx context.Context, pane string, a spec.Agent) (bool, error) {
	by, err := h.e.boxHolds(ctx, pane, a)
	return by == heldByDraft, err
}

func (h handoffHost) AgentPid(l handoff.Live) (int, error) {
	pid := 0
	if tree := proc.ProcessTree(); l.Session != "" && tree != nil {
		pid = proc.FirstAgentBelow(l.PanePid, h.e.Registry.ProcessNames(), tree)
	}
	if pid <= 0 {
		return 0, ErrNoAgentRuns
	}
	return pid, nil
}

func (h handoffHost) Remember(a spec.Agent, session string, fn func(*store.Session)) {
	h.e.remember(a, session, fn)
}

func (h handoffHost) FollowSchedules(a spec.Agent, from, to string) {
	h.e.followSchedules(a, from, to)
}

// forHandoff is what package handoff needs of l.
func (l live) forHandoff() handoff.Live {
	return handoff.Live{
		Agent: l.agent, Session: l.session, Transcript: l.transcript, Cwd: l.cwd, NameGiven: l.nameGiven,
		Context: l.context, Usage: l.usage, Flag: l.flag, InTurn: l.inTurn(), Held: l.held, HeldBy: l.heldBy,
		Subagents: l.subagents, Nested: l.nested, PanePid: l.panePid, WindowID: l.windowID, InMode: l.inMode, Closing: l.closing,
		Move: l.move, Moved: l.moved, Armed: l.armed, Rest: l.rest, Opts: l.handoff,
		PromptSent: l.promptSent, PromptFrom: l.promptFrom, TurnEnded: l.turnEnded, Keep: l.keep, Warm: l.warm,
	}
}

// handoffLook is the look of w at the pane read as l.
func (e *Env) handoffLook(w *watchState, l live) *handoff.Look {
	return &handoff.Look{
		WatchState: &w.WatchState, Agent: w.a, Process: w.process, ProcessAt: w.processAt, Dir: w.start,
		Start: func(ctx context.Context, ev spec.Event) error {
			we := e.asAgent(w.process)
			if err := we.start(ctx, w.a, ev, l, nil); err != nil {
				return err
			}
			return we.refresh(ctx, w.a, ev, l, ev.SessionID, nil)
		},
	}
}

// asAgent is e for a watcher that stands in for a hook of the agent
// process pid: what a hook reads above itself is that process's.
func (e *Env) asAgent(pid int) *Env {
	we := *e
	we.AgentArgs = func(names []string, _ int) ([]string, bool) {
		p, err := proc.ReadProc(pid)
		if err != nil {
			return nil, false
		}
		return proc.AgentArgs(p, names), true
	}
	return &we
}

// paneEnv is what makes tmux-agent's hook count a run as the pane's.
var paneEnv = []string{"TMUX", "TMUX_PANE", "TMUX_AGENT_RUN", StartEnv}

// outsidePane is the environment of a run that is none of the pane's.
func outsidePane() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(paneEnv, name)
	})
}

// moving reports whether the pane's agent is on its way to a new session:
// it then takes no prompt and no rename from tmux-agent.
func (e *Env) moving(l live) bool { return handoff.MovingAt(l.move, e.now()) }

// busy reports whether tmux-agent changes the pane's session now: a move,
// a ping or a compaction.
func (e *Env) busy(l live) bool { return e.moving(l) || handoff.KeepingAt(l.keep, e.now()) }

// dropMove is handoff.Env's DropMove.
func (e *Env) dropMove(ctx context.Context, pane string) error {
	return e.handoffEnv().DropMove(ctx, pane)
}

// MoveStep is handoff.Env's MoveStep.
func (e *Env) MoveStep(path string) string { return e.handoffEnv().MoveStep(path) }

// SweepMoves is handoff.Env's SweepMoves.
func (e *Env) SweepMoves(ctx context.Context) error { return e.handoffEnv().SweepMoves(ctx) }

// HandoffUndo is handoff.Env's Undo.
func (e *Env) HandoffUndo(ctx context.Context, a Agent) error { return e.handoffEnv().Undo(ctx, a) }

// Compact is handoff.Env's Compact.
func (e *Env) Compact(ctx context.Context, timeout time.Duration) error {
	return e.handoffEnv().Compact(ctx, timeout)
}

// MoveData is handoff.Env's MoveData.
func (e *Env) MoveData(a Agent) (tally.MoveData, error) { return e.handoffEnv().MoveData(a) }

// LeftPane tells the watcher of pane that the user left it: a full context
// that waits to be handed off, and a switch that waits for the keys to
// pause, wait for that.
func (e *Env) LeftPane(pane string) { e.wake(pane, wakeLook) }

// LeftAsking closes the window of a pane marked attention.OptClosing whose
// turn ended asking the user (optAsks), now that the user left the pane:
// they saw what it asks. A needs-you in a turn has no asks: its turn goes
// on once answered.
func (e *Env) LeftAsking(ctx context.Context, pane string) error {
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane,
		"#{"+attention.OptClosing+"}\x1f#{@attention}\x1f#{"+optAsks+"}\x1f#{"+optHeld+"}")
	if err != nil {
		return err
	}
	// A turn background tasks hold is not over: their end wakes the agent.
	f := strings.SplitN(out, "\x1f", 4)
	if len(f) < 4 || f[0] == "" || attention.State(f[1]) != attention.NeedsYou || f[2] == "" || f[3] == heldTasks {
		return nil
	}
	return e.Core.CloseMarked(ctx, pane)
}
