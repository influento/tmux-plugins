package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Auto-handoff moves an idle session to a new one before its prompt cache
// goes cold (Handoffer), when @agent_handoff is on. A real turn end arms
// the pane (the hook, arm); the watcher, at each look, works out when the
// cache goes cold and fires @agent_handoff_lead before that (moveStep).
// Firing types the handoff prompt, and from then on the hook holds every
// other prompt of the session (hold). Once the turn's end gave the answer:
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
// resume (armResumed).

// The options that set auto-handoff up: tmux options, global or per pane.
const (
	OptHandoff        = "@agent_handoff"            // on unless optionOff; HandoffMove moves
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

// HandoffSource is the label source of a move made or stopped; a stop's
// label goes after handoffLabelTTL, a move's at the new session's first
// prompt.
const (
	HandoffSource   = "handoff"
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

// The lines a handoff block starts and ends with.
const (
	blockStart = "~~~handoff"
	blockEnd   = "~~~"
)

// What frames a handoff in the new session.
const (
	deliveryIntro = "Handoff from the previous session of this pane:\n\n"
	tooLong       = "It is too long to show here. Read all of %s before anything else."
	notKeptHead   = "## Not kept\n\nThese paths are named above, but no copy of them was made. Each is, if at all, only where it says here:"
	jobsHead      = "## Scheduled jobs\n\nThese jobs of the previous session moved with you, under the same ids:"
)

// handoffOpts are the user's options, for the pane.
type handoffOpts struct {
	on            bool
	mode          string // the value of OptHandoff
	lead, timeout time.Duration
	// warmFor is @agent_warm_for when warmForSet; warmEvery the time
	// between the pings of an agent that tells no cache's expiry.
	warmFor, warmEvery time.Duration
	warmForSet         bool
	full               int
	min, warmMin       int64
	prompt             string
	at                 string // attention.OptHandoffAt
}

var handoffFormat = strings.Join([]string{
	"#{" + OptHandoff + "}", "#{" + optHandoffLead + "}", "#{" + optHandoffTimeout + "}",
	"#{" + optHandoffFull + "}", "#{" + optHandoffMin + "}", "#{" + optHandoffPrompt + "}",
	"#{" + attention.OptHandoffAt + "}", "#{" + optWarmFor + "}", "#{" + optWarmMin + "}",
	"#{" + optWarmEvery + "}",
}, "\x1f")

const handoffFields = 10

// parseHandoffOpts reads the fields of handoffFormat.
func parseHandoffOpts(f []string) handoffOpts {
	o := handoffOpts{
		on: f[0] != optionOff, mode: f[0], lead: duration(f[1], defaultLead), timeout: duration(f[2], defaultTimeout),
		full: defaultFull, min: defaultMin, warmMin: defaultWarmMin, prompt: f[5], at: f[6],
		warmEvery: duration(f[9], defaultWarmEvery),
	}
	o.warmFor, o.warmForSet = warmForOf(f[7])
	if n, err := strconv.Atoi(f[3]); err == nil && n > 0 {
		o.full = n
	}
	if n, err := strconv.ParseInt(f[4], 10, 64); err == nil && n >= 0 {
		o.min = n
	}
	if n, err := strconv.ParseInt(f[8], 10, 64); err == nil && n >= 0 {
		o.warmMin = n
	}
	return o
}

// duration reads an option's duration (10m, 90s); def when unset or
// unreadable.
func duration(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

// in asks for a look after d, or sooner when another step asks for one.
func (w *watchState) in(d time.Duration) {
	d = max(d, time.Millisecond)
	if w.next == 0 || d < w.next {
		w.next = d
	}
}

// moveStep takes the pane's move on, at a look of its watcher, who holds
// the lock; with none under way, it hands on what was held, or fires.
func (e *Env) moveStep(ctx context.Context, w *watchState, l live) error {
	if !keepsContext(w.a) || w.process <= 0 {
		return nil
	}
	h, hands := w.a.(spec.Handoffer)
	w.next = 0
	if hands {
		m, has := readMove(l.move)
		w.dropRun(m, has)
		if has && m.Step != moveLost && m.Step != moveStopped {
			if !m.processLives() {
				return nil // the end of its agent ends it
			}
			if m.Step == moveSwitching {
				return e.switchingStep(ctx, w, h, l, m) // also past its deadline
			}
			if l.session != m.Old {
				return nil // on its way to a session whose start ends it
			}
			o := l.handoff
			left := time.UnixMilli(m.Deadline).Sub(e.now())
			switch {
			case left <= 0:
				return e.stopMove(ctx, m, "not done in "+o.timeout.String())
			case !o.on:
				return e.stopMove(ctx, m, "auto-handoff was turned off")
			}
			w.in(left)
			if m.Step == moveTyped {
				return e.typedStep(ctx, w, h, l, m)
			}
			return e.preparingStep(ctx, w, h, l, m)
		}
	}
	if l.agent == "" {
		return nil
	}
	if k, ok := readKeep(l.keep); ok && k.Step != keepIsDone {
		return e.keepStep(ctx, w, h, l, k)
	}
	if hands {
		if done, ok := readMove(l.moved); ok {
			if err := e.firstTurnOver(w.a, l, done, false); err != nil {
				return err
			}
		}
		if waits, err := e.wakeStep(ctx, w, h, l); err != nil || waits || !l.armed {
			return err
		}
	} else if !l.armed {
		return nil
	}
	return e.armed(ctx, w, h, l)
}

// dropRun forgets a run that is over and whose move ended, or began again,
// meanwhile. Its session goes unless the switch to it was typed.
func (w *watchState) dropRun(m move, has bool) {
	if w.prep == nil || !w.prep.done || (has && m.Step == movePreparing && m.New == w.prep.session) {
		return
	}
	if r, ok := readMove(w.prep.record); !ok || r.New != w.prep.session || r.Step == moveStopped {
		_ = os.Remove(w.prep.transcript) // else it stays, unused
	}
	w.prep = nil
}

// armedPlan is what an armed pane's time brings.
type armedPlan struct {
	full  bool // the context is at or above full: at once, a move or a compaction
	pings bool // a ping keeps the idle session's cache warm
	keeps bool // the session stays: a ping or a compaction, no move
}

// planArmed tells what the time of the armed pane l of agent a brings.
func planArmed(a Agent, l live) armedPlan {
	o := l.handoff
	var p armedPlan
	if share, err := strconv.Atoi(l.context); err == nil && share >= o.full {
		p.full = true
	}
	if k, ok := readKeep(l.keep); ok && k.Kind == keepCompact && k.Step == keepIsDone && k.Typed >= l.turnEnded.UnixMilli() {
		p.full = false // compacted since the turn ended: the share read before it can be still the old one
	}
	_, warms := a.(spec.Warmer)
	_, compacts := a.(spec.Compactor)
	p.pings = warms && !p.full && o.mode != HandoffMove
	p.keeps = o.mode != HandoffMove && ((p.full && compacts) || (!p.full && warms))
	return p
}

func (p armedPlan) trigger() string {
	if p.full {
		return store.TriggerFull
	}
	return store.TriggerIdle
}

// armedDue is when an armed pane's time comes.
type armedDue struct {
	fire   time.Time // when a move fires; zero when no cache's expiry tells it
	expiry time.Time // when the cache goes cold; zero when nothing tells it
	cold   bool      // the cache went cold
}

// armed fires the move at its time, or asks for a look then: lead before
// the cache goes cold; at once for a context at or above full. One at once
// waits until its time while a client shows the pane: the user reads the
// turn's answer there.
func (e *Env) armed(ctx context.Context, w *watchState, h spec.Handoffer, l live) error {
	o := l.handoff
	if !o.on {
		if h == nil {
			return e.disarm(ctx)
		}
		return errors.Join(e.disarm(ctx), e.coldWhy(ctx, l, coldOff))
	}
	now := e.now()
	p := planArmed(w.a, l)
	m := move{Version: moveVersion, Agent: w.a.Name(), Pane: e.Pane, Old: l.session, Trigger: p.trigger()}
	if h == nil && !p.keeps {
		return e.disarm(ctx)
	}
	skip := func(why, cold string) error {
		m.Before = e.contextOf(w.a, l)
		return e.skip(ctx, l, m, why, cold)
	}
	var due armedDue
	var ends bool
	var err error
	switch {
	case h != nil:
		due, ends, err = e.cacheDue(ctx, w, h, l, p, now, skip)
	case p.pings:
		due, ends, err = e.pingDue(ctx, w, l, now)
	}
	if err != nil || ends {
		return err
	}
	var warmFor time.Duration
	if wr, ok := w.a.(spec.Warmer); p.pings && ok {
		// Before the other skips: their reasons would hide that it is off.
		warmFor, err = e.warmFor(ctx, w.a, wr, o)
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
	if used, ok := l.fiveHour(now); ok && used >= limitFull {
		return skip(fmt.Sprintf("the 5-hour limit is at %g%%", used), coldLimit)
	}
	m.Before = e.contextOf(w.a, l)
	floor := o.min
	if p.pings {
		floor = o.warmMin
	}
	if _, ok := w.a.(spec.ContextGauge); ok && m.Before < max(floor, 1) {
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
		e.debugf("handoff %s: waits: %s", e.Pane, why)
		w.in(wait)
		return nil
	}
	return skip(why, word)
}

// cacheDue reads when the cache of the agent's last call goes cold, and
// shows the time to the move. ends tells that the look is over: the call is
// not written yet, the cache is a short one (a skip), or the time has not
// come.
func (e *Env) cacheDue(ctx context.Context, w *watchState, h spec.CacheReader, l live, p armedPlan, now time.Time, skip func(why, cold string) error) (due armedDue, ends bool, err error) {
	o := l.handoff
	// Asked before what the call tells is read: it can be written meanwhile.
	if !h.LastCallWritten(l.transcript, l.turnEnded) {
		return due, true, nil // its write looks again
	}
	_, expiry, short, ok := h.CacheExpiry(l.transcript)
	if !ok {
		return due, true, nil
	}
	if short {
		return due, true, skip("the cache lasts 5 minutes", coldShort)
	}
	due = armedDue{fire: expiry.Add(-o.lead), expiry: expiry, cold: !now.Before(expiry)}
	if due.cold {
		return due, false, nil
	}
	at := strconv.FormatInt(due.fire.Unix(), 10)
	if _, warms := w.a.(spec.Warmer); warms && o.mode != HandoffMove {
		at = "" // the panel shows the time to a move, not to a ping
	}
	if at != o.at {
		if err := e.paneOpts(ctx, map[string]string{attention.OptHandoffAt: at}); err != nil {
			return due, true, err
		}
		e.changed(ctx)
	}
	if now.Before(due.fire) && !p.full {
		w.in(due.fire.Sub(now))
		return due, true, nil
	}
	return due, false, nil
}

// pingDue is cacheDue for an agent that tells no cache's expiry: its next
// ping is warmEvery after its last real turn or ping. With neither, the
// pane disarms.
func (e *Env) pingDue(ctx context.Context, w *watchState, l live, now time.Time) (due armedDue, ends bool, err error) {
	base := warmBase(l)
	if base.IsZero() {
		return due, true, e.disarm(ctx)
	}
	due.expiry = base.Add(warmHorizon)
	due.cold = !now.Before(due.expiry)
	if fire := base.Add(l.handoff.warmEvery); !due.cold && now.Before(fire) {
		w.in(fire.Sub(now))
		return due, true, nil
	}
	return due, false, nil
}

// shownWait asks for a look later while a client shows the pane of a full
// context whose time, fire, has not come.
func (e *Env) shownWait(ctx context.Context, w *watchState, l live, fire, now time.Time) (waits bool, err error) {
	if !fire.IsZero() && !now.Before(fire) {
		return false, nil
	}
	shown, err := e.shown(ctx, l.windowID)
	if err != nil || !shown {
		return false, err
	}
	e.debugf("handoff %s: waits: a client shows the pane", e.Pane)
	wait := waitLookEvery
	if !fire.IsZero() {
		wait = min(wait, fire.Sub(now))
	}
	w.in(wait)
	return true, nil
}

// retryIn is how long until a look tries again what why keeps off for a
// moment only: the user at the pane, an agent that has not drawn its input
// box; 0 for what does not pass.
func (e *Env) retryIn(ctx context.Context, w *watchState, why string, pings bool, now time.Time) (time.Duration, error) {
	switch {
	case why == whyReady:
		by, err := e.boxHolds(ctx, e.Pane, w.a)
		switch {
		case err != nil:
			return 0, err
		case by == heldByDraft:
			return 0, nil
		case now.Sub(w.processAt) < startTime:
			return pauseRetry, nil
		}
		return waitLookEvery, nil
	case why == whyKeys:
		return pauseRetry, nil
	case why == whyMode && pings:
		return waitLookEvery, nil
	}
	return 0, nil
}

// skip ends the wait for the time of m, which does not begin, and logs why;
// the session shows cold once its cache went cold.
func (e *Env) skip(ctx context.Context, l live, m move, why, cold string) error {
	err := errors.Join(e.disarm(ctx), e.coldWhy(ctx, l, cold)) // first: who reads the log finds the pane disarmed
	e.logf("handoff %s: skipped: %s", e.Pane, why)
	e.logEnd(m, store.HandoffSkipped, why)
	return err
}

// fire starts the move m: its record is there before the prompt is, so that
// the hook holds what comes from then on. why is why none started.
func (e *Env) fire(ctx context.Context, w *watchState, h spec.HandoffTurner, l live, o handoffOpts, m move) (why string, err error) {
	p, err := proc.ReadProc(w.process)
	if err != nil {
		return "the agent is gone", nil
	}
	now := e.now()
	m.Step, m.Deadline = moveTyped, now.Add(o.timeout).UnixMilli()
	m.Pid, m.Start = w.process, p.Start
	m.OldTranscript, m.Cwd = l.transcript, l.cwd
	m.Prompt, m.Typed = cmp.Or(o.prompt, h.HandoffPrompt()), now.UnixMilli()
	path := e.movePath(m)
	record := func() error {
		if old, ok := readMove(path); ok {
			old.dropPrepared() // a move that a crash cut short
		}
		return e.saveMove(m)
	}
	why, err = e.typeIn(ctx, w.a, w.process, l, m.Prompt, record, append(attention.KeepUnreadArgs(e.Pane), ";",
		"set-option", "-p", "-t", e.Pane, OptMove, path, ";",
		"set-option", "-pu", "-t", e.Pane, OptArmed, ";",
		"set-option", "-pu", "-t", e.Pane, attention.OptHandoffAt)...)
	if err != nil || why != "" {
		return why, err
	}
	e.logf("handoff %s: typed %q (session %s, context %s%%)", e.Pane, m.Prompt, l.session, l.context)
	e.changed(ctx)
	w.idleAt = time.Time{}
	w.in(o.timeout)
	return "", nil
}

// idle reports whether the agent says that it idles. The flag can tell a
// turn's end too early: a turn-end hook the agent started last is not there
// yet when ours looks for it, and it can take the turn on.
func (e *Env) idle(ctx context.Context, w *watchState, l live) bool {
	id, ok := w.a.(spec.Idler)
	if !ok || id.StatusFile(w.process, e.getenv) == "" {
		return true
	}
	_, idle := id.IdleSince(ctx, w.process, l.session, e.getenv)
	return idle
}

// hindrance is why the pane's agent may not move now, "" for nothing; the
// same at the start of a move and at its switch. passes tells what ends by
// itself. A ping or compaction stays in the session, so the background jobs
// that a move cannot take along keep neither off.
func (e *Env) hindrance(w *watchState, h spec.HandoffTurner, l live, stays bool) (why string, passes bool) {
	switch {
	case l.inTurn():
		return "the agent is " + string(l.flag), true
	case len(l.subagents) > 0:
		return "subagents run", true
	case l.tasksHeld() && !stays:
		return "background jobs run", true
	case len(l.nested) > 0 || (l.held && !l.tasksHeld()):
		return "nested runs run", true
	case !stays && h != nil && h.BackgroundWork(w.process, l.session, e.getenv):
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
func (e *Env) typedStep(ctx context.Context, w *watchState, h spec.Handoffer, l live, m move) error {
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
	jobs, wait := jobsToMove(m.Jobs, time.UnixMilli(m.Answered), e.now())
	if wait > 0 {
		w.in(wait)
		return nil
	}
	m.Jobs = jobs
	body, err := handoffBlock(m.Answer)
	if err != nil {
		return e.stopMove(ctx, m, err.Error())
	}
	dir := w.start
	if !h.SameProject(m.OldTranscript, dir) {
		dir = l.cwd // in a worktree the agent made
	}
	if dir == "" || !h.SameProject(m.OldTranscript, dir) {
		return e.stopMove(ctx, m, "the session's project folder is not known")
	}
	if m.Text, body, err = e.saveHandoff(h, m, body); err != nil {
		e.logf("handoff %s: save: %v", e.Pane, err)
		return e.stopMove(ctx, m, "the handoff could not be saved")
	}
	m.Step, m.New = movePreparing, spec.NewUUID()
	m.NewTranscript = h.TranscriptOf(m.OldTranscript, m.New)
	if err := e.saveMove(m); err != nil {
		return err
	}
	files := filepath.Join(e.dirOf(m.Old), prepareDir)
	if err := privateDir(files); err != nil {
		return err
	}
	w.runPrep(ctx, h, m, e.movePath(m), spec.Preparation{
		Session: m.New, Transcript: m.NewTranscript, Text: m.Text, Handoff: body, Name: l.nameGiven, Dir: dir, Files: files,
		Env: slices.DeleteFunc(os.Environ(), func(kv string) bool {
			name, _, _ := strings.Cut(kv, "=")
			return slices.Contains(paneEnv, name)
		}),
	})
	return nil
}

// paneEnv is what makes tmux-agent's hook count a run as the pane's.
var paneEnv = []string{"TMUX", "TMUX_PANE", "TMUX_AGENT_RUN", StartEnv}

// turnOver stops a move whose handoff turn is over with no end: the user
// cut it short, or the usage limit did.
func (e *Env) turnOver(ctx context.Context, w *watchState, h spec.HandoffTurner, l live, m move) error {
	id, ok := w.a.(spec.Idler)
	if !ok || m.PromptID == "" {
		return nil
	}
	since, idle := id.IdleSince(ctx, w.process, l.session, e.getenv)
	if !idle || since.UnixMilli() <= m.Typed {
		w.idleAt = time.Time{}
		return nil
	}
	if w.idleAt.IsZero() {
		w.idleAt = e.now()
	}
	if left := w.idleAt.Add(hookGrace).Sub(e.now()); left > 0 {
		w.in(left) // the turn end's hook may be on its way
		return nil
	}
	w.idleAt = time.Time{}
	if h.UsageLimited(m.OldTranscript, time.UnixMilli(m.Typed)) {
		return e.stopMove(ctx, m, "the usage limit was reached")
	}
	return e.stopMove(ctx, m, "the handoff turn was cut short")
}

// prepRun is a run that prepares a session, in the background: the watcher
// follows its pane meanwhile.
type prepRun struct {
	session, transcript string
	record              string // of its move
	done                bool   // read by the watcher alone
	err                 error
	cancel              context.CancelFunc
	over                chan struct{}
}

func (w *watchState) runPrep(ctx context.Context, h spec.SessionPreparer, m move, record string, p spec.Preparation) {
	ctx, cancel := context.WithTimeout(ctx, prepareTimeout)
	run := &prepRun{session: m.New, transcript: m.NewTranscript, record: record, cancel: cancel, over: make(chan struct{})}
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

// endPrep ends the run under way and waits for it, so that nothing writes
// its transcript after it is dropped.
func (w *watchState) endPrep() {
	if w.prep != nil {
		w.prep.cancel()
		<-w.prep.over
	}
}

// preparingStep checks the session prepared and, once the old one's input
// box is free, types the switch.
func (e *Env) preparingStep(ctx context.Context, w *watchState, h spec.Handoffer, l live, m move) error {
	switch {
	case w.prep == nil || w.prep.session != m.New:
		// The watcher that ran it is gone: again, under another id.
		return e.prepareAgain(w, m)
	case !w.prep.done:
		return nil
	}
	if err := w.prep.err; err != nil {
		e.logf("handoff %s: prepare: %v", e.Pane, err)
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
	if slices.ContainsFunc(m.Jobs, func(j spec.Job) bool { return jobCame(j, time.UnixMilli(m.Answered), e.now()) }) {
		return e.prepareAgain(w, m) // without it, once it came
	}
	if cleared, err := e.clearLeft(ctx, w, h, l, readHeld(e.dirOf(m.Old))); err != nil || cleared {
		return err
	}
	before := func() error {
		m.Step, m.Deadline = moveSwitching, e.now().Add(switchWait).UnixMilli()
		return e.saveMove(m)
	}
	text := h.ResumeInput(m.New)
	why, err := e.typeIn(ctx, w.a, w.process, l, text, before)
	if err != nil {
		return err
	}
	if why != "" {
		e.debugf("handoff %s: the switch waits: %s", e.Pane, why)
		w.in(pauseRetry)
		return nil
	}
	e.logf("handoff %s: prepared %s; typed %q", e.Pane, m.New, text)
	e.changed(ctx)
	w.arrivedAt = time.Time{}
	w.in(hookGrace)
	return nil
}

// prepareAgain drops the session made and has the next look make another.
func (e *Env) prepareAgain(w *watchState, m move) error {
	m.dropPrepared()
	m.Step, m.New, m.NewTranscript = moveTyped, "", ""
	w.in(time.Millisecond)
	return e.saveMove(m)
}

// clearLeft empties the input box of a prompt of hs, all held, that the
// agent put back there, and of nothing else: a session is given it.
func (e *Env) clearLeft(ctx context.Context, w *watchState, h spec.InputClearer, l live, hs []held) (cleared bool, err error) {
	if len(hs) == 0 || l.inMode {
		return false, nil
	}
	screen, err := e.screen(ctx, e.Pane)
	if err != nil {
		return false, err
	}
	left := slices.ContainsFunc(hs, func(p held) bool { return p.From == fromUser && h.InputHolds(screen, p.Prompt) })
	if !left {
		return false, nil
	}
	if typing, err := e.typing(ctx, e.Pane); err != nil || typing {
		w.in(pauseRetry)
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
func (e *Env) switchingStep(ctx context.Context, w *watchState, h spec.SessionTeller, l live, m move) error {
	now, ok := h.SessionOf(w.process, e.getenv)
	left := time.UnixMilli(m.Deadline).Sub(e.now())
	switch {
	case ok && now == m.New:
		if l.session == m.New {
			return e.arrived(ctx, w.a, m)
		}
		if w.arrivedAt.IsZero() {
			w.arrivedAt = e.now()
		}
		if grace := w.arrivedAt.Add(hookGrace).Sub(e.now()); grace > 0 {
			w.in(grace)
			return nil
		}
		w.arrivedAt = time.Time{}
		e.logf("handoff %s: no start hook of %s: the watcher starts it", e.Pane, m.New)
		ev := spec.Event{Kind: spec.SessionStart, Resume: true, SessionID: m.New, Transcript: m.NewTranscript, Cwd: m.Cwd}
		we := e.asAgent(w.process)
		if err := we.start(ctx, w.a, ev, l, nil); err != nil {
			return err
		}
		if err := we.refresh(ctx, w.a, ev, l, m.New, nil); err != nil {
			return err
		}
		return e.arrived(ctx, w.a, m)
	case ok && now != m.Old:
		// Its start hook ends the move; this is for one that failed.
		e.takeHeld(m.Old, now)
		return e.stopMove(ctx, m, whyChanged)
	case left > 0:
		w.in(left)
		return nil
	}
	return e.loseMove(ctx, w.a, m, "the switch did not happen")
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

// handoffBlock is the body of the one block in text. The block ends at its
// first blockEnd line, which the end of a fence nested in it is too: the
// rest of the handoff then comes after the block, where the handoff skill
// writes nothing, so an answer that goes on there, with a second block that
// has no end too, is refused whole.
func handoffBlock(text string) (string, error) {
	var bodies []string
	var body []string
	in, goesOn := false, false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		switch {
		case !in && line == blockStart:
			in, body = true, nil
		case in && line == blockEnd:
			in = false
			bodies = append(bodies, strings.Join(body, "\n"))
		case in:
			body = append(body, line)
		case len(bodies) > 0 && line != "":
			goesOn = true
		}
	}
	switch {
	case len(bodies) == 0:
		return "", errors.New("the answer has no handoff block")
	case len(bodies) > 1:
		return "", fmt.Errorf("the answer has %d handoff blocks", len(bodies))
	case goesOn || in:
		return "", errors.New("the answer goes on after its handoff block")
	case strings.TrimSpace(bodies[0]) == "":
		return "", errors.New("the handoff block is empty")
	}
	return strings.Trim(bodies[0], "\n"), nil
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
	if err := privateDir(dir); err != nil {
		return "", "", err
	}
	var total int64
	used := map[string]bool{handoffFile: true, moveFile: true, heldFile: true, deliveringFile: true, deliveredFile: true, missedFile: true, prepareDir: true}
	body = h.SpellPaths(body)
	own := h.ScratchFiles(body, m.OldTranscript)
	named := h.ScratchPaths(body)
	slices.SortFunc(named, func(a, b string) int { return cmp.Compare(len(b), len(a)) }) // a path before its prefixes
	var names []string                                                                   // each path named, then what names it in the new text
	var notKept strings.Builder
	for _, src := range named {
		if !slices.Contains(own, src) {
			names = append(names, src, src)
			fmt.Fprintf(&notKept, "\n- %s: not in this session's own scratchpad", src)
			continue
		}
		base := filepath.Base(filepath.Clean(src)) // "deck/." is the folder deck
		name := base
		for n := 2; used[name]; n++ {
			name = strconv.Itoa(n) + "-" + base
		}
		size, err := copyDraft(src, filepath.Join(dir, name), copyTotalMax-total)
		if err != nil {
			e.logf("handoff %s: not copied: %s: %v", e.Pane, src, err)
			names = append(names, src, src)
			fmt.Fprintf(&notKept, "\n- %s: %v", src, withoutPath(err))
			continue
		}
		used[name], total = true, total+size
		names = append(names, src, filepath.Join(dir, name))
	}
	var b strings.Builder
	for _, kv := range [][2]string{
		{"session", m.Old},
		{"transcript", m.OldTranscript},
		{"cwd", m.Cwd},
		{"pane", e.Pane},
		{"time", e.now().Format(time.RFC3339)},
		{"prompt", m.PromptID},
	} {
		fmt.Fprintf(&b, "%s: %s\n", kv[0], strings.ReplaceAll(kv[1], "\n", " "))
	}
	b.WriteString("\n")
	body = strings.NewReplacer(names...).Replace(body) // the first of names that fits wins
	if notKept.Len() > 0 {
		body += "\n\n" + notKeptHead + "\n" + notKept.String()
	}
	body += jobsText(m.Jobs)
	b.WriteString(body + "\n")
	path := filepath.Join(dir, handoffFile)
	hint := ""
	if s := h.SessionHint(); s != "" {
		hint = "\n\n" + s
	}
	text = deliveryIntro + body + hint
	if len(text) > h.ContextMax() {
		text = deliveryIntro + fmt.Sprintf(tooLong, path) + hint
	}
	return text, body, writeFile(path, []byte(b.String()))
}

// jobsText is the section about the jobs that move: the new session did
// not make them, and else does not know of them.
func jobsText(jobs []spec.Job) string {
	if len(jobs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n" + jobsHead + "\n")
	for _, j := range jobs {
		kind := "once"
		if j.Recurring {
			kind = "again and again"
		}
		fmt.Fprintf(&b, "\n- %s, `%s`, %s: %s", j.ID, j.Schedule, kind, strings.ReplaceAll(j.Prompt, "\n", " "))
	}
	return b.String()
}

// writeFile writes data to path, mode 0600, through a temp file whose name
// no draft's copy has.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name()) // the error to tell is err
	}
	return err
}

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

// HandoffUndo leaves the pane's session for the one its last move left,
// typed into the agent's input box while it idles there. The jobs go back
// with it, as they are now.
func (e *Env) HandoffUndo(ctx context.Context, a Agent) error {
	h, ok := a.(spec.Handoffer)
	if !ok {
		return fmt.Errorf("%s cannot go back to a session in its own process", a.Name())
	}
	defer e.lock(ctx)()
	l, err := e.readLive(ctx)
	if err != nil {
		return err
	}
	m, ok := readMove(l.moved)
	switch {
	case !ok || l.session != m.New:
		return errors.New("no handoff to undo in this pane")
	case e.moving(l):
		return errors.New("the pane is moving to a new session")
	}
	pid := proc.FirstAgentBelow(l.panePid, e.Registry.ProcessNames(), proc.ProcessTree())
	if pid <= 0 {
		return ErrNoAgentRuns
	}
	back := func() error {
		jobs := m.Jobs
		if m.JobsAfter {
			jobs = m.NewJobs
		}
		var ended []string
		for _, j := range m.Jobs {
			if !slices.ContainsFunc(jobs, func(now spec.Job) bool { return now.ID == j.ID }) {
				ended = append(ended, j.ID)
			}
		}
		return h.CarryJobs(m.NewTranscript, m.OldTranscript, jobs, ended)
	}
	why, err := e.typeIn(ctx, a, pid, l, h.ResumeInput(m.Old), back)
	if err != nil {
		return err
	}
	if why != "" {
		return errors.New(why)
	}
	e.logf("handoff %s: undo typed: back to %s", e.Pane, m.Old)
	return nil
}
