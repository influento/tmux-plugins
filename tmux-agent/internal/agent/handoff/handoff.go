package handoff

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/files"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Auto-handoff moves an idle session to a new one before its prompt cache
// goes cold (Handoffer), when @agent_handoff is on. A real turn end arms
// the pane (the hook, arm); the watcher, at each look, works out when the
// cache goes cold and fires @agent_handoff_lead before that (Step).
// Firing types the handoff prompt, and from then on the hook holds every
// other prompt of the session (Hold). Once the turn's end gave the answer:
//
//  1. prepare: a run of the agent that asks no model makes the new session
//     on disk, the handoff its context, and the session's scheduled jobs.
//     The old session is not touched.
//  2. check: the new session's transcript holds the handoff whole.
//  3. switch: one command typed in takes the agent's process from the old
//     session to the new one.
//
// The prompts held go to the session the pane ends up in, with the first
// prompt it takes, which the watcher types when there are any (wakeStep). A
// step that cannot go on ends the move: a skip before the prompt, a stop
// after it, with the pane in its old session, an alarm when the switch was
// typed and not seen. Nothing arms again until a real turn ends, or a
// resume (ArmResumed).

// The options that set auto-handoff up: tmux options, global or per pane.
const (
	OptHandoff        = "@agent_handoff"            // on unless OptionOff; ModeMove moves
	optHandoffLead    = "@agent_handoff_lead"       // how long before the cache goes cold it fires
	optHandoffFull    = "@agent_handoff_full"       // the context share, in percent, that hands off at the turn's end
	optHandoffMin     = "@agent_handoff_min_tokens" // the least context worth a handoff
	optHandoffPrompt  = "@agent_handoff_prompt"     // the prompt typed in; the adapter's when unset
	optHandoffTimeout = "@agent_handoff_timeout"    // how long a move may take up to the switch
)

// The defaults of the options. A prompt that comes between the fire and
// the cache's end costs the move (the old cache read cheaper than the new
// one is written); defaultLead keeps that window short, and still leaves
// a client time to leave a pane it shows.
const (
	defaultLead    = 3 * time.Minute
	defaultFull    = 90
	defaultMin     = 120_000
	defaultTimeout = 5 * time.Minute
)

// limitFull is the use of the 5-hour limit, in percent, at which no move
// fires: its turn would likely meet the limit, and the agent would go on
// with it, cold, once the limit resets.
const limitFull = 95

// Source is the label source of a move made or stopped; a stop's
// label goes after handoffLabelTTL, a move's at the new session's first
// prompt.
const (
	Source          = "handoff"
	handoffLabelTTL = time.Hour
	movedLabel      = "↻ moved"
)

const (
	// switchWait is how long a switch typed in has to take the agent to
	// the new session.
	switchWait = 30 * time.Second
	// hookGrace is how long a hook has, once the agent's own file tells
	// what it would: the new session's start, the handoff turn's end.
	hookGrace = 3 * time.Second
	// clearWait is how long the agent takes to empty its input box.
	clearWait = 300 * time.Millisecond
	// prepareTimeout bounds the run that prepares the new session.
	prepareTimeout = 30 * time.Second
	// waitLookEvery is how often what waits on the user looks again: a
	// client that leaves the pane for another window or session, or
	// detaches, sends no hook the watcher hears, nor does a mode's end.
	waitLookEvery = 10 * time.Second
)

// OptsFormat reads the options of a pane, OptsFields fields for
// ParseHandoffOpts.
var OptsFormat = strings.Join([]string{
	"#{" + OptHandoff + "}", "#{" + optHandoffLead + "}", "#{" + optHandoffTimeout + "}",
	"#{" + optHandoffFull + "}", "#{" + optHandoffMin + "}", "#{" + optHandoffPrompt + "}",
	"#{" + attention.OptHandoffAt + "}", "#{" + optWarmFor + "}", "#{" + optWarmMin + "}",
	"#{" + optWarmEvery + "}",
}, "\x1f")

const OptsFields = 10

// in asks for a look after d, or sooner when another step asks for one.
func (w *WatchState) in(d time.Duration) {
	d = max(d, time.Millisecond)
	if w.next == 0 || d < w.next {
		w.next = d
	}
}

