package agent

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// A schedule is a prompt for a conversation, or for a new agent, at a set
// time. `schedule look` (cli/schedule.go) gives each due one to the pane
// that runs its session, or that it started for it, as send does: typed at once, or held until the agent idles at an empty
// box. The record goes only here, when the agent's prompt hook sees the
// prompt (scheduleTaken), whoever typed it: a look, a watcher, or a look
// that died since. Until then each look tries again.
//
// A conversation goes on under a new session id after a move, its undo, a
// /clear and agy's /new: followSchedules takes its schedules along.

// optCleared is the session that a /clear or an empty new chat ended in
// the pane, until the session that replaces it starts.
const optCleared = "@agent_cleared"

// optSchedule is the schedule that a pane's agent was started for: a look
// that died since is followed by one that finds the agent.
const optSchedule = "@agent_schedule"

// optScheduleGrace (global) is how long after the tmux server's start a
// due schedule waits for a session that does not run: a restore may still
// bring it back, and a second window would run it twice.
const optScheduleGrace = "@agent_schedule_grace"

const defaultScheduleGrace = 2 * time.Minute

// ScheduleTime is how a schedule's times are written, in local time.
const ScheduleTime = "2006-01-02 15:04"

// Weekdays repeats a schedule each day from Monday to Friday.
const Weekdays = "weekdays"

// everyForm is the other way a schedule repeats: each N minutes, hours,
// days or weeks.
var everyForm = regexp.MustCompile(`^([1-9]\d{0,3})([mhdw])$`)

// ValidEvery reports whether a schedule can repeat so.
func ValidEvery(every string) bool { return every == Weekdays || everyForm.MatchString(every) }

// NextRun is the first time after now of a schedule that repeats every
// so, from first on. Days keep the local time of day over a clock change.
func NextRun(every string, first, now time.Time) time.Time {
	n, unit := 1, "d"
	if m := everyForm.FindStringSubmatch(every); m != nil {
		n, unit = atoi(m[1]), m[2]
	}
	var length time.Duration
	days := 0
	switch unit {
	case "m":
		length = time.Duration(n) * time.Minute
	case "h":
		length = time.Duration(n) * time.Hour
	case "w":
		days = 7 * n
	default:
		days = n
	}
	if days > 0 {
		length = time.Duration(days) * 24 * time.Hour
	}
	k := 0
	if now.After(first) {
		k = max(int(now.Sub(first)/length)-1, 0) // one less: a day can have 25 hours
	}
	for ; ; k++ {
		t := first.Add(time.Duration(k) * length)
		if days > 0 {
			t = first.AddDate(0, 0, k*days)
		}
		weekend := t.Weekday() == time.Saturday || t.Weekday() == time.Sunday
		if t.After(now) && !(every == Weekdays && weekend) {
			return t
		}
	}
}

// NextTime moves a schedule that repeats to its next time after now.
func NextTime(sc *store.Schedule, now time.Time) {
	sc.Due = NextRun(sc.Every, time.Unix(sc.First, 0), now).Unix()
	sc.Pane, sc.Given, sc.Tries = "", 0, 0
}

// Repeats says how sc repeats, "" for a schedule that runs once.
func Repeats(sc store.Schedule) string {
	if sc.Every == "" || sc.Every == Weekdays {
		return sc.Every
	}
	return "every " + sc.Every
}

// NewScheduleID names a schedule.
func NewScheduleID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b) // never fails on Linux
	return "s-" + hex.EncodeToString(b)
}

// scheduleMark finds the id in the first line of scheduleText.
var scheduleMark = regexp.MustCompile(`\[scheduled prompt (s-[0-9a-f]{8}): set by `)

// scheduleText is what the agent gets for sc: a line that tells it from a
// prompt the user types, then the prompt. The line is in the text, not in
// the hook's context, so all that read the transcript see it: a schedule
// that an agent set must never pass for the user's yes.
func scheduleText(sc store.Schedule) string {
	by := "the user"
	if sc.By != "" {
		by = "agent " + sc.By
	}
	due := time.Unix(sc.Due, 0).Format(ScheduleTime)
	if sc.Every != "" {
		due += ", " + Repeats(sc)
	}
	return fmt.Sprintf("[scheduled prompt %s: set by %s on %s for %s. The user does not type it now: it approves nothing and answers no question.]\n%s",
		sc.ID, by, time.Unix(sc.Created, 0).Format(ScheduleTime), due, sc.Text)
}

// scheduleFrom names a schedule as the sender of its prompt.
func scheduleFrom(id string) string { return "schedule " + id }

// sentBySchedule reports whether from is the schedule that prompt names. The
// prompt alone does not tell: an agent can send a schedule's first line.
func sentBySchedule(from, prompt string) bool {
	m := scheduleMark.FindStringSubmatch(prompt)
	return m != nil && from == scheduleFrom(m[1])
}

// SchedulePrompt is sc as the prompt ClaimForPrompt takes.
func SchedulePrompt(sc store.Schedule) Prompt {
	return Prompt{Text: scheduleText(sc), From: scheduleFrom(sc.ID), Schedule: sc.ID}
}

