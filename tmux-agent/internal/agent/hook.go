package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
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
	NotifyLeftover func(window, box string, procs []BoxProcess)
	// NotifySchedules is called when an agent ends whose conversation has
	// schedules, the one due first first.
	NotifySchedules func(scs []store.Schedule)
	// LockPath is the lock file; no locking when empty.
	LockPath string
	// LockWait bounds the wait for the lock. Past it the event goes ahead
	// unlocked: a late event is worse than a rare race.
	LockWait time.Duration
	// Nested reports whether the calling hook belongs to an agent started
	// inside another one. NestedHook when nil.
	Nested func(names []string, run int) bool
	// AgentArgs reads the arguments of the calling hook's agent process;
	// the nearest agent process above the hook when nil.
	AgentArgs func(names []string, run int) ([]string, bool)
	// OtherHooks reports whether hooks the agent started with the calling
	// one, for the same event, still run, in the hook's pane of server.
	// otherHooks when nil.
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
	// the subagents of the session that ended (ScanSubagents); none when
	// nil. The files can be large, so the hook never reads them itself.
	Fill func(a Agent, sf SessionFiles, ids []string)
	// Limits starts, in the background, the ask of agent a's limits
	// (KeepLimits); none when nil.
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
	if !ok || OneShotHook(a, e.Registry.ProcessNames(), e.Run, e.server()) {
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

// The pane options that make up a pane's live record. They go with the
// server; the store keeps a copy per session for after a restart.
const (
	optAgent      = "@agent"            // the agent running in the pane
	optSession    = "@agent_session"    // its session id
	optTranscript = "@agent_transcript" // its transcript
	optCwd        = "@agent_cwd"        // its folder
	optState      = attention.OptAgentState
	optReason     = "@agent_reason"      // the state's reason
	optWait       = "@agent_wait"        // the tool a needs-you waits on
	optWaitBy     = "@agent_wait_by"     // the subagent it waits on; unset for the agent
	optNamed      = "@agent_named"       // the window name this pane's agent gave
	optRun        = "@agent_run"         // the launcher's pid
	optOneShot    = "@agent_oneshot"     // "1" for a one-turn run
	optResume     = "@agent_resume"      // the session the run resumes
	optStarted    = "@agent_started"     // when the run started, unix seconds
	optHeld       = "@agent_held"        // the turn ended, but heldRuns, heldHooks or heldTasks still run
	optPromptGot  = "@agent_prompt_got"  // the last prompt the agent took: unix ms, then its PromptKey
	optPromptSent = "@agent_prompt_sent" // the PromptKey of the prompt that tmux-agent send types, until a receipt
	optPromptFrom = "@agent_prompt_from" // the window name of the agent that sent it
	OptName       = "@agent_name"        // the name the agent runs under, or will once it is typed
	OptNameGiven  = "@agent_name_given"  // the name the agent got: at its start, or typed in last
	optHolds      = "@agent_holds"       // "1": the window's name is this agent's
	optAsks       = attention.OptAsks
	// OptTitle is the window option that holds the title an agent gave
	// the window.
	OptTitle = "@agent_title"
	// OptRevive is the pane option tmux-revive types into the pane's shell
	// on restore.
	OptRevive = "@revive_cmd"
)

// live is a pane's live record and the facts about its window.
type live struct {
	agent, session, transcript, cwd, state, wait, waitBy, named string
	subagents, nested                                           []string
	held                                                        bool   // the turn ended, held by heldBy
	heldBy                                                      string // heldRuns, heldHooks or heldTasks
	panePid                                                     int
	run, oneShot, resume, context                               string
	window, usage                                               string // optWindow, optUsage
	model                                                       string // attention.OptModel
	contextTokens                                               string // attention.OptContextTokens
	starting                                                    string // the channel of a start that waits
	task, role                                                  string // the pane's task binding, its agent's role
	flag                                                        attention.State
	autoRename, inMode                                          bool
	windowName, title                                           string
	name, nameGiven                                             string
	move, moved                                                 string      // OptMove, OptMoved
	armed                                                       bool        // OptArmed
	handoff                                                     handoffOpts // read with the rest: a look acts on one moment
	promptSent                                                  string      // optPromptSent
	promptFrom                                                  string      // optPromptFrom
	pane                                                        string
	turnEnded                                                   time.Time // optTurnEnded, zero for none
	asks                                                        string    // optAsks
	promptsHeld                                                 int       // OptPromptHeld
	windowID                                                    string
	keep, warm                                                  string // OptKeep, attention.OptWarm
	closing                                                     bool   // attention.OptClosing
	// The flag's reason and look, as attention.Core keeps them.
	flagReason string
	flagFailed bool
	rest       bool   // optRest
	labels     string // attention.OptLabels
	jobs       string // optJobs
	box        string // attention.OptBox
	cleared    string // optCleared
}

type liveField struct {
	format string
	set    func(*live, string)
}

var liveSpec = []liveField{
	{"#{" + optAgent + "}", func(l *live, v string) { l.agent = v }},
	{"#{" + optSession + "}", func(l *live, v string) { l.session = v }},
	{"#{" + optTranscript + "}", func(l *live, v string) { l.transcript = v }},
	{"#{" + optCwd + "}", func(l *live, v string) { l.cwd = v }},
	{"#{" + optState + "}", func(l *live, v string) { l.state = v }},
	{"#{" + optWait + "}", func(l *live, v string) { l.wait = v }},
	{"#{" + optNamed + "}", func(l *live, v string) { l.named = v }},
	{"#{" + optRun + "}", func(l *live, v string) { l.run = v }},
	{"#{" + optOneShot + "}", func(l *live, v string) { l.oneShot = v }},
	{"#{" + optResume + "}", func(l *live, v string) { l.resume = v }},
	{"#{@attention}", func(l *live, v string) { l.flag = attention.State(v) }},
	{"#{automatic-rename}", func(l *live, v string) { l.autoRename = v == "1" }},
	{"#{window_name}", func(l *live, v string) { l.windowName = v }},
	{"#{" + OptTitle + "}", func(l *live, v string) { l.title = v }},
	{"#{" + optWaitBy + "}", func(l *live, v string) { l.waitBy = v }},
	{"#{" + attention.OptSubagents + "}", func(l *live, v string) { l.subagents = strings.Fields(v) }},
	{"#{" + attention.OptNested + "}", func(l *live, v string) { l.nested = strings.Fields(v) }},
	{"#{" + optHeld + "}", func(l *live, v string) { l.held, l.heldBy = v != "", v }},
	{"#{pane_pid}", func(l *live, v string) { l.panePid = atoi(v) }},
	{"#{" + attention.OptContext + "}", func(l *live, v string) { l.context = v }},
	{"#{" + OptStarting + "}", func(l *live, v string) { l.starting = v }},
	{"#{" + attention.OptTask + "}", func(l *live, v string) { l.task = v }},
	{"#{" + attention.OptRole + "}", func(l *live, v string) { l.role = v }},
	{"#{" + OptName + "}", func(l *live, v string) { l.name = v }},
	{"#{" + OptNameGiven + "}", func(l *live, v string) { l.nameGiven = v }},
	{"#{pane_in_mode}", func(l *live, v string) { l.inMode = v == "1" }},
	{"#{" + optWindow + "}", func(l *live, v string) { l.window = v }},
	{"#{" + attention.OptModel + "}", func(l *live, v string) { l.model = v }},
	{"#{" + OptMove + "}", func(l *live, v string) { l.move = v }},
	{"#{" + OptMoved + "}", func(l *live, v string) { l.moved = v }},
	{"#{" + OptArmed + "}", func(l *live, v string) { l.armed = v != "" }},
	{"#{" + optTurnEnded + "}", func(l *live, v string) {
		if ms, err := strconv.ParseInt(v, 10, 64); err == nil {
			l.turnEnded = time.UnixMilli(ms)
		}
	}},
	{"#{" + optUsage + "}", func(l *live, v string) { l.usage = v }},
	{"#{" + optPromptSent + "}", func(l *live, v string) { l.promptSent = v }},
	{"#{" + attention.OptContextTokens + "}", func(l *live, v string) { l.contextTokens = v }},
	{"#{" + optAsks + "}", func(l *live, v string) { l.asks = v }},
	{"#{" + OptPromptHeld + "}", func(l *live, v string) { l.promptsHeld = atoi(v) }},
	{"#{pane_id}", func(l *live, v string) { l.pane = v }},
	{"#{window_id}", func(l *live, v string) { l.windowID = v }},
	{"#{" + OptKeep + "}", func(l *live, v string) { l.keep = v }},
	{"#{" + attention.OptWarm + "}", func(l *live, v string) { l.warm = v }},
	{"#{" + attention.OptClosing + "}", func(l *live, v string) { l.closing = v != "" }},
	{"#{@attention_reason}", func(l *live, v string) { l.flagReason = v }},
	{"#{@attention_failed}", func(l *live, v string) { l.flagFailed = v == "1" }},
	{"#{" + optRest + "}", func(l *live, v string) { l.rest = v != "" }},
	{"#{" + attention.OptLabels + "}", func(l *live, v string) { l.labels = v }},
	{"#{" + optPromptFrom + "}", func(l *live, v string) { l.promptFrom = v }},
	{"#{" + optJobs + "}", func(l *live, v string) { l.jobs = v }},
	{"#{" + attention.OptBox + "}", func(l *live, v string) { l.box = v }},
	{"#{" + optCleared + "}", func(l *live, v string) { l.cleared = v }},
}

var liveFormat = func() string {
	parts := make([]string, 0, len(liveSpec)+1)
	for _, col := range liveSpec {
		parts = append(parts, col.format)
	}
	parts = append(parts, handoffFormat)
	return strings.Join(parts, "\x1f")
}()

// errPaneGone is a read of a pane that is gone: tmux 3.8 answers
// display-message for a missing pane with empty fields and exit 0.
var errPaneGone = errors.New("the pane is gone")

func (e *Env) readLive(ctx context.Context) (live, error) { return e.liveOf(ctx, e.Pane) }

func (e *Env) liveOf(ctx context.Context, pane string) (live, error) {
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, liveFormat)
	if err != nil {
		return live{}, err
	}
	return parseLive(pane, out)
}