// Step takes the pane's move on, at a look of its watcher, who holds
// the lock; with none under way, it hands on what was held, or fires.
func (e *Env) Step(ctx context.Context, w *Look, l Live) error {
	if !keepsContext(w.Agent) || w.Process <= 0 {
		return nil
	}
	h, hands := w.Agent.(spec.Handoffer)
	w.next = 0
	if hands {
		m, has := readMove(l.Move)
		w.dropRun(m, has)
		if has && m.Step != moveLost && m.Step != moveStopped {
			if !m.processLives() {
				return nil // the end of its agent ends it
			}
			if m.Step == moveSwitching {
				return e.switchingStep(ctx, w, h, l, m) // also past its deadline
			}
			if l.Session != m.Old {
				return nil // on its way to a session whose start ends it
			}
			o := l.Opts
			left := time.UnixMilli(m.Deadline).Sub(e.Now())
			switch {
			case left <= 0:
				return e.stopMove(ctx, m, "not done in "+o.timeout.String())
			case !o.On:
				return e.stopMove(ctx, m, "auto-handoff was turned off")
			}
			w.in(left)
			if m.Step == moveTyped {
				return e.typedStep(ctx, w, h, l, m)
			}
			return e.preparingStep(ctx, w, h, l, m)
		}
	}
	if l.Agent == "" {
		return nil
	}
	if k, ok := readKeep(l.Keep); ok && k.Step != keepIsDone {
		return e.keepStep(ctx, w, h, l, k)
	}
	if hands {
		if done, ok := readMove(l.Moved); ok {
			if err := e.firstTurnOver(w.Agent, l, done, false); err != nil {
				return err
			}
		}
		if waits, err := e.wakeStep(ctx, w, h, l); err != nil || waits || !l.Armed {
			return err
		}
	} else if !l.Armed {
		return nil
	}
	return e.armed(ctx, w, h, l)
}

// dropRun forgets a run that is over and whose move ended, or began again,
// meanwhile. Its session goes unless the switch to it was typed.
func (w *WatchState) dropRun(m move, has bool) {
	if w.prep == nil || !w.prep.done || (has && m.Step == movePreparing && m.New == w.prep.session) {
		return
	}
	if r, ok := readMove(w.prep.record); !ok || r.New != w.prep.session || r.Step == moveStopped {
		_ = os.Remove(w.prep.transcript) // else it stays, unused
	}
	w.prep = nil
}

func (p armedPlan) trigger() string {
	if p.full {
		return store.TriggerFull
	}
	return store.TriggerIdle
}

// armed fires the move at its time, or asks for a look then: lead before
// the cache goes cold; at once for a context at or above full. One at once
// waits until its time while a client shows the pane: the user reads the
// turn's answer there.
func (e *Env) armed(ctx context.Context, w *Look, h spec.Handoffer, l Live) error {
	o := l.Opts
	if !o.On {
		if h == nil {
			return e.disarm(ctx)
		}
		return errors.Join(e.disarm(ctx), e.coldWhy(ctx, l, coldOff))
	}
	now := e.Now()
	caps := capsOf(w.Agent)
	p := evalArmedPolicy(caps, l)
	m := move{Version: moveVersion, Agent: w.Agent.Name(), Pane: e.Pane, Old: l.Session, Trigger: p.trigger()}
	if h == nil && !p.keeps {
		return e.disarm(ctx)
	}
	skip := func(why, cold string) error {
		m.Before = e.contextOf(w.Agent, l)
		return e.skip(ctx, l, m, why, cold)
	}
	var due armedDue
	var ends bool
	var err error
	switch {
	case h != nil:
		due, ends, err = e.cacheDue(ctx, w, h, l, p.full, now, skip)
	case p.pings:
		due, ends, err = e.pingDue(ctx, w, l, now)
	}
	if err != nil || ends {
		return err
	}
	var warmFor time.Duration
	if wr, ok := w.Agent.(spec.Warmer); p.pings && ok {
		// Before the other skips: their reasons would hide that it is off.
		warmFor, err = e.warmFor(ctx, w.Agent, wr, o)
		if err != nil {
			wait := waitLookEvery
			if !due.expiry.IsZero() && now.Before(due.expiry) {
				wait = min(wait, due.expiry.Sub(now))
			}
			w.in(wait)
			return err
		}
		if warmFor <= 0 {
			return skip(whyWarmOff, coldOff)
		}
	}
	if due.cold {
		return skip("the cache is cold already", coldLate)
	}
	if p.full {
		if waits, err := e.shownWait(ctx, w, l, due.fire, now); err != nil || waits {
			return err
		}
	}
	if !e.idle(ctx, w, l) {
		return nil // its other turn-end hooks run; its status file looks again
	}
	if why, _ := e.hindrance(w, h, l, p.keeps); why != "" {
		return skip(why, coldBusy)
	}
	if used, ok := fiveHour(l.Usage, now); ok && used >= limitFull {
		return skip(fmt.Sprintf("the 5-hour limit is at %g%%", used), coldLimit)
	}
	m.Before = e.contextOf(w.Agent, l)
	floor := o.min
	if p.pings {
		floor = o.warmMin
	}
	if _, ok := w.Agent.(spec.ContextGauge); ok && m.Before < max(floor, 1) {
		return skip(fmt.Sprintf("context %d under %d tokens", m.Before, floor), fmt.Sprintf("under %dk", floor/1000))
	}
	why, word, err := e.keepOrMove(ctx, w, h, l, m, warmFor)
	if err != nil || why == "" {
		return err
	}
	wait, err := e.retryIn(ctx, w, why, p.pings, now)
	if err != nil {
		return err
	}
	if wait > 0 && now.Add(wait).Before(due.expiry) {
		e.Debugf("handoff %s: waits: %s", e.Pane, why)
		w.in(wait)
		return nil
	}
	return skip(why, word)
}

