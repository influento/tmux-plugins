package agent

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Env is what the agent layer works on: one tmux server, one pane, the
// records, and the lock that keeps two events from interleaving.
type Env struct {
	Tmux     attention.Tmux
	Core     *attention.Core
	Store    *store.Store
	Registry *Registry
	// Pane is the pane the agent runs in ($TMUX_PANE); empty outside tmux.
	Pane string
	// Run is the launcher's pid from $TMUX_AGENT_RUN; 0 without one.
	Run int
	// runBox is the box the launcher's agent runs in, "" for none, and
	// runFrom the cgroup the launcher left for it.
	runBox, runFrom string
	// runStart is when the launcher's run began.
	runStart time.Time
	// BoxSlice overrides the agents.slice directory for box operations;
	// discovered from /proc/self/cgroup when empty.
	BoxSlice string
	// NotifyLeftover is called when a session ends with non-agent processes
	// still running in its box; none when nil.
	NotifyLeftover func(window, box string, procs []proc.BoxProcess)
	// NotifySchedules is called when an agent ends whose conversation has
	// schedules, the one due first first.
	NotifySchedules func(scs []store.Schedule)
	// LockPath is the lock file; no locking when empty.
	LockPath string
	// LockWait bounds the wait for the lock. Past it the event goes ahead
	// unlocked: a late event is worse than a rare race.
	LockWait time.Duration
	// Nested reports whether the calling hook belongs to an agent started
	// inside another one. proc.NestedHook when nil.
	Nested func(names []string, run int) bool
	// AgentArgs reads the arguments of the calling hook's agent process;
	// the nearest agent process above the hook when nil.
	AgentArgs func(names []string, run int) ([]string, bool)
	// OtherHooks reports whether hooks the agent started with the calling
	// one, for the same event, still run, in the hook's pane of server.
	// proc.OtherHooks when nil.
	OtherHooks func(names []string, server int) bool
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Git reads a folder's checkout; git.HeadOf when nil.
	Git func(ctx context.Context, dir string) (git.Head, error)
	// gitRetry is how long the watcher waits to read a checkout again that
	// git did not read in time; gitRetryDelay when 0.
	gitRetry time.Duration
	// Getenv reads the agent's environment, for its settings; os.Getenv
	// when nil.
	Getenv func(string) string
	// Log receives errors that must not reach the agent; none when nil.
	Log func(format string, args ...any)
	// Debug receives what helps explain a flag or a share after the fact:
	// each hook event, each change of the share; none when nil.
	Debug func(format string, args ...any)
	// Fill starts, in the background, the read of the agent's files for
	// the subagents of the session that ended (scan.Config.ScanSubagents);
	// none when nil. The files can be large, so the hook never reads them
	// itself.
	Fill func(a Agent, sf SessionFiles, ids []string)
	// Limits starts, in the background, the ask of agent a's limits
	// (scan.Config.KeepLimits); none when nil.
	Limits func(a Agent)
	// Watcher starts, in the background, a watcher (Watch) for the agent
	// in pane, process pid, which runs without one; none when nil.
	Watcher func(a Agent, pane string, pid int)
	// NotesDir holds a note per agent process: its session (see
	// lineage.go); none when empty.
	NotesDir string
	// Lineage names the agent process of the calling hook and the agent
	// process above that one; procLineage when nil.
	Lineage func(names []string) (self, parent string)
	// Reply prints what the calling hook tells the agent; none when nil.
	// replied tells that it did: a hook prints one reply.
	Reply   func([]byte)
	replied bool
	// Tools is what a session's start tells the agent of the tmux-agent
	// commands it runs; nothing when empty.
	Tools string
	// MoreTools is what it tells after Tools of the other commands on the
	// machine an agent runs (jobgate); read only when it tells, as it runs
	// them. Nothing when nil or empty.
	MoreTools func() string
	// Emit writes a line to the event log; none when nil.
	Emit func(events.Event)
	// ThenShell is a shell the launcher becomes, as a login shell, once its
	// run is over, in place of exiting: start's window keeps a shell, and
	// the launcher is its pane's first process, so tmux names the pane
	// after the agent. None when empty.
	ThenShell string
}