// parseLive reads pane's liveFormat line.
func parseLive(pane, out string) (live, error) {
	n := len(liveSpec) + handoffFields
	f := strings.SplitN(out, "\x1f", n)
	for len(f) < n {
		f = append(f, "")
	}
	var l live
	for i, col := range liveSpec {
		col.set(&l, f[i])
	}
	if l.pane == "" {
		return live{}, fmt.Errorf("%s: %w", pane, errPaneGone)
	}
	l.handoff = parseHandoffOpts(f[len(liveSpec):])
	return l, nil
}

// paneOpts writes options of the hook's pane in one call: a value of ""
// unsets.
func (e *Env) paneOpts(ctx context.Context, opts map[string]string) error {
	return e.optsOf(ctx, e.Pane, opts)
}

// optsOf writes options of pane in one call: a value of "" unsets.
func (e *Env) optsOf(ctx context.Context, pane string, opts map[string]string) error {
	if len(opts) == 0 {
		return nil
	}
	var args []string
	for _, name := range slices.Sorted(maps.Keys(opts)) {
		if len(args) > 0 {
			args = append(args, ";")
		}
		if v := opts[name]; v == "" {
			args = append(args, "set-option", "-pu", "-t", pane, name)
		} else {
			args = append(args, "set-option", "-p", "-t", pane, name, v)
		}
	}
	_, err := e.Tmux.Run(ctx, args...)
	return err
}