// cacheDue reads when the cache of the agent's last call goes cold, and
// shows the time to the move. ends tells that the look is over: the call is
// not written yet, the cache is a short one (a skip), or the time has not
// come.
func (e *Env) cacheDue(ctx context.Context, w *Look, h spec.CacheReader, l Live, full bool, now time.Time, skip func(why, cold string) error) (due armedDue, ends bool, err error) {
	// Asked before what the call tells is read: it can be written meanwhile.
	if !h.LastCallWritten(l.Transcript, l.TurnEnded) {
		return due, true, nil // its write looks again
	}
	_, expiry, short, ok := h.CacheExpiry(l.Transcript)
	if !ok {
		return due, true, nil
	}
	if short {
		return due, true, skip("the cache lasts 5 minutes", coldShort)
	}
	look := evalCacheDue(capsOf(w.Agent), l.Opts, full, expiry, now)
	if look.due.cold {
		return look.due, false, nil
	}
	if look.at != l.Opts.at {
		if err := e.paneOpts(ctx, map[string]string{attention.OptHandoffAt: look.at}); err != nil {
			return look.due, true, err
		}
		e.Host.Changed(ctx)
	}
	if look.wait > 0 {
		w.in(look.wait)
		return look.due, true, nil
	}
	return look.due, false, nil
}

// pingDue is cacheDue for an agent that tells no cache's expiry: its next
// ping is warmEvery after its last real turn or ping. With neither, the
// pane disarms.
func (e *Env) pingDue(ctx context.Context, w *Look, l Live, now time.Time) (due armedDue, ends bool, err error) {
	base := warmBase(l)
	if base.IsZero() {
		return due, true, e.disarm(ctx)
	}
	due, wait := evalPingDue(base, l.Opts.warmEvery, now)
	if wait > 0 {
		w.in(wait)
		return due, true, nil
	}
	return due, false, nil
}

// shownWait asks for a look later while a client shows the pane of a full
// context whose time, fire, has not come.
func (e *Env) shownWait(ctx context.Context, w *Look, l Live, fire, now time.Time) (waits bool, err error) {
	if !fire.IsZero() && !now.Before(fire) {
		return false, nil
	}
	shown, err := e.shown(ctx, l.WindowID)
	if err != nil || !shown {
		return false, err
	}
	e.Debugf("handoff %s: waits: a client shows the pane", e.Pane)
	wait := waitLookEvery
	if !fire.IsZero() {
		wait = min(wait, fire.Sub(now))
	}
	w.in(wait)
	return true, nil
}