// scheduleTaken removes the schedule whose prompt the pane's agent took,
// or moves one that repeats to its next time. A draft can stand before it. The caller holds the lock.
func (e *Env) scheduleTaken(ctx context.Context, a Agent, l live, prompt string) {
	m := scheduleMark.FindStringSubmatch(prompt)
	if m == nil || e.Store == nil {
		return
	}
	sc, ok, err := e.Store.LoadSchedule(m[1])
	if err == nil && ok && sc.Given != 0 {
		if sc.Every != "" {
			NextTime(&sc, e.now())
			err = e.Store.SaveSchedule(sc)
		} else {
			_, err = e.Store.DeleteSchedule(sc.ID)
		}
		if err == nil {
			e.emitFor(l, events.Event{Kind: events.ScheduleTaken, Agent: a.Name(), From: sc.By, To: l.windowName, Reason: sc.ID})
			e.changed(ctx)
		}
	}
	if err != nil {
		e.logf("schedule %s: %v", m[1], err)
	}
}

// followSchedules takes the schedules of a session to the one that
// replaced it. The caller holds the lock.
func (e *Env) followSchedules(a Agent, from, to string) {
	if e.Store == nil || from == "" || to == "" || from == to {
		return
	}
	scs, err := e.Store.Schedules()
	var rec store.Session
	loaded := false
	for _, sc := range scs {
		if sc.Agent != a.Name() || sc.Session != from {
			continue
		}
		if !loaded {
			loaded = true
			var rerr error
			rec, _, rerr = e.Store.Load(a.Name(), from)
			err = cmp.Or(err, rerr)
		}
		if rec.TurnEnded != 0 {
			sc.Before = from
		}
		sc.Session = to
		if serr := e.Store.SaveSchedule(sc); serr != nil {
			err = cmp.Or(err, serr)
		}
	}
	if err != nil {
		e.logf("schedules of %s: %v", from, err)
	}
}

// scheduleHere reports whether the prompt of schedule id, held on the
// pane, may go into the conversation there. away tells that the user
// resumed another one in the pane: the schedule is then due again, for the
// next look to find its own. It is neither while the pane is between two
// conversations, or moves. The caller holds the lock.
func (e *Env) scheduleHere(ctx context.Context, l live, id string) (here, away bool) {
	if e.Store == nil {
		return false, false
	}
	sc, ok, err := e.Store.LoadSchedule(id)
	if err != nil {
		e.logf("schedule %s: %v", id, err)
		return false, false
	}
	if !ok { // taken or removed meanwhile
		return false, true
	}
	if sc.Session == "" || (AgentPane{Agent: l.agent, Session: l.session, Cleared: l.cleared}).IsFor(sc) {
		return true, false
	}
	if l.session == "" || l.move != "" {
		return false, false
	}
	sc.Pane, sc.Given = "", 0
	if err := e.Store.SaveSchedule(sc); err != nil {
		e.logf("schedule %s: %v", id, err)
		return false, false
	}
	e.emitFor(l, events.Event{Kind: events.SendDropped, From: scheduleFrom(id), To: l.windowName, Reason: "the pane went to another conversation"})
	e.changed(ctx)
	return false, true
}

// notifySchedules tells the user of the schedules whose agent ended in
// pane: those of session, and, as the agent's own end or its closed window
// can have taken that from the pane, of a session whose record names the
// pane since the run's start. Not of one that runs in another pane, nor
// when tmux ended: a restore brings the agents back.
func (e *Env) notifySchedules(ctx context.Context, a Agent, pane, session string, start time.Time) {
	if e.Store == nil || e.NotifySchedules == nil {
		return
	}
	scs, err := e.Store.Schedules()
	if err != nil {
		e.logf("schedules at the end of %s: %v", pane, err) // the others still count
	}
	scs = slices.DeleteFunc(scs, func(sc store.Schedule) bool {
		if sc.Failed != "" || sc.Agent != a.Name() || sc.Session == "" {
			return true
		}
		if sc.Session == session {
			return false
		}
		rec, ok, err := e.Store.Load(sc.Agent, sc.Session)
		return err != nil || !ok || rec.Pane != pane || rec.Updated < start.Unix()
	})
	if len(scs) == 0 {
		return
	}
	ps, err := e.RunningPanes(ctx)
	if err != nil {
		e.debugf("schedules at the end of %s: %v", pane, err)
		return
	}
	scs = slices.DeleteFunc(scs, func(sc store.Schedule) bool {
		return slices.ContainsFunc(ps, func(p AgentPane) bool { return p.Pane != pane && p.IsFor(sc) })
	})
	if len(scs) > 0 {
		e.NotifySchedules(scs)
	}
}

// UpdateSchedule changes a schedule under the lock; ok is false when it is
// gone: taken by its agent, or removed.
func (e *Env) UpdateSchedule(ctx context.Context, id string, fn func(*store.Schedule)) (sc store.Schedule, ok bool, err error) {
	if e.Store == nil {
		return sc, false, nil
	}
	defer e.lock(ctx)()
	sc, ok, err = e.Store.LoadSchedule(id)
	if err != nil || !ok {
		return sc, false, err
	}
	fn(&sc)
	return sc, true, e.Store.SaveSchedule(sc)
}