// nested reports whether the caller (a hook, a status line command)
// belongs to an agent started inside another one.
func (e *Env) nested(names []string) bool {
	if e.Nested != nil {
		return e.Nested(names, e.Run)
	}
	return NestedHook(names, e.Run, e.server())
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
	var ev Event
	if er, ok := a.(EmptyReplyer); ok && e.Reply != nil {
		defer func() {
			if !e.replied {
				if out := er.EmptyReply(ev); len(out) > 0 {
					e.reply(out)
				}
			}
		}()
	}
	if e.Pane == "" {
		return nil
	}
	hr, has := a.(HookReader)
	if !has {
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
	if readsHead(ev) {
		ev.head = e.readAhead(ctx, ev.Cwd)
		defer func() { _, _ = ev.head() }() // no git runs on after the hook
	}
	if ev.Kind == TurnEnd && !ev.Canceled {
		ev.procs = sync.OnceValue(processTree)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ev.procs()
		}()
		defer func() { <-done }() // no /proc scan runs on after the hook
	}
	changed := e.holdChanged()
	err = e.applyLocked(ctx, a, ev)
	changed(ctx)
	e.keepWatched(a, ev)
	return err
}

func (e *Env) applyLocked(ctx context.Context, a Agent, ev Event) error {
	defer e.lock(ctx)()
	// Before the event: its receipt clears what send typed.
	h, err := e.readHook(ctx, a, ev)
	if err != nil {
		return err
	}
	if h.liveErr == nil {
		ping, wrote, err := e.warmTurn(ctx, a, ev, h.live.keep)
		if err != nil || ping {
			return err // the agent's own: nothing of the pane changes
		}
		if wrote {
			h.live, h.liveErr = e.readLive(ctx)
		}
	}
	if err := e.apply(ctx, a, ev, h.live, h.liveErr, h.owners); err != nil {
		return err
	}
	if _, renames := a.(SessionRenamer); renames && ev.Kind == SessionStart {
		// The pane as the start left it: an undone move gives the name back.
		h.live, h.liveErr = e.readLive(ctx)
	}
	if h.liveErr == nil {
		e.syncSessionName(ctx, a, ev, h.live)
	}
	ar := h.around
	if err := e.refusePeer(ctx, a, ev); err != nil {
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
func (e *Env) keepWatched(a Agent, ev Event) {
	word := wakePing
	switch ev.Kind {
	case SessionEnd:
		return
	case SessionStart, SubagentStart, TurnEnd, Compacted:
		word = wakeScan
	case Working:
		if ev.Tool != "" && !ev.ToolEnd {
			if _, ok := a.(ApprovalReader); ok {
				word = wakeLook
			}
		}
	}
	if e.wake(e.Pane, word) || e.Watcher == nil {
		return
	}
	names := e.Registry.ProcessNames()
	if OneShotHook(a, names, e.Run, e.server()) {
		return
	}
	if pid := nearestAgentPid(os.Getppid(), names, e.server()); pid > 0 {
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
}

// The kinds of hookRead's lines, their first field.
const (
	readAround = "A\x1f"
	readOwner  = "O\x1f"
	readLive   = "L\x1f"
)

func (e *Env) readHook(ctx context.Context, a Agent, ev Event) (hookRead, error) {
	tells := e.tells(a, ev)
	var args []string
	if tells {
		args = append(args, "list-panes", "-a", "-F", readAround+aroundFormat, ";")
	}
	if ev.Kind == SessionStart {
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
	if ev.Kind == SessionStart {
		h.owners, _ = parseOwners(owners)
	}
	return h, nil
}

// apply does what a neutral event means for the pane, read as l (or the
// error of its read), with the panes' owners when read (nil when not). The
// caller holds the lock.
func (e *Env) apply(ctx context.Context, a Agent, ev Event, l live, err error, owners map[string]ownedPane) error {
	if err != nil {
		if isGone(err) {
			// The pane closed before its agent's last word.
			if ev.Kind == SessionEnd {
				e.markEnded(a, live{pane: e.Pane}, ev.SessionID, ev.End, "")
			}
			return nil
		}
		return err
	}
	if ev.Kind == SessionStart && l.starting != "" {
		// The agent is ready: the start that waits on it reads the pane
		// once this event is applied.
		defer e.signalStart(ctx, l.starting)
	}
	if e.ownRun(l) && l.oneShot == "1" {
		return e.oneShot(ctx, a, ev, l)
	}
	if l.cleared != "" && ev.By == "" && ev.SessionID != "" && ev.SessionID != l.cleared && ev.Kind != SessionEnd {
		e.followSchedules(a, l.cleared, ev.SessionID)
		if err := e.paneOpts(ctx, map[string]string{optCleared: ""}); err != nil {
			return err
		}
	}
	if ev.Submitted && ev.By == "" {
		e.scheduleTaken(ctx, a, l, ev.Prompt)
	}
	switch ev.Kind {
	case SessionStart:
		return e.sessionStart(ctx, a, ev, l, owners)
	case SessionEnd:
		return e.end(ctx, a, ev, l)
	case Compacted:
		e.emitFor(l, events.Event{Kind: events.Compaction, Agent: a.Name(), Step: "done"})
		return e.refresh(ctx, a, ev, l, l.session)
	}
	return e.inSession(ctx, a, ev, l)
}

// sessionStart applies a session's start, and what follows it: a move's
// next step, the keep of a resumed session, and the pane's labels.
func (e *Env) sessionStart(ctx context.Context, a Agent, ev Event, l live, owners map[string]ownedPane) error {
	if err := e.start(ctx, a, ev, l, owners); err != nil {
		return err
	}
	if err := e.moveStart(ctx, a, ev, l); err != nil {
		return err
	}
	if err := e.armResumed(ctx, a, ev, l); err != nil {
		return err
	}
	// The pane as start left it.
	l.session, l.transcript, l.cwd = ev.SessionID, ev.Transcript, ev.Cwd
	return e.refresh(ctx, a, ev, l, ev.SessionID)
}

// inSession applies an event of a session under way: its turns, tools and
// subagents.
func (e *Env) inSession(ctx context.Context, a Agent, ev Event, l live) error {
	if ev.Submitted && ev.By == "" && e.hold(ctx, a, ev, l) {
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
	case Working, NeedsInput:
		err = e.inTurn(ctx, a, ev, l, session)
	case TurnEnd:
		if ev.By == "" {
			e.limits(a)
		}
		// It changes l, for the refresh too.
		if err = e.moveAnswer(ctx, a, ev, &l, session); err != nil {
			return err
		}
		if err = e.turnEnd(ctx, a, ev, l, session); err == nil {
			err = e.jobsCame(ctx, a, ev, l, session)
		}
	case SubagentStart:
		err = e.subagentStart(ctx, a, ev, l, session)
	case SubagentEnd:
		err = e.subagentEnd(ctx, a, ev, l, session)
	}
	if err != nil {
		return err
	}
	return e.refresh(ctx, a, ev, l, session)
}

// inTurn applies an event of a turn that goes on or waits on the user.
func (e *Env) inTurn(ctx context.Context, a Agent, ev Event, l live, session string) error {
	if l.held && ev.By == "" {
		// The agent took a turn again: what holds it now is the turn.
		if err := e.paneOpts(ctx, map[string]string{optHeld: ""}); err != nil {
			return err
		}
	}
	if err := e.moveTurn(ctx, a, ev, l, session); err != nil {
		return err
	}
	if ev.Kind == NeedsInput {
		return e.needsInput(ctx, a, ev, session)
	}
	return e.working(ctx, a, ev, l, session)
}

// adopt makes the event's session the pane's.
func (e *Env) adopt(ctx context.Context, a Agent, ev Event) error {
	opts := map[string]string{optAgent: a.Name(), optSession: ev.SessionID}
	if ev.Transcript != "" {
		opts[optTranscript] = ev.Transcript
	}
	if cmd := e.revive(a, ev.SessionID); cmd != "" {
		opts[OptRevive] = cmd
	}
	return e.paneOpts(ctx, opts)
}

// oneShot: a one-shot run is one turn from launch to exit, and the launcher
// flags it, so its hooks only name the session. It never runs again, so it
// leaves no resume command.
func (e *Env) oneShot(ctx context.Context, a Agent, ev Event, l live) error {
	if ev.Kind == SessionEnd {
		e.markEnded(a, l, or(ev.SessionID, l.session), ev.End, "")
		return nil
	}
	if ev.SessionID == "" || ev.SessionID == l.session {
		return nil
	}
	opts := map[string]string{optAgent: a.Name(), optSession: ev.SessionID}
	if ev.Transcript != "" {
		opts[optTranscript] = ev.Transcript
	}
	if ev.Cwd != "" {
		opts[optCwd] = ev.Cwd
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	now := e.now().Unix()
	e.remember(a, ev.SessionID, func(s *store.Session) {
		s.Transcript, s.Cwd, s.Pane = or(ev.Transcript, s.Transcript), or(ev.Cwd, s.Cwd), e.Pane
		s.OneShot = true
		if s.Started == 0 {
			s.Started = now
		}
	})
	return nil
}

// start: a new session, or one resumed. The record keeps the name the
// pane's agent gave its window, which a restore marks as such again.
func (e *Env) start(ctx context.Context, a Agent, ev Event, l live, owners map[string]ownedPane) error {
	rec := e.restoredRecord(a, ev, l)
	state, reason, err := e.startFlag(ctx, a, l, rec)
	if err != nil {
		return err
	}
	opts := clearOpts(turnOpts)
	opts[optAgent] = a.Name()
	opts[optSession] = ev.SessionID
	opts[optTranscript] = ev.Transcript
	opts[optCwd] = ev.Cwd
	opts[optState] = string(state)
	opts[optReason] = reason
	opts[optResume] = ""
	if ev.Clear {
		delete(opts, attention.OptSubagents)
	}
	opts[OptRevive] = e.revive(a, ev.SessionID)
	opts[attention.OptRole] = e.roleOf(a)
	task := l.task
	if task == "" {
		// After a restart: the pane the session resumes in is bound to
		// its task again, while the task is open.
		if t, ok := e.openTask(rec.Task); ok {
			task = t.Key()
			opts[attention.OptTask], opts[attention.OptTaskTitle] = task, t.Title
		}
	}
	all := owners
	if all == nil {
		if all, _, err = e.ownerPanes(ctx); err != nil {
			return err
		}
	}
	owner, ownerSession := startOwner(all, e.Pane, rec)
	opts[optOwnerSession] = ownerSession
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	e.emitFor(l, events.Event{Kind: events.SessionStart, Agent: a.Name(), Session: ev.SessionID, Transcript: ev.Transcript, Reason: startHow(ev)})
	now := e.now().Unix()
	e.remember(a, ev.SessionID, func(s *store.Session) {
		s.Transcript, s.Cwd, s.State, s.Reason, s.Pane = ev.Transcript, ev.Cwd, string(state), reason, e.Pane
		s.Task, s.Owner = task, owner
		if l.box != "" {
			s.Box = l.box
		}
		if s.Started == 0 {
			s.Started = now
		}
		s.Title, s.OneShot = l.named, OneShotHook(a, e.Registry.ProcessNames(), e.Run, e.server())
		s.End, s.Ended, s.Exit = "", 0, ""
	})
	if l.box != "" {
		e.recordBox(ctx, l.box, a.Name(), ev.SessionID, e.Pane, or(ev.Cwd, l.cwd))
	}
	e.ownedFollow(all, ev.SessionID, ownerSession)
	if l.jobs != "" {
		if err := e.Core.Report(ctx, e.Pane, jobsLabel(e.managedJobCount(e.Pane))); err != nil {
			return err
		}
	}
	return e.claimOwners(ctx, all)
}

// restoredRecord is the record of the session that a restore resumes (the
// launcher's --resume names it), empty for any other start and for a
// session that had exited.
func (e *Env) restoredRecord(a Agent, ev Event, l live) store.Session {
	if !ev.Resume || l.resume != ev.SessionID || e.Store == nil || !store.ValidName(ev.SessionID) {
		return store.Session{}
	}
	rec, ok, err := e.Store.Load(a.Name(), ev.SessionID)
	if err != nil {
		e.logf("record %s: %v", ev.SessionID, err)
	}
	if !ok || rec.End == string(EndExited) {
		return store.Session{}
	}
	return rec
}

// startFlag sets the pane's flag at a session's start, and returns the
// agent's state and its reason. A restored session (rec) brings back what
// it was waiting on, as information: a pending decision as "before
// restart", a turn cut mid-work as "interrupted mid-turn", an unread done
// as done. Anything else starts clean.
func (e *Env) startFlag(ctx context.Context, a Agent, l live, rec store.Session) (attention.State, string, error) {
	switch state := attention.State(rec.State); state {
	case attention.NeedsYou:
		_, err := e.flag(ctx, a, state, "before restart: "+or(rec.Reason, "waiting on you"))
		return state, rec.Reason, err
	case attention.Working:
		const reason = "interrupted mid-turn"
		_, err := e.flag(ctx, a, attention.NeedsYou, reason)
		return attention.NeedsYou, reason, err
	case attention.Done:
		_, err := e.flag(ctx, a, state, rec.Reason)
		return state, rec.Reason, err
	}
	switch {
	case l.flag == attention.NeedsYou && strings.HasPrefix(l.flagReason, OrphanPrefix):
		// The owner ended before this session started: the flag stays.
		return l.flag, l.flagReason, nil
	case l.flag == attention.Working && l.promptSent != "":
		// A prompt from `tmux-agent send` started this session (lazy
		// SessionStart): keep the working flag and @attention_wait until
		// the prompt's receipt and turn end.
		return l.flag, l.flagReason, nil
	case l.flag != attention.Idle:
		return attention.Idle, "", e.Core.Clear(ctx, e.Pane)
	}
	return attention.Idle, "", nil
}

// startOwner is the session that owns the one that starts in pane: its
// pane's owner's, else the one of the restored record, which is waiting
// too, until a pane runs it (optOwnerSession).
func startOwner(all map[string]ownedPane, pane string, rec store.Session) (owner, waiting string) {
	if me := all[pane]; me.owner != "" {
		return all[me.owner].session, ""
	}
	return rec.Owner, rec.Owner
}

// ownedFollow takes the agents this pane's agent owns to its new session,
// and puts that session in all, for claimOwners.
func (e *Env) ownedFollow(all map[string]ownedPane, session, ownerSession string) {
	for _, p := range all {
		if p.owner == e.Pane {
			e.rememberOwner(p, session)
		}
	}
	if me, ok := all[e.Pane]; ok {
		me.session, me.ownerSession = session, ownerSession
		all[e.Pane] = me
	}
}

// working: a turn or a tool started, or a tool finished. A pending decision
// stays unless the event ends it.
func (e *Env) working(ctx context.Context, a Agent, ev Event, l live, session string) error {
	if ev.Submitted && ev.By == "" && !wakes(ev, l) {
		if l.promptSent != "" && l.promptSent == PromptKey(ev.Prompt) {
			e.emitFor(l, events.Event{Kind: events.SendReceived, Agent: a.Name(), Session: session, From: l.promptFrom})
		}
		// The receipt that prompt waits for.
		if err := e.paneOpts(ctx, map[string]string{
			optPromptGot:  strconv.FormatInt(e.now().UnixMilli(), 10) + " " + PromptKey(ev.Prompt),
			optPromptSent: "",
			optPromptFrom: "",
		}); err != nil {
			return err
		}
		if label := (attention.Label{Source: PromptSource}); !attention.HasLabel(l.labels, label, e.now().Unix()) {
			if err := e.Core.Report(ctx, e.Pane, label); err != nil {
				return err
			}
		}
	}
	if ev.Subagent != nil {
		e.rememberSubagent(a, session, *ev.Subagent)
	}
	if l.flag == attention.NeedsYou && !endsWait(ev, l) {
		return nil
	}
	if ev.By != "" && l.tasksHeld() {
		// The agent's own turn is over: a subagent's work is none of its,
		// and the end of a decision one waited on gives the turn's end back.
		if l.flag != attention.NeedsYou {
			return nil
		}
		return e.turnEndAgain(ctx, a, l, session)
	}
	if l.flag == attention.Working && l.flagReason == "" && !l.flagFailed {
		return nil // as markWorking would leave it
	}
	return e.markWorking(ctx, a, session)
}

// turnEndAgain flags the end of the pane's held turn, with its asks, which
// a subagent's decision had replaced.
func (e *Env) turnEndAgain(ctx context.Context, a Agent, l live, session string) error {
	end := l.heldEnd()
	if an, ok := a.(Answerer); ok {
		if as := an.Answers(l.transcript, 1); len(as) > 0 {
			end.Answer = as[0].Text
		}
	}
	l.waitBy = ""
	l.asks = e.asksOf(ctx, a, end, l)
	return e.markTurnEnd(ctx, a, end, l, session)
}

// wakes reports whether ev is the prompt that wakes a turn held by
// background tasks or subagents at their end, which no one typed (Delivered): Claude
// Code's notice, or agy's turn again with the prompt it took last. It is
// no receipt: a prompt send typed meanwhile waits for its own.
func wakes(ev Event, l live) bool {
	return ev.Submitted && ev.Delivered && l.tasksHeld()
}

// endsWait reports whether ev ends the decision a needs-you flag waits on.
// The agent and its subagents run side by side, so only the event of the
// one that waits counts; and a tool's end counts only for the tool waited
// on, not for another tool run beside it.
func endsWait(ev Event, l live) bool {
	if ev.By != l.waitBy {
		return false
	}
	return !ev.ToolEnd || l.wait == "" || ev.Tool == l.wait
}

// markWorking flags the pane working.
func (e *Env) markWorking(ctx context.Context, a Agent, session string) error {
	changed, err := e.flag(ctx, a, attention.Working, "")
	if err != nil || !changed {
		return err
	}
	if err := e.paneOpts(ctx, map[string]string{optState: string(attention.Working), optReason: "", optWait: "", optWaitBy: "", optAsks: ""}); err != nil {
		return err
	}
	e.remember(a, session, func(s *store.Session) { s.State, s.Reason = string(attention.Working), "" })
	return nil
}

func (e *Env) needsInput(ctx context.Context, a Agent, ev Event, session string) error {
	// Before the flag, which wakes a prompt that waits: it reads them.
	if err := e.paneOpts(ctx, map[string]string{optState: string(attention.NeedsYou), optReason: ev.Reason, optWait: ev.Tool, optWaitBy: ev.By, optAsks: ""}); err != nil {
		return err
	}
	if _, err := e.flag(ctx, a, attention.NeedsYou, ev.Reason); err != nil {
		return err
	}
	e.remember(a, session, func(s *store.Session) { s.State, s.Reason = string(attention.NeedsYou), ev.Reason })
	return nil
}

// turnEnd flags done, or needs-you for the turn's asks. The pending decision
// of a subagent that still runs stays.
func (e *Env) turnEnd(ctx context.Context, a Agent, ev Event, l live, session string) error {
	if err := e.syncSubagents(ctx, a, ev, l, session); err != nil {
		return err
	}
	if encoded := formatJobs(stampJobs(ev.ActiveJobs, parseJobs(l.jobs), e.now().Unix())); encoded != l.jobs {
		if err := e.paneOpts(ctx, map[string]string{optJobs: encoded}); err != nil {
			return err
		}
	}
	nativeCount := max(len(ev.ActiveJobs), ev.Awaits)
	if label := jobsLabel(nativeCount + e.managedJobCount(e.Pane)); !attention.HasLabel(l.labels, label, e.now().Unix()) {
		if err := e.Core.Report(ctx, e.Pane, label); err != nil {
			return err
		}
	}
	l.asks = ""
	if !ev.Canceled && !e.moving(l) {
		// The handoff turn's end is no news for the user.
		l.asks = e.asksOf(ctx, a, ev, l)
	}
	if !ev.Canceled && !l.subagentWaits(ev) && e.otherHooks(a) {
		// The agent's other turn-end hooks still run (a review that
		// runs an agent of its own, say), and one can take the turn on:
		// the turn ends when the agent goes idle (wentIdle).
		if err := e.markWorking(ctx, a, session); err != nil {
			return err
		}
		return e.paneOpts(ctx, map[string]string{optHeld: heldHooks, optAsks: l.asks})
	}
	return e.markTurnEnd(ctx, a, ev, l, session)
}

// What holds a turn that ended (optHeld).
const (
	heldRuns  = "1"     // agents the turn started run on
	heldHooks = "hook"  // the agent's other turn-end hooks run on
	heldTasks = "tasks" // background tasks or subagents run on, whose end wakes the agent
)

// JobsSource is the label source of the background jobs that run in a
// pane, as its agent's last turn end counted them.
const JobsSource = "jobs"

// heldEnd is the end of a turn that something held after the agent's turn
// end: only native awaited jobs in @agent_jobs hold it (never managed jobs,
// monitors, or recurring schedules counted in the panel label).
func (l live) heldEnd() Event {
	if jobs := parseJobs(l.jobs); len(jobs) > 0 {
		n := 0
		for _, j := range jobs {
			if j.Awaits {
				n++
			}
		}
		return Event{Kind: TurnEnd, Awaits: n, ActiveJobs: jobs, Subagents: l.subagents}
	}
	return Event{Kind: TurnEnd, Subagents: l.subagents}
}

// subagentWaits reports whether the pane is needs-you for a decision of a
// subagent that still runs at the turn end ev.
func (l live) subagentWaits(ev Event) bool {
	return l.flag == attention.NeedsYou && l.waitBy != "" && slices.Contains(ev.Subagents, l.waitBy)
}

// jobsLabel is the label of n background jobs; an empty one for none.
func jobsLabel(n int) attention.Label {
	l := attention.Label{Source: JobsSource}
	if n > 0 {
		word := "jobs"
		if n == 1 {
			word = "job"
		}
		l.Text = attention.JobsGlyph + " " + strconv.Itoa(n) + " " + word
		l.Tokens = map[string]string{attention.JobsToken: strconv.Itoa(n)}
	}
	return l
}

// otherHooks reports whether hooks of agent a for the calling hook's event
// still run beside it. Only an agent that tells when it went idle can
// be held by them: nothing else would tell when they ended the turn.
func (e *Env) otherHooks(a Agent) bool {
	if id, ok := a.(Idler); !ok || id.StatusFile(0, e.getenv) == "" {
		return false
	}
	if e.OtherHooks != nil {
		return e.OtherHooks(e.Registry.ProcessNames(), e.server())
	}
	return len(otherHooks(os.Getppid(), e.Registry.ProcessNames(), e.server())) > 0
}

// dropKeptAsks drops a needs-you that waits for the turn's end, unless it
// is an orphan's: a turn that ended with an answer replaces the asks of an
// earlier one, with its own or with none.
func (e *Env) dropKeptAsks(ctx context.Context) error {
	kept, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", e.Pane, "#{"+attention.OptAfterTurn+"}")
	if err != nil || kept == "" || strings.HasPrefix(kept, OrphanPrefix) {
		return err
	}
	return e.dropAfterTurn(ctx, e.Pane)
}

// markTurnEnd sets the flag a turn end leaves.
func (e *Env) markTurnEnd(ctx context.Context, a Agent, ev Event, l live, session string) error {
	if l.subagentWaits(ev) {
		return e.paneOpts(ctx, map[string]string{optHeld: heldTasks})
	}
	var runs []proc
	if !ev.Canceled {
		runs = e.nestedRunsAt(l.panePid, ev)
	}
	if len(runs) > 0 {
		if err := e.markWorking(ctx, a, session); err != nil {
			return err
		}
		if err := e.paneOpts(ctx, map[string]string{optAsks: l.asks}); err != nil {
			return err
		}
		return e.holdFor(ctx, e.Pane, l, runs)
	}
	// A turn that background tasks or subagents hold ends for the user here,
	// as any turn does; they wake the agent with a turn of its own when they
	// end, and a send --wait waits for that one (attention.Flag.GoesOn).
	held := ""
	if !ev.Canceled && (ev.Awaits > 0 || len(ev.Subagents) > 0) {
		held = heldTasks
	}
	if l.held || len(l.nested) > 0 || held != "" {
		if err := e.paneOpts(ctx, map[string]string{optHeld: held, attention.OptNested: "", attention.OptNestedRoles: ""}); err != nil {
			return err
		}
	}
	if ev.Canceled {
		if err := e.Core.Clear(ctx, e.Pane); err != nil {
			return err
		}
		if err := e.paneOpts(ctx, clearOpts(turnStateOpts)); err != nil {
			return err
		}
		e.remember(a, session, func(s *store.Session) { s.State, s.Reason = "", "" })
		return nil
	}
	if err := e.dropKeptAsks(ctx); err != nil {
		return err
	}
	state, reason := attention.Done, "turn ended"
	if l.asks != "" {
		state, reason = attention.NeedsYou, l.asks
	}
	// The agent's own state: a question in prose leaves the agent done, so
	// a send --wait gets its answer, though the flag asks the user.
	own, ownReason := state, reason
	if l.asks != "" && asksInProse(a, ev, l) {
		own, ownReason = attention.Done, "turn ended"
	}
	// Before the flag, which wakes a prompt that waits: it reads them.
	opts := map[string]string{optState: string(own), optReason: ownReason, optWait: "", optWaitBy: "", optAsks: l.asks}
	if e.arms(a, l) {
		opts[OptArmed] = "1"
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	// The end of a move's handoff turn is no news for the user.
	_, changed, err := e.Core.Set(ctx, e.Pane, attention.Flag{State: state, Reason: reason, Owner: CommandName(a), Quiet: e.moving(l), GoesOn: held != ""})
	if err != nil || !changed && state == attention.Done {
		return err
	}
	e.remember(a, session, func(s *store.Session) { s.State, s.Reason = string(state), reason })
	return nil
}

// applyTitle names the pane's window and marks the name as an agent's.
func (e *Env) applyTitle(ctx context.Context, title string) error {
	_, err := e.Tmux.Run(ctx, append(renameWindow(e.Pane, title), ";",
		"set-option", "-w", "-t", e.Pane, OptTitle, title)...)
	return err
}

// renameWindow is the command that names target's window name as it is:
// rename-window reads a leading - as a flag, and expands # as a format.
func renameWindow(target, name string) []string {
	return []string{"rename-window", "-t", target, "--", strings.ReplaceAll(name, "#", "##")}
}

// end: the flag goes, the window name goes back to tmux if it is still the
// one this pane's agent set, and a session the user ended lets its resume
// go. A session that may have been killed keeps it: at shutdown tmux tears
// down every session before the agent hears of it. A run the launcher
// named keeps its name: its agent can go on to another session (/clear),
// and the launcher gives the window back when the run ends.
func (e *Env) end(ctx context.Context, a Agent, ev Event, l live) error {
	if err := e.dropAfterTurn(ctx, e.Pane); err != nil {
		return err
	}
	if err := e.Core.Clear(ctx, e.Pane); err != nil {
		return err
	}
	var opts map[string]string
	if ev.End == EndExited {
		// Held prompts stay: they wait for the agent, which a /clear or
		// a /resume keeps; the run's end and the sweep drop them.
		opts = clearOpts(sessionOpts)
		if told, _, _ := strings.Cut(l.window, " "); told != or(ev.SessionID, l.session) {
			delete(opts, optWindow) // a /clear's new session told it first
		}
	} else {
		opts = clearOpts(liveOpts)
	}
	if l.name == "" {
		if err := e.releaseTitle(ctx, e.Pane, l); err != nil {
			return err
		}
		opts[optNamed] = ""
	}
	if ev.Clear {
		delete(opts, attention.OptSubagents)
		opts[optCleared] = or(ev.SessionID, l.session)
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	if err := e.dropSessionLabels(ctx, e.Pane); err != nil {
		return err
	}
	e.markEnded(a, l, or(ev.SessionID, l.session), ev.End, "")
	return nil
}

// Pane option groups, composed when a turn, session or run resets.
var (
	// turnStateOpts are the pane options of the current turn's state.
	turnStateOpts = []string{optState, optReason, optWait, optWaitBy, optAsks}

	// turnWorkOpts are the pane options of work running beside the turn.
	turnWorkOpts = []string{attention.OptSubagents, attention.OptNested, attention.OptNestedRoles, optHeld, optJobs}

	// turnOpts are all pane options scoped to a turn (state and live work).
	turnOpts = slices.Concat(turnStateOpts, turnWorkOpts)

	// liveOpts are the transient runtime options cleared even when a
	// session is kept after a kill (live work and gauge).
	liveOpts = slices.Concat(turnWorkOpts, []string{attention.OptContext, attention.OptContextTokens, attention.OptModel})

	// sessionOpts are the pane options that name the pane's session; they
	// go when the session ends for good.
	sessionOpts = slices.Concat(
		[]string{optAgent, optSession, optTranscript, optCwd, OptRevive, optWindow, attention.OptRole, optTurnEnded, optCleared},
		turnStateOpts,
		liveOpts,
	)

	// runOpts are the pane options scoped to a launcher run.
	runOpts = []string{
		optRun, attention.OptBox, optOneShot, optResume, optStarted,
		optNamed, attention.OptOwner, attention.OptOwnerName,
		OptName, OptNameGiven, optHolds,
	}

	// afterTurnOpts are the pane options for a flag queued for turn end.
	afterTurnOpts = []string{attention.OptAfterTurn, attention.OptAfterTurnOwner}
)

// clearOpts returns a paneOpts map that unsets every option in groups.
func clearOpts(groups ...[]string) map[string]string {
	n := 0
	for _, g := range groups {
		n += len(g)
	}
	opts := make(map[string]string, n)
	for _, g := range groups {
		for _, o := range g {
			opts[o] = ""
		}
	}
	return opts
}

// releaseTitle gives the window of pane back to tmux when its name is
// still the title the pane's agent set.
func (e *Env) releaseTitle(ctx context.Context, pane string, l live) error {
	if l.named == "" || l.title != l.named {
		return nil
	}
	args := []string{"set-option", "-wu", "-t", pane, OptTitle}
	if l.windowName == l.named {
		args = append(args, ";", "set-option", "-w", "-t", pane, "automatic-rename", "on")
	}
	_, err := e.Tmux.Run(ctx, args...)
	return err
}

// markEnded records how a session ended, in the pane read as l. A later,
// surer word wins: the launcher's killed or exited over a hook's unknown.
// The event log has each word.
func (e *Env) markEnded(a Agent, l live, session string, end End, exit string) {
	e.emitFor(l, events.Event{Kind: events.SessionEnd, Agent: a.Name(), Session: session, Reason: strings.TrimSpace(string(end) + " " + exit)})
	now := e.now().Unix()
	e.remember(a, session, func(s *store.Session) {
		if end == EndUnknown && s.End != "" {
			return
		}
		s.End, s.Ended = string(end), now
		if exit != "" {
			s.Exit = exit
		}
	})
}

// isGone reports whether a tmux error says only that the pane is gone.
func isGone(err error) bool {
	return errors.Is(err, errPaneGone) || attention.IsGone(err)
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