func (e *Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// revive is the resume command for the session the calling hook names,
// or "" for none: a one-turn run never runs again.
func (e *Env) revive(a Agent, session string) string {
	cmd, ok := ReviveCommand(a, session)
	if !ok || proc.OneShotHook(a, e.Registry.ProcessNames(), e.Run, e.server()) {
		return ""
	}
	return cmd
}

func (e *Env) logf(format string, args ...any) {
	if e.Log != nil {
		e.Log(format, args...)
	}
}

func (e *Env) debugf(format string, args ...any) {
	if e.Debug != nil {
		e.Debug(format, args...)
	}
}

// lock takes the lock, or gives up waiting after LockWait and goes on.
func (e *Env) lock(ctx context.Context) func() {
	if e.LockPath == "" {
		return func() {}
	}
	wait := e.LockWait
	if wait == 0 {
		wait = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	stopGate.RLock()
	unlock, err := lockfile.Lock(ctx, e.LockPath)
	if err != nil {
		stopGate.RUnlock()
		e.logf("going on without the lock: %v", err)
		return func() {}
	}
	return func() {
		unlock()
		stopGate.RUnlock()
	}
}

// nested reports whether the caller (a hook, a status line command)
// belongs to an agent started inside another one.
func (e *Env) nested(names []string) bool {
	if e.Nested != nil {
		return e.Nested(names, e.Run)
	}
	return proc.NestedHook(names, e.Run, e.server())
}

// ownRun reports whether the pane's run is the launcher this hook runs
// under.
func (e *Env) ownRun(l live) bool {
	return e.Run != 0 && l.run == strconv.Itoa(e.Run)
}

// remember updates the session's record, when the session is known.
func (e *Env) remember(a Agent, session string, fn func(*store.Session)) {
	if e.Store == nil || session == "" || !store.ValidName(session) {
		return
	}
	if err := e.Store.Update(a.Name(), session, fn); err != nil {
		e.logf("record %s: %v", session, err)
	}
}

// flag sets the pane's flag as owned by the agent's command, so the flag
// goes when the agent dies without saying so.
func (e *Env) flag(ctx context.Context, a Agent, s attention.State, reason string) (bool, error) {
	_, changed, err := e.Core.Set(ctx, e.Pane, attention.Flag{State: s, Reason: reason, Owner: CommandName(a)})
	return changed, err
}

// holdChanged keeps the panels' reload (Core.Changed) back until the
// function it returns runs, which then sends one for all that asked: each
// waits for a panel's answer, and the other agents' hooks for the lock.
func (e *Env) holdChanged() func(context.Context) {
	send := e.Core.Changed
	if send == nil {
		return func(context.Context) {}
	}
	asked := false
	e.Core.Changed = func(context.Context) { asked = true }
	return func(ctx context.Context) {
		e.Core.Changed = send
		if asked {
			send(ctx)
		}
	}
}

// Hook applies one hook payload of agent a to the pane. Outside tmux, for
// an agent without hooks, or for a hook of an agent nested in another, it
// does nothing.
func (e *Env) Hook(ctx context.Context, a Agent, payload []byte) error {
	var ev spec.Event
	er, replies := a.(spec.EmptyReplyer)
	replies = replies && e.Reply != nil
	if replies {
		defer func() {
			if !e.replied {
				if out := er.EmptyReply(ev); len(out) > 0 {
					e.reply(out)
				}
			}
		}()
	}
	hr, has := a.(spec.HookReader)
	if !has {
		return nil
	}
	if e.Pane == "" {
		if replies {
			// The empty reply depends on the event. With no getenv the
			// adapter asks nothing of the agent's process.
			var err error
			ev, _, err = hr.ReadHook(ctx, payload, nil)
			return err
		}
		return nil
	}
	ev, ok, err := hr.ReadHook(ctx, payload, e.getenv)
	if err != nil {
		return err
	}
	if !ok {
		e.debugf("hook %s %s %s: dropped", e.Pane, a.Name(), ev.Name)
		return nil
	}
	names := e.Registry.ProcessNames()
	self, parent := e.lineage(names)
	e.noteSession(a, ev.SessionID, self)
	if e.nested(names) {
		// A run the agent started: its watcher counts the runs again.
		e.debugf("hook %s %s %s: %s session %s, nested", e.Pane, a.Name(), ev.Name, ev.Kind, ev.SessionID)
		e.noteParent(ctx, a, ev.SessionID, parent)
		e.wake(e.Pane, wakeScan)
		return nil
	}
	e.debugf("hook %s %s %s: %s session %s%s", e.Pane, a.Name(), ev.Name, ev.Kind, ev.SessionID, by(ev.By))
	var head func() (git.Head, error)
	if readsHead(ev) {
		head = e.readAhead(ctx, ev.Cwd)
		defer func() { _, _ = head() }() // no git runs on after the hook
	}
	var procs func() proc.Tree
	if ev.Kind == spec.TurnEnd && !ev.Canceled {
		procs = sync.OnceValue(proc.ProcessTree)
		done := make(chan struct{})
		go func() {
			defer close(done)
			procs()
		}()
		defer func() { <-done }() // no /proc scan runs on after the hook
	}
	peer := e.readPeer(ctx, a, ev)
	changed := e.holdChanged()
	err = e.applyLocked(ctx, a, ev, peer, head, procs)
	changed(ctx)
	e.keepWatched(a, ev)
	return err
}

// applyLocked applies ev under the lock; peer is what readPeer read for it.
func (e *Env) applyLocked(ctx context.Context, a Agent, ev spec.Event, peer string, head func() (git.Head, error), procs func() proc.Tree) error {
	defer e.lock(ctx)()
	// Before the event: its receipt clears what send typed.
	h, err := e.readHook(ctx, a, ev)
	if err != nil {
		return err
	}
	h.head, h.procs = head, procs
	if h.liveErr == nil {
		ping, wrote, err := e.handoffEnv().WarmTurn(ctx, a, ev, h.live.keep)
		if err != nil || ping {
			return err // the agent's own: nothing of the pane changes
		}
		if wrote {
			h.live, h.liveErr = e.readLive(ctx)
		}
	}
	if err := e.apply(ctx, a, ev, h); err != nil {
		return err
	}
	if _, renames := a.(spec.SessionRenamer); renames && ev.Kind == spec.SessionStart {
		// The pane as the start left it: an undone move gives the name back.
		h.live, h.liveErr = e.readLive(ctx)
	}
	if h.liveErr == nil {
		e.syncSessionName(ctx, a, ev, h.live)
	}
	ar := h.around
	if err := e.refusePeer(a, ev, peer); err != nil {
		e.logf("hook %s: peer: %v", e.Pane, err) // the message goes through
	}
	return e.tellAround(ctx, a, ev, ar)
}

// reply prints what the calling hook tells the agent.
func (e *Env) reply(out []byte) {
	e.Reply(out)
	e.replied = true
}

// keepWatched tells the pane's watcher about an event that may change what
// it follows (a new session's transcript, a subagent's files, runs started
// during a turn), or starts a watcher when the pane has none: an agent run
// without the launcher, or one started before tmux-agent had watchers. A
// one-turn run gets none.
func (e *Env) keepWatched(a Agent, ev spec.Event) {
	word := wakePing
	switch ev.Kind {
	case spec.SessionEnd:
		return
	case spec.SessionStart, spec.SubagentStart, spec.TurnEnd, spec.Compacted:
		word = wakeScan
	case spec.Working:
		if ev.Tool != "" && !ev.ToolEnd {
			if _, ok := a.(spec.ApprovalReader); ok {
				word = wakeLook
			}
		}
	}
	if e.wake(e.Pane, word) || e.Watcher == nil {
		return
	}
	names := e.Registry.ProcessNames()
	if proc.OneShotHook(a, names, e.Run, e.server()) {
		return
	}
	if pid := proc.NearestAgentPid(os.Getppid(), names, e.server()); pid > 0 {
		e.Watcher(a, e.Pane, pid)
	}
}

// hookRead is what a hook reads before it applies its event, in one tmux
// call: the pane's live record, the live agents for an event whose hook
// tells the agent (lookAround), and the panes' owners at a session's start.
type hookRead struct {
	live    live
	liveErr error
	around  around
	owners  map[string]ownedPane // nil when not read
	head    func() (git.Head, error)
	procs   func() proc.Tree
}

// The kinds of hookRead's lines, their first field.
const (
	readAround = "A\x1f"
	readOwner  = "O\x1f"
	readLive   = "L\x1f"
)

func (e *Env) readHook(ctx context.Context, a Agent, ev spec.Event) (hookRead, error) {
	tells := e.tells(a, ev)
	var args []string
	if tells {
		args = append(args, "list-panes", "-a", "-F", readAround+aroundFormat, ";")
	}
	if ev.Kind == spec.SessionStart {
		args = append(args, "list-panes", "-a", "-F", readOwner+ownerFormat, ";")
	}
	// Last: a field of the live line can hold a newline.
	args = append(args, "display-message", "-p", "-t", e.Pane, readLive+liveFormat)
	out, err := e.Tmux.Output(ctx, args...)
	if isGone(err) {
		return hookRead{liveErr: err}, nil
	}
	if err != nil {
		return hookRead{}, err
	}
	var head, liveOut string
	if rest, ok := strings.CutPrefix(out, readLive); ok {
		liveOut = rest
	} else if before, after, ok := strings.Cut(out, "\n"+readLive); ok {
		head, liveOut = before, after
	} else {
		liveOut = out
	}
	var h hookRead
	h.live, h.liveErr = parseLive(e.Pane, strings.TrimSuffix(liveOut, "\n"))
	var around, owners []string
	for line := range strings.SplitSeq(head, "\n") {
		if rest, ok := strings.CutPrefix(line, readAround); ok {
			around = append(around, rest)
		} else if rest, ok := strings.CutPrefix(line, readOwner); ok {
			owners = append(owners, rest)
		}
	}
	if tells {
		h.around = e.aroundOf(around)
	}
	if ev.Kind == spec.SessionStart {
		h.owners, _ = parseOwners(owners)
	}
	return h, nil
}

// apply does what a neutral event means for the pane, using what the hook
// read ahead (h). The caller holds the lock.
func (e *Env) apply(ctx context.Context, a Agent, ev spec.Event, h hookRead) error {
	l, err := h.live, h.liveErr
	if err != nil {
		if isGone(err) {
			// The pane closed before its agent's last word.
			if ev.Kind == spec.SessionEnd {
				e.markEnded(a, live{pane: e.Pane}, ev.SessionID, ev.End, "")
			}
			return nil
		}
		return err
	}
	if ev.Kind == spec.SessionStart && l.starting != "" {
		// The agent is ready: the start that waits on it reads the pane
		// once this event is applied.
		defer e.signalStart(ctx, l.starting)
	}
	if e.ownRun(l) && l.oneShot == "1" {
		return e.oneShot(ctx, a, ev, l)
	}
	if l.cleared != "" && ev.By == "" && ev.SessionID != "" && ev.SessionID != l.cleared && ev.Kind != spec.SessionEnd {
		e.followSchedules(a, l.cleared, ev.SessionID)
		if err := e.paneOpts(ctx, map[string]string{optCleared: ""}); err != nil {
			return err
		}
	}
	if ev.Submitted && ev.By == "" {
		e.scheduleTaken(ctx, a, l, ev.Prompt)
	}
	switch ev.Kind {
	case spec.SessionStart:
		return e.sessionStart(ctx, a, ev, h)
	case spec.SessionEnd:
		return e.end(ctx, a, ev, l)
	case spec.Compacted:
		e.emitFor(l, events.Event{Kind: events.Compaction, Agent: a.Name(), Step: "done"})
		return e.refresh(ctx, a, ev, l, l.session, h.head)
	}
	return e.inSession(ctx, a, ev, h)
}

// sessionStart applies a session's start, and what follows it: a move's
// next step, the keep of a resumed session, and the pane's labels.
func (e *Env) sessionStart(ctx context.Context, a Agent, ev spec.Event, h hookRead) error {
	l := h.live
	if err := e.start(ctx, a, ev, l, h.owners); err != nil {
		return err
	}
	if err := e.handoffEnv().MoveStart(ctx, a, ev, l.forHandoff()); err != nil {
		return err
	}
	if err := e.handoffEnv().ArmResumed(ctx, a, ev, l.forHandoff()); err != nil {
		return err
	}
	// The pane as start left it.
	l.session, l.transcript, l.cwd = ev.SessionID, ev.Transcript, ev.Cwd
	return e.refresh(ctx, a, ev, l, ev.SessionID, h.head)
}

// inSession applies an event of a session under way: its turns, tools and
// subagents.
func (e *Env) inSession(ctx context.Context, a Agent, ev spec.Event, h hookRead) error {
	l := h.live
	if ev.Submitted && ev.By == "" && e.handoffEnv().Hold(ctx, a, ev, l.forHandoff()) {
		return nil // the session never sees it
	}
	session := l.session
	if ev.SessionID != "" && ev.SessionID != l.session {
		// A session whose start was missed, such as one already running
		// when tmux-agent was installed.
		session = ev.SessionID
		if err := e.adopt(ctx, a, ev); err != nil {
			return err
		}
	}
	var err error
	switch ev.Kind {
	case spec.Working, spec.NeedsInput:
		err = e.inTurn(ctx, a, ev, l, session)
	case spec.TurnEnd:
		if ev.By == "" {
			e.limits(a)
		}
		var stopped bool
		stopped, err = e.handoffEnv().MoveAnswer(ctx, a, ev, l.forHandoff(), session)
		if err != nil {
			return err
		}
		if stopped { // as the stop left the pane, for the refresh too
			l.move, l.armed, l.rest = "", false, true
		}
		if err = e.turnEnd(ctx, a, ev, l, session, h.procs); err == nil {
			err = e.handoffEnv().JobsCame(ctx, a, ev, l.forHandoff(), session)
		}
	case spec.SubagentStart:
		err = e.subagentStart(ctx, a, ev, l, session)
	case spec.SubagentEnd:
		err = e.subagentEnd(ctx, a, ev, l, session)
	}
	if err != nil {
		return err
	}
	return e.refresh(ctx, a, ev, l, session, h.head)
}

// inTurn applies an event of a turn that goes on or waits on the user.
func (e *Env) inTurn(ctx context.Context, a Agent, ev spec.Event, l live, session string) error {
	if l.held && ev.By == "" {
		// The agent took a turn again: what holds it now is the turn.
		if err := e.paneOpts(ctx, map[string]string{optHeld: ""}); err != nil {
			return err
		}
	}
	if err := e.handoffEnv().MoveTurn(ctx, a, ev, l.forHandoff(), session); err != nil {
		return err
	}
	if ev.Kind == spec.NeedsInput {
		return e.needsInput(ctx, a, ev, session)
	}
	return e.working(ctx, a, ev, l, session)
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// RunFromEnv reads $TMUX_AGENT_RUN: the launcher's pid, or 0.
func RunFromEnv(getenv func(string) string) int {
	n, err := strconv.Atoi(getenv("TMUX_AGENT_RUN"))
	if err != nil || n <= 1 {
		return 0
	}
	return n
}

// runEnv is the environment for the agent: the caller's, with the run set
// and a start's channel left out, which only the launcher answers.
func runEnv(pid int) []string {
	env := os.Environ()
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, "TMUX_AGENT_RUN=") && !strings.HasPrefix(kv, StartEnv+"=") {
			out = append(out, kv)
		}
	}
	return append(out, fmt.Sprintf("TMUX_AGENT_RUN=%d", pid))
}

// by names the subagent that sent an event, for the log.
func by(id string) string {
	if id == "" {
		return ""
	}
	return " by " + id
}
