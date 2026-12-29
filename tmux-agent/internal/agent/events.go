package agent

import (
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// EventFormat is what the core reads with a pane's flag for the line of
// its change (attention.Core.EventFormat): its window's name, its agent
// and its session.
const EventFormat = "#{window_name}\x1f#{" + optAgent + "}\x1f#{" + optSession + "}"

// EventInfo reads what EventFormat gave into an event's window, agent
// and session.
func EventInfo(info string, ev *events.Event) {
	f := strings.SplitN(info, "\x1f", 3)
	for len(f) < 3 {
		f = append(f, "")
	}
	ev.Window, ev.Agent, ev.Session = f[0], f[1], f[2]
}

// emit writes ev to the event log, for the hook's pane when it names
// none.
func (e *Env) emit(ev events.Event) {
	if e.Emit == nil {
		return
	}
	if ev.Pane == "" {
		ev.Pane = e.Pane
	}
	e.Emit(ev)
}

// emitFor writes ev for the pane read as l: its window, agent and
// session, where ev names none.
func (e *Env) emitFor(l live, ev events.Event) {
	if ev.Pane == "" {
		ev.Pane = l.pane
	}
	ev.Window, ev.Agent, ev.Session = or(ev.Window, l.windowName), or(ev.Agent, l.agent), or(ev.Session, l.session)
	e.emit(ev)
}

// startHow is how a session started, for its event: new, resumed, or
// after a /clear.
func startHow(ev spec.Event) string {
	switch {
	case ev.Clear:
		return "clear"
	case ev.Resume:
		return "resume"
	}
	return "new"
}

// handoffEvent is the event of a handoff log's line: a move's, unless it
// is of what keeps a context.
func handoffEvent(what store.HandoffWhat) string {
	switch what {
	case keptWarm, warmStopped:
		return events.WarmPing
	case keptCompacted, compactFailed:
		return events.Compaction
	}
	return events.MoveStep
}

// keepEvent is the event of a step of keep's record of kind.
func keepEvent(kind string) string {
	if kind == keepCompact {
		return events.Compaction
	}
	return events.WarmPing
}