// retryIn is how long until a look tries again what why keeps off for a
// moment only; 0 for what does not pass (evalRetryDelay).
func (e *Env) retryIn(ctx context.Context, w *Look, why string, pings bool, now time.Time) (time.Duration, error) {
	draft := false
	if why == WhyReady {
		var err error
		if draft, err = e.Host.HoldsDraft(ctx, e.Pane, w.Agent); err != nil {
			return 0, err
		}
	}
	return evalRetryDelay(why, pings, draft, now.Sub(w.ProcessAt)), nil
}

// skip ends the wait for the time of m, which does not begin, and logs why;
// the session shows cold once its cache went cold.
func (e *Env) skip(ctx context.Context, l Live, m move, why, cold string) error {
	err := errors.Join(e.disarm(ctx), e.coldWhy(ctx, l, cold)) // first: who reads the log finds the pane disarmed
	e.Logf("handoff %s: skipped: %s", e.Pane, why)
	e.logEnd(m, store.HandoffSkipped, why)
	return err
}

// fire starts the move m: its record is there before the prompt is, so that
// the hook holds what comes from then on. why is why none started.
func (e *Env) fire(ctx context.Context, w *Look, h spec.HandoffTurner, l Live, o Opts, m move) (why string, err error) {
	p, err := proc.ReadProc(w.Process)
	if err != nil {
		return "the agent is gone", nil
	}
	now := e.Now()
	m.Step, m.Deadline = moveTyped, now.Add(o.timeout).UnixMilli()
	m.Pid, m.Start = w.Process, p.Start
	m.OldTranscript, m.Cwd = l.Transcript, l.Cwd
	m.Prompt, m.Typed = cmp.Or(o.prompt, h.HandoffPrompt()), now.UnixMilli()
	path := e.movePath(m)
	record := func() error {
		if old, ok := readMove(path); ok {
			old.dropPrepared() // a move that a crash cut short
		}
		return e.saveMove(m)
	}
	why, err = e.typeIn(ctx, w, l, m.Prompt, record, append(attention.KeepUnreadArgs(e.Pane), ";",
		"set-option", "-p", "-t", e.Pane, OptMove, path, ";",
		"set-option", "-pu", "-t", e.Pane, OptArmed, ";",
		"set-option", "-pu", "-t", e.Pane, attention.OptHandoffAt)...)
	if err != nil || why != "" {
		return why, err
	}
	e.Logf("handoff %s: typed %q (session %s, context %s%%)", e.Pane, m.Prompt, l.Session, l.Context)
	e.Host.Changed(ctx)
	w.idleAt = time.Time{}
	w.in(o.timeout)
	return "", nil
}

// idle reports whether the agent says that it idles. The flag can tell a
// turn's end too early: a turn-end hook the agent started last is not there
// yet when ours looks for it, and it can take the turn on.
func (e *Env) idle(ctx context.Context, w *Look, l Live) bool {
	id, ok := w.Agent.(spec.Idler)
	if !ok || id.StatusFile(w.Process, e.Getenv) == "" {
		return true
	}
	_, idle := id.IdleSince(ctx, w.Process, l.Session, e.Getenv)
	return idle
}

// hindrance is why the pane's agent may not move now, "" for nothing; the
// same at the start of a move and at its switch (evalHindrance). passes
// tells what ends by itself.
func (e *Env) hindrance(w *Look, h spec.HandoffTurner, l Live, stays bool) (why string, passes bool) {
	if why, passes = evalHindrance(l, stays); why != "" {
		return why, passes
	}
	if !stays && h != nil && h.BackgroundWork(w.Process, l.Session, e.Getenv) {
		return "a background shell runs", false
	}
	return "", false
}

// shown reports whether a client shows the pane, in window: the pane is in
// the window the client shows, and no other pane of that window is zoomed. Any
// attached client counts, focused or not: one on another screen shows the
// pane too.
func (e *Env) shown(ctx context.Context, window string) (bool, error) {
	out, err := e.Tmux.Output(ctx, "list-clients", "-F", "#{window_id}\x1f#{window_zoomed_flag}\x1f#{pane_id}")
	if err != nil {
		return false, err
	}
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.Split(l, "\x1f")
		if len(f) == 3 && f[0] == window && (f[1] != "1" || f[2] == e.Pane) {
			return true, nil
		}
	}
	return false, nil
}

