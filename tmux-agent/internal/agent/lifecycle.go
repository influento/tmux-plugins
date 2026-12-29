package agent

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// adopt makes the event's session the pane's.
func (e *Env) adopt(ctx context.Context, a Agent, ev spec.Event) error {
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
func (e *Env) oneShot(ctx context.Context, a Agent, ev spec.Event, l live) error {
	if ev.Kind == spec.SessionEnd {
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
func (e *Env) start(ctx context.Context, a Agent, ev spec.Event, l live, owners map[string]ownedPane) error {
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
		s.Title, s.OneShot = l.named, proc.OneShotHook(a, e.Registry.ProcessNames(), e.Run, e.server())
		s.End, s.Ended, s.Exit = "", 0, ""
	})
	if l.box != "" {
		e.boxEnv().Record(ctx, l.box, a.Name(), ev.SessionID, e.Pane, or(ev.Cwd, l.cwd))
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
func (e *Env) restoredRecord(a Agent, ev spec.Event, l live) store.Session {
	if !ev.Resume || l.resume != ev.SessionID || e.Store == nil || !store.ValidName(ev.SessionID) {
		return store.Session{}
	}
	rec, ok, err := e.Store.Load(a.Name(), ev.SessionID)
	if err != nil {
		e.logf("record %s: %v", ev.SessionID, err)
	}
	if !ok || rec.End == string(spec.EndExited) {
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
func (e *Env) working(ctx context.Context, a Agent, ev spec.Event, l live, session string) error {
	if ev.Submitted && ev.By == "" && !wakes(ev, l) {
		if l.promptSent != "" && l.promptSent == spec.PromptKey(ev.Prompt) {
			e.emitFor(l, events.Event{Kind: events.SendReceived, Agent: a.Name(), Session: session, From: l.promptFrom})
		}
		// The receipt that prompt waits for.
		if err := e.paneOpts(ctx, map[string]string{
			optPromptGot:  strconv.FormatInt(e.now().UnixMilli(), 10) + " " + spec.PromptKey(ev.Prompt),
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
	return e.markTurnEnd(ctx, a, end, l, session, nil)
}

// wakes reports whether ev is the prompt that wakes a turn held by
// background tasks or subagents at their end, which no one typed (Delivered): Claude
// Code's notice, or agy's turn again with the prompt it took last. It is
// no receipt: a prompt send typed meanwhile waits for its own.
func wakes(ev spec.Event, l live) bool {
	return ev.Submitted && ev.Delivered && l.tasksHeld()
}

// endsWait reports whether ev ends the decision a needs-you flag waits on.
// The agent and its subagents run side by side, so only the event of the
// one that waits counts; and a tool's end counts only for the tool waited
// on, not for another tool run beside it.
func endsWait(ev spec.Event, l live) bool {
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

func (e *Env) needsInput(ctx context.Context, a Agent, ev spec.Event, session string) error {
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
func (e *Env) turnEnd(ctx context.Context, a Agent, ev spec.Event, l live, session string, procs func() proc.Tree) error {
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
	return e.markTurnEnd(ctx, a, ev, l, session, procs)
}

// What holds a turn that ended (optHeld).
const (
	heldRuns  = "1"               // agents the turn started run on
	heldHooks = "hook"            // the agent's other turn-end hooks run on
	heldTasks = handoff.HeldTasks // background tasks or subagents run on, whose end wakes the agent
)

// JobsSource is the label source of the background jobs that run in a
// pane, as its agent's last turn end counted them.
const JobsSource = "jobs"

// heldEnd is the end of a turn that something held after the agent's turn
// end: only native awaited jobs in @agent_jobs hold it (never managed jobs,
// monitors, or recurring schedules counted in the panel label).
func (l live) heldEnd() spec.Event {
	if jobs := parseJobs(l.jobs); len(jobs) > 0 {
		n := 0
		for _, j := range jobs {
			if j.Awaits {
				n++
			}
		}
		return spec.Event{Kind: spec.TurnEnd, Awaits: n, ActiveJobs: jobs, Subagents: l.subagents}
	}
	return spec.Event{Kind: spec.TurnEnd, Subagents: l.subagents}
}

// subagentWaits reports whether the pane is needs-you for a decision of a
// subagent that still runs at the turn end ev.
func (l live) subagentWaits(ev spec.Event) bool {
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
	if id, ok := a.(spec.Idler); !ok || id.StatusFile(0, e.getenv) == "" {
		return false
	}
	if e.OtherHooks != nil {
		return e.OtherHooks(e.Registry.ProcessNames(), e.server())
	}
	return len(proc.OtherHooks(os.Getppid(), e.Registry.ProcessNames(), e.server())) > 0
}

// dropKeptAsks drops a needs-you that waits for the turn's end, unless it
// is an orphan's: a turn that ended with an answer replaces the asks of an
// earlier one, with its own or with none.
func (e *Env) dropKeptAsks(ctx context.Context) (dropped bool, err error) {
	kept, err := e.keptNotice(ctx, e.Pane)
	if err != nil || kept == "" || strings.HasPrefix(kept, OrphanPrefix) {
		return false, err
	}
	return true, e.dropAfterTurn(ctx, e.Pane)
}

// markTurnEnd sets the flag a turn end leaves.
func (e *Env) markTurnEnd(ctx context.Context, a Agent, ev spec.Event, l live, session string, procs func() proc.Tree) error {
	if l.subagentWaits(ev) {
		return e.paneOpts(ctx, map[string]string{optHeld: heldTasks})
	}
	var runs []proc.Proc
	if !ev.Canceled {
		runs = e.nestedRunsAt(l.panePid, procs)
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
	dropped, err := e.dropKeptAsks(ctx)
	if err != nil {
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
	if e.handoffEnv().Arms(a, l.forHandoff()) {
		opts[handoff.OptArmed] = "1"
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
	if dropped {
		return e.sweepOwners(ctx) // an orphan flag may have waited behind them
	}
	return nil
}

// end: the flag goes, the window name goes back to tmux if it is still the
// one this pane's agent set, and a session the user ended lets its resume
// go. A session that may have been killed keeps it: at shutdown tmux tears
// down every session before the agent hears of it. A run the launcher
// named keeps its name: its agent can go on to another session (/clear),
// and the launcher gives the window back when the run ends.
func (e *Env) end(ctx context.Context, a Agent, ev spec.Event, l live) error {
	if err := e.dropAfterTurn(ctx, e.Pane); err != nil {
		return err
	}
	if err := e.Core.Clear(ctx, e.Pane); err != nil {
		return err
	}
	var opts map[string]string
	if ev.End == spec.EndExited {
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

// markEnded records how a session ended, in the pane read as l. A later,
// surer word wins: the launcher's killed or exited over a hook's unknown.
// The event log has each word.
func (e *Env) markEnded(a Agent, l live, session string, end spec.End, exit string) {
	if session != "" {
		if c, ok := a.(spec.SessionCleaner); ok {
			c.CleanSession(session, e.getenv)
		}
	}
	e.emitFor(l, events.Event{Kind: events.SessionEnd, Agent: a.Name(), Session: session, Reason: strings.TrimSpace(string(end) + " " + exit)})
	now := e.now().Unix()
	e.remember(a, session, func(s *store.Session) {
		if end == spec.EndUnknown && s.End != "" {
			return
		}
		s.End, s.Ended = string(end), now
		if exit != "" {
			s.Exit = exit
		}
	})
}