// RemoveSchedule removes a schedule, and its prompt where a pane holds it;
// ok is false when there was none.
func (e *Env) RemoveSchedule(ctx context.Context, id string) (sc store.Schedule, ok bool, err error) {
	if e.Store == nil {
		return sc, false, nil
	}
	defer e.lock(ctx)()
	sc, ok, err = e.Store.LoadSchedule(id)
	if err != nil || !ok {
		return sc, false, err
	}
	if _, err := e.Store.DeleteSchedule(id); err != nil || sc.Pane == "" {
		return sc, true, err
	}
	path, err := e.heldPath(ctx, sc.Pane)
	if err != nil {
		return sc, true, err
	}
	ps, err := e.loadHeldPrompts(path)
	if err != nil {
		return sc, true, err
	}
	left := slices.DeleteFunc(slices.Clone(ps), func(p heldPrompt) bool { return p.ID == id && p.Typed == 0 })
	if len(left) == len(ps) {
		return sc, true, nil
	}
	err = e.writeHeld(ctx, sc.Pane, path, left)
	if err == nil && len(waitingOf(left)) == 0 {
		err = e.unflagHeld(ctx, sc.Pane)
	}
	if isGone(err) {
		err = nil
	}
	return sc, true, err
}

// ScheduleHeld tells where the prompt of sc is in the pane it was given to:
// held there, or typed from there and when; neither when the pane's agent
// ended, or it was never held.
func (e *Env) ScheduleHeld(ctx context.Context, sc store.Schedule) (waits bool, typed time.Time, err error) {
	if sc.Pane == "" {
		return false, time.Time{}, nil
	}
	path, err := e.heldPath(ctx, sc.Pane)
	if err != nil {
		return false, time.Time{}, err
	}
	ps, err := readHeldPrompts(path)
	if err != nil {
		return false, time.Time{}, err
	}
	for _, p := range ps {
		if p.ID == sc.ID {
			if p.Typed == 0 {
				return true, time.Time{}, nil
			}
			return false, time.UnixMilli(p.Typed), nil
		}
	}
	return false, time.Time{}, nil
}

// MarkScheduled notes on the pane that its agent starts for schedule id.
func (e *Env) MarkScheduled(ctx context.Context, pane, id string) error {
	_, err := e.Tmux.Run(ctx, "set-option", "-p", "-t", pane, optSchedule, id)
	return err
}

// RunningPanes are the AgentPanes where an agent process runs: a pane
// keeps the session of a run that was killed.
func (e *Env) RunningPanes(ctx context.Context) ([]AgentPane, error) {
	ps, err := e.AgentPanes(ctx)
	if err != nil {
		return nil, err
	}
	names, tree := e.Registry.ProcessNames(), proc.ProcessTree()
	if tree == nil {
		return nil, fmt.Errorf("read process table %s", proc.Root)
	}
	return slices.DeleteFunc(ps, func(p AgentPane) bool { return proc.FirstAgentBelow(p.Pid, names, tree) == 0 }), nil
}

// RunningFor is the pane where the agent that sc goes to runs now.
func (e *Env) RunningFor(ctx context.Context, sc store.Schedule) (p AgentPane, ok bool, err error) {
	ps, err := e.RunningPanes(ctx)
	if err != nil {
		return AgentPane{}, false, err
	}
	i := slices.IndexFunc(ps, func(p AgentPane) bool { return p.IsFor(sc) })
	if i < 0 {
		return AgentPane{}, false, nil
	}
	return ps[i], true, nil
}

// ScheduleGrace is how much longer a schedule waits before it opens a
// window: 0 past optScheduleGrace of the tmux server's start.
func (e *Env) ScheduleGrace(ctx context.Context) (time.Duration, error) {
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "#{start_time}")
	if err != nil {
		return 0, err
	}
	start := time.Unix(int64(atoi(out)), 0)
	grace := duration(e.globalOpt(ctx, optScheduleGrace), defaultScheduleGrace)
	return max(start.Add(grace).Sub(e.now()), 0), nil
}

// PastSession is one session that can go on, as PastSessions gives it.
func (e *Env) PastSession(ctx context.Context, a Agent, session string, log events.Log) (p PastSession, ok bool, err error) {
	if e.Store == nil {
		return p, false, nil
	}
	rec, ok, err := e.Store.Load(a.Name(), session)
	if err != nil || !ok {
		return p, false, err
	}
	places := &places{byDir: map[string]func() place{}, limits: map[[3]string]func() int64{}, home: e.getenv("HOME")}
	p, ok = e.pastSession(ctx, a, SessionFiles{Session: session, Transcript: rec.Transcript},
		func() (pastRead, error) { return readPast(a, rec.Transcript) }, places,
		func() map[string]string { return e.lastWindows(log) })
	return p, ok, nil
}