// typedStep waits for the handoff turn's answer, then has the new session
// prepared.
func (e *Env) typedStep(ctx context.Context, w *Look, h spec.Handoffer, l Live, m move) error {
	if m.Answered == 0 {
		return e.turnOver(ctx, w, h, l, m)
	}
	w.idleAt = time.Time{}
	if w.prep != nil {
		return nil // an earlier run, not over yet: its end looks again
	}
	if why, passes := e.hindrance(w, h, l, false); passes {
		return nil // its end looks again
	} else if why != "" {
		return e.stopMove(ctx, m, why)
	}
	if h.Joined(m.OldTranscript, time.UnixMilli(m.Typed)) {
		return e.stopMove(ctx, m, "a message got past the hold")
	}
	jobs, wait := jobsToMove(m.Jobs, time.UnixMilli(m.Answered), e.Now())
	if wait > 0 {
		w.in(wait)
		return nil
	}
	m.Jobs = jobs
	body, err := handoffBlock(m.Answer)
	if err != nil {
		return e.stopMove(ctx, m, err.Error())
	}
	dir := w.Dir
	if !h.SameProject(m.OldTranscript, dir) {
		dir = l.Cwd // in a worktree the agent made
	}
	if dir == "" || !h.SameProject(m.OldTranscript, dir) {
		return e.stopMove(ctx, m, "the session's project folder is not known")
	}
	if m.Text, body, err = e.saveHandoff(h, m, body); err != nil {
		e.Logf("handoff %s: save: %v", e.Pane, err)
		return e.stopMove(ctx, m, "the handoff could not be saved")
	}
	m.Step, m.New = movePreparing, spec.NewUUID()
	m.NewTranscript = h.TranscriptOf(m.OldTranscript, m.New)
	if err := e.saveMove(m); err != nil {
		return err
	}
	prep := filepath.Join(e.dirOf(m.Old), prepareDir)
	if err := files.PrivateDir(prep); err != nil {
		return err
	}
	w.runPrep(ctx, h, m, e.movePath(m), spec.Preparation{
		Session: m.New, Transcript: m.NewTranscript, Text: m.Text, Handoff: body, Name: l.NameGiven, Dir: dir, Files: prep,
		Env: e.PrepEnv(),
	})
	return nil
}

// turnOver stops a move whose handoff turn is over with no end: the user
// cut it short, or the usage limit did.
func (e *Env) turnOver(ctx context.Context, w *Look, h spec.HandoffTurner, l Live, m move) error {
	id, ok := w.Agent.(spec.Idler)
	if !ok || m.PromptID == "" {
		return nil
	}
	since, idle := id.IdleSince(ctx, w.Process, l.Session, e.Getenv)
	plan := evalTurnOver(idle && since.UnixMilli() > m.Typed, w.idleAt, e.Now())
	w.idleAt = plan.idleAt
	if plan.wait > 0 {
		w.in(plan.wait)
	}
	if !plan.over {
		return nil
	}
	if h.UsageLimited(m.OldTranscript, time.UnixMilli(m.Typed)) {
		return e.stopMove(ctx, m, "the usage limit was reached")
	}
	return e.stopMove(ctx, m, "the handoff turn was cut short")
}

// PrepRun is a run that prepares a session, in the background: the watcher
// follows its pane meanwhile.
type PrepRun struct {
	session, transcript string
	record              string // of its move
	done                bool   // read by the watcher alone
	err                 error
	cancel              context.CancelFunc
	over                chan struct{}
}

// Done marks a run that the watcher took from WatchState.Prepared.
func (r *PrepRun) Done() { r.done = true }

func (w *WatchState) runPrep(ctx context.Context, h spec.SessionPreparer, m move, record string, p spec.Preparation) {
	ctx, cancel := context.WithTimeout(ctx, prepareTimeout)
	run := &PrepRun{session: m.New, transcript: m.NewTranscript, record: record, cancel: cancel, over: make(chan struct{})}
	w.prep = run
	go func() {
		defer close(run.over)
		defer cancel()
		if run.err = h.Prepare(ctx, p); run.err == nil {
			if err := h.CarryJobs(m.OldTranscript, m.NewTranscript, m.Jobs, nil); err != nil {
				run.err = &jobsError{err}
			}
		}
		w.prepared <- run // one run at a time: there is room
	}()
}

// jobsError is a prepared session that cannot take the jobs.
type jobsError struct{ err error }

