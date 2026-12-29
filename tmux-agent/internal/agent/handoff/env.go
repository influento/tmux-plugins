// Package handoff keeps or moves the context of a pane's agent: it moves an
// idle session to a new one, compacts a full one, and keeps an idle one's
// prompt cache warm. It knows the pane and the agent layer only through
// Host and the values it is given. What it decides is in handoff_plan.go
// and what it writes in handoff_format.go, without I/O.
package handoff

import (
	"context"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Env is what the moves of one pane work with. Host and the functions are
// always set, but Reply.
type Env struct {
	Tmux     attention.Tmux
	Core     *attention.Core
	Store    *store.Store // no logs and records when nil
	Registry *spec.Registry
	Pane     string
	Host     Host
	Now      func() time.Time
	Getenv   func(string) string
	Logf     func(format string, args ...any)
	Debugf   func(format string, args ...any)
	Emit     func(events.Event)
	// Reply prints what the calling hook tells the agent; nil outside a
	// hook.
	Reply func([]byte)
	// PrepEnv is the environment of a run whose hooks do not count as the
	// pane's.
	PrepEnv func() []string
}

// Host is the agent layer around the moves.
type Host interface {
	PaneHost
	InputHost
	SessionHost
}

// PaneHost reads and writes a pane's record.
type PaneHost interface {
	// Lock takes the lock of the agent layer; the function gives it back.
	Lock(ctx context.Context) func()
	Live(ctx context.Context, pane string) (Live, error)
	// SetOpts writes options of pane; a value of "" unsets.
	SetOpts(ctx context.Context, pane string, opts map[string]string) error
	// Changed has the open panels read the panes again.
	Changed(ctx context.Context)
	// Wake asks pane's watcher for a look, and tells whether there is one.
	Wake(pane string) bool
}

// InputHost types into an agent, and reads its screen.
type InputHost interface {
	// TypeIn types in.Text into the input box of pane's agent and sends it,
	// once nothing is in the way; else why says what is (WhyReady).
	TypeIn(ctx context.Context, pane string, in Input) (why string, err error)
	// SendText types text without a look at what is in the way.
	SendText(ctx context.Context, a spec.Agent, pane, text string, first ...string) error
	Screen(ctx context.Context, pane string) (string, error)
	// Typing reports whether a client that shows pane had a key just now.
	Typing(ctx context.Context, pane string) (bool, error)
	// HoldsDraft reports whether a draft is in the input box.
	HoldsDraft(ctx context.Context, pane string, a spec.Agent) (bool, error)
}

// SessionHost follows an agent's sessions and process.
type SessionHost interface {
	// AgentPid is the agent process of the pane l; an error for none.
	AgentPid(l Live) (int, error)
	// Remember updates the session's record.
	Remember(a spec.Agent, session string, fn func(*store.Session))
	// FollowSchedules gives the schedules of session from to session to.
	FollowSchedules(a spec.Agent, from, to string)
}

// Input is text for the input box of an agent.
type Input struct {
	Agent spec.Agent
	Pid   int
	Live  Live
	Text  string
	// Before runs once nothing is in the way; its error stops the typing.
	// None when nil.
	Before func() error
	// First are tmux commands that run in one list with the keys, before
	// them.
	First []string
}

// HeldTasks is Live.HeldBy for a turn that background tasks or subagents
// hold, whose end wakes the agent.
const HeldTasks = "tasks"

// The options of a pane's live record that a move writes too.
const (
	OptReason    = "@agent_reason"     // the state's reason
	OptNameGiven = "@agent_name_given" // the name the agent got: at its start, or typed in last
)

// Live is what the moves need of a pane's live record.
type Live struct {
	Agent, Session, Transcript, Cwd string
	NameGiven                       string // OptNameGiven
	Context                         string // the context share, in percent
	Usage                           string // the last reading of the account's limits
	Flag                            attention.State
	InTurn                          bool // the agent works on a turn, or waits in one on the user
	Held                            bool // the turn ended, held by HeldBy
	HeldBy                          string
	Subagents, Nested               []string
	PanePid                         int
	WindowID                        string
	InMode                          bool
	Closing                         bool   // the window closes at the turn's end
	Move, Moved                     string // OptMove, OptMoved
	Armed, Rest                     bool   // OptArmed, OptRest
	Opts                            Opts
	PromptSent, PromptFrom          string    // of the prompt an agent sent last, until its receipt
	TurnEnded                       time.Time // OptTurnEnded, zero for none
	Keep, Warm                      string    // OptKeep, attention.OptWarm
}

// tasksHeld reports whether the pane's turn is held only by background
// tasks or subagents: the agent idles at its input box meanwhile.
func (l Live) tasksHeld() bool { return l.HeldBy == HeldTasks }

// Look is one look of a watcher at its pane.
type Look struct {
	*WatchState
	Agent     spec.Agent
	Process   int       // the agent's process, 0 until known
	ProcessAt time.Time // when the watcher first knew it
	Dir       string    // the folder the agent process started in
	// Start starts the session of a start event whose hook did not come.
	Start func(ctx context.Context, ev spec.Event) error
}

// WatchState is what a watcher knows of its pane's moves from one look to
// the next.
type WatchState struct {
	prep      *PrepRun // the run that prepares the session a move goes to
	prepared  chan *PrepRun
	arrivedAt time.Time // when a switch was seen to have happened, its hook not yet
	idleAt    time.Time // when a handoff turn was seen over, its end not yet
	wake      wakeState
	goal      spec.GoalRead // the last read of the session's goal
	given     []held        // given to the session; the box can still hold their text
	next      time.Duration // when the look's steps are due again; 0 for never
}

// NewWatchState is a watcher's state at its start.
func NewWatchState() WatchState { return WatchState{prepared: make(chan *PrepRun, 1)} }

// Prepared gives each run that prepared a session, once it is over; its
// receiver calls Done.
func (w *WatchState) Prepared() <-chan *PrepRun { return w.prepared }

// NextLook is how long until the steps of the last look are due again; 0
// for never.
func (w *WatchState) NextLook() time.Duration { return w.next }

// paneOpts writes options of the pane: a value of "" unsets.
func (e *Env) paneOpts(ctx context.Context, opts map[string]string) error {
	return e.Host.SetOpts(ctx, e.Pane, opts)
}

// typeIn types text into the pane's agent (Host.TypeIn).
func (e *Env) typeIn(ctx context.Context, w *Look, l Live, text string, before func() error, first ...string) (why string, err error) {
	return e.Host.TypeIn(ctx, e.Pane, Input{Agent: w.Agent, Pid: w.Process, Live: l, Text: text, Before: before, First: first})
}

// capsOf is what the adapter of a can do for its context.
func capsOf(a spec.Agent) agentCaps {
	var c agentCaps
	_, c.hands = a.(spec.Handoffer)
	_, c.compacts = a.(spec.Compactor)
	_, c.warms = a.(spec.Warmer)
	_, c.rewinds = a.(spec.Rewinder)
	return c
}