func (e *jobsError) Error() string { return e.err.Error() }
func (e *jobsError) Unwrap() error { return e.err }

// EndPrep ends the run under way and waits for it, so that nothing writes
// its transcript after it is dropped.
func (w *WatchState) EndPrep() {
	if w.prep != nil {
		w.prep.cancel()
		<-w.prep.over
	}
}

// preparingStep checks the session prepared and, once the old one's input
// box is free, types the switch.
func (e *Env) preparingStep(ctx context.Context, w *Look, h spec.Handoffer, l Live, m move) error {
	switch {
	case w.prep == nil || w.prep.session != m.New:
		// The watcher that ran it is gone: again, under another id.
		return e.prepareAgain(w, m)
	case !w.prep.done:
		return nil
	}
	if err := w.prep.err; err != nil {
		e.Logf("handoff %s: prepare: %v", e.Pane, err)
		if jobs, ok := errors.AsType[*jobsError](err); ok {
			return e.stopMove(ctx, m, "a scheduled job cannot move: "+jobs.Error())
		}
		return e.stopMove(ctx, m, "the new session could not be prepared")
	}
	if !h.Prepared(m.NewTranscript, m.Text) {
		return e.stopMove(ctx, m, "the new session does not hold the handoff")
	}
	if why, passes := e.hindrance(w, h, l, false); passes {
		return nil // its end looks again
	} else if why != "" {
		return e.stopMove(ctx, m, why)
	}
	if !e.idle(ctx, w, l) {
		return nil // its status file looks again
	}
	if slices.ContainsFunc(m.Jobs, func(j spec.Job) bool { return jobCame(j, time.UnixMilli(m.Answered), e.Now()) }) {
		return e.prepareAgain(w, m) // without it, once it came
	}
	if cleared, err := e.clearLeft(ctx, w, h, l, readHeld(e.dirOf(m.Old))); err != nil || cleared {
		return err
	}
	before := func() error {
		m.Step, m.Deadline = moveSwitching, e.Now().Add(switchWait).UnixMilli()
		return e.saveMove(m)
	}
	text := h.ResumeInput(m.New)
	why, err := e.typeIn(ctx, w, l, text, before)
	if err != nil {
		return err
	}
	if why != "" {
		e.Debugf("handoff %s: the switch waits: %s", e.Pane, why)
		w.in(PauseRetry)
		return nil
	}
	e.Logf("handoff %s: prepared %s; typed %q", e.Pane, m.New, text)
	e.Host.Changed(ctx)
	w.arrivedAt = time.Time{}
	w.in(hookGrace)
	return nil
}

// prepareAgain drops the session made and has the next look make another.
func (e *Env) prepareAgain(w *Look, m move) error {
	m.dropPrepared()
	m.Step, m.New, m.NewTranscript = moveTyped, "", ""
	w.in(time.Millisecond)
	return e.saveMove(m)
}

// clearLeft empties the input box of a prompt of hs, all held, that the
// agent put back there, and of nothing else: a session is given it.
func (e *Env) clearLeft(ctx context.Context, w *Look, h spec.InputClearer, l Live, hs []held) (cleared bool, err error) {
	if len(hs) == 0 || l.InMode {
		return false, nil
	}
	screen, err := e.Host.Screen(ctx, e.Pane)
	if err != nil {
		return false, err
	}
	left := slices.ContainsFunc(hs, func(p held) bool { return p.From == FromUser && h.InputHolds(screen, p.Prompt) })
	if !left {
		return false, nil
	}
	if typing, err := e.Host.Typing(ctx, e.Pane); err != nil || typing {
		w.in(PauseRetry)
		return true, err
	}
	w.in(clearWait)
	args := append([]string{"send-keys", "-t", e.Pane}, h.ClearInput(screen)...)
	_, err = e.Tmux.Run(ctx, args...)
	return true, err
}

// switchingStep follows a switch typed in by the session the agent's
// process says it is in, which no hook has to tell: the new one, and the
// watcher does what a start hook that failed did not; the old one, until
// the wait is over; another one, and the user went there.
func (e *Env) switchingStep(ctx context.Context, w *Look, h spec.SessionTeller, l Live, m move) error {
	now, ok := h.SessionOf(w.Process, e.Getenv)
	plan := evalSwitching(m, now, ok, l.Session, w.arrivedAt, e.Now())
	w.arrivedAt = plan.arrivedAt
	switch plan.act {
	case switchArrived:
		return e.arrived(ctx, w.Agent, m)
	case switchWaits:
		w.in(plan.wait)
		return nil
	case switchUnheard:
		e.Logf("handoff %s: no start hook of %s: the watcher starts it", e.Pane, m.New)
		if err := w.Start(ctx, spec.Event{Kind: spec.SessionStart, Resume: true, SessionID: m.New, Transcript: m.NewTranscript, Cwd: m.Cwd}); err != nil {
			return err
		}
		return e.arrived(ctx, w.Agent, m)
	case switchElsewhere:
		// Its start hook ends the move; this is for one that failed.
		e.takeHeld(m.Old, now)
		return e.stopMove(ctx, m, whyChanged)
	}
	return e.loseMove(ctx, w.Agent, m, "the switch did not happen")
}

// What a saved handoff's folder holds beside the copies: the handoff, and a
// folder for the files of the run that prepares the new session.
const (
	handoffFile = "handoff.md"
	prepareDir  = "prepare"
)

// saveHandoff writes the block, its paths in the session's own folder
// rewritten to copies kept beside it, what was not kept, and the jobs that
// move; it returns the text for the new session. The file starts with a header, one
// "key: value" line each, and a blank line.
func (e *Env) saveHandoff(h spec.HandoffSaver, m move, body string) (text, shown string, err error) {
	dir := e.dirOf(m.Old)
	if err := files.PrivateDir(dir); err != nil {
		return "", "", err
	}
	var total int64
	used := map[string]bool{handoffFile: true, moveFile: true, heldFile: true, deliveringFile: true, deliveredFile: true, missedFile: true, prepareDir: true}
	body = h.SpellPaths(body)
	own := h.ScratchFiles(body, m.OldTranscript)
	drafts := planDraftCopies(h.ScratchPaths(body), own)
	for i := range drafts {
		d := &drafts[i]
		if d.notKept != "" {
			continue
		}
		name := draftName(d.src, used)
		size, err := copyDraft(d.src, filepath.Join(dir, name), copyTotalMax-total)
		if err != nil {
			e.Logf("handoff %s: not copied: %s: %v", e.Pane, d.src, err)
			d.notKept = withoutPath(err).Error()
			continue
		}
		used[name], total = true, total+size
		d.dst = filepath.Join(dir, name)
	}
	path := filepath.Join(dir, handoffFile)
	file, text, shown := formatHandoffDoc(handoffDoc{
		move: m, pane: e.Pane, at: e.Now(), body: body, drafts: drafts,
		path: path, hint: h.SessionHint(), textMax: h.ContextMax(),
	})
	return text, shown, files.Write(path, []byte(file))
}

// Undo leaves the pane's session for the one its last move left,
// typed into the agent's input box while it idles there. The jobs go back
// with it, as they are now.
func (e *Env) Undo(ctx context.Context, a spec.Agent) error {
	h, ok := a.(spec.Handoffer)
	if !ok {
		return fmt.Errorf("%s cannot go back to a session in its own process", a.Name())
	}
	defer e.Host.Lock(ctx)()
	l, err := e.Host.Live(ctx, e.Pane)
	if err != nil {
		return err
	}
	m, ok := readMove(l.Moved)
	switch {
	case !ok || l.Session != m.New:
		return errors.New("no handoff to undo in this pane")
	case MovingAt(l.Move, e.Now()):
		return errors.New("the pane is moving to a new session")
	}
	pid, err := e.Host.AgentPid(l)
	if err != nil {
		return err
	}
	back := func() error {
		jobs := m.Jobs
		if m.JobsAfter {
			jobs = m.NewJobs
		}
		return h.CarryJobs(m.NewTranscript, m.OldTranscript, jobs, undoEndedJobs(m.Jobs, jobs))
	}
	why, err := e.typeIn(ctx, &Look{Agent: a, Process: pid}, l, h.ResumeInput(m.Old), back)
	if err != nil {
		return err
	}
	if why != "" {
		return errors.New(why)
	}
	e.Logf("handoff %s: undo typed: back to %s", e.Pane, m.Old)
	return nil
}
