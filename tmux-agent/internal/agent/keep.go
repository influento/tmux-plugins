package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// An armed pane keeps its session's context the way its agent's adapter
// can, at the times a move would fire (handoff.go's armed). An agent that
// compacts its own context (Compactor) compacts a session that ended a
// turn full; one that keeps warm (Warmer) gets a ping before an idle
// session's cache goes cold, which a rewind then takes back (Rewinder), for
// up to its warm-for after its last real turn: @agent_warm_for_<agent>, else
// @agent_warm_for, else the adapter's; off or 0 is none. An agent that tells no cache's
// expiry (no Handoffer) is pinged @agent_warm_every after the session's
// last real turn or ping, and its cache counts as warm for warmHorizon
// after it. A ping no rewind takes back stays in the session: its record
// stays too, done, as the time the next counts from. A move stays for an
// agent with
// neither, for a compaction that does not end, and for every agent with
// @agent_handoff set to move. One record in a pane option (OptKeep) says
// what is under way; while it is, send holds its text and no rename or
// held prompt is typed.

const (
	// OptKeep is the record of the ping or compaction under way, or of the
	// last compaction.
	OptKeep = "@agent_keep"
	// optWarmFor is how long after its last real turn an idle session is
	// kept warm; with "_<agent>" after it, for that agent's alone.
	optWarmFor = "@agent_warm_for"
	// optWarmEvery is how long an idle session of an agent that tells no
	// cache's expiry waits for each ping.
	optWarmEvery     = "@agent_warm_every"
	defaultWarmEvery = 40 * time.Minute
	// warmHorizon is how long the cache of an agent that tells no expiry
	// counts as warm after its last read: agy's kept 82% of returns at
	// 30-60 min, 42% past an hour (Dec 2026).
	warmHorizon = time.Hour
	// optWarmMin is the least context worth keeping warm; a move keeps
	// optHandoffMin.
	optWarmMin     = "@agent_warm_min_tokens"
	defaultWarmMin = 40_000
	// HandoffMove, the value of OptHandoff, moves a session where the
	// agent's own ways would keep it.
	HandoffMove = "move"
	// optionOff turns an option off. As the value of optWarmFor it keeps no
	// session warm, as 0 does; any other value of OptHandoff is on.
	optionOff = "off"
)

// What a record is of.
const (
	keepWarm    = "warm"
	keepCompact = "compact"
)

// The steps of a record.
const (
	keepIsTyped     = "typed"     // the ping or the compaction is typed in
	keepIsAnswered  = "answered"  // the ping's turn ended
	keepIsRewinding = "rewinding" // the rewind is typed in
	keepIsLeaving   = "leaving"   // the rewind was closed again: a prompt came after the ping
	keepIsClearing  = "clearing"  // the rewind put the ping back in the input box
	keepIsDone      = "done"      // a compaction that ended
)

// rewindLook is how often a rewind reads the screen for its next key: the
// agent draws each step of it, and sends no hook.
const rewindLook = 200 * time.Millisecond

// The handoff log's lines of what keeps a context.
const (
	keptWarm      store.HandoffWhat = "warmed"
	warmStopped   store.HandoffWhat = "warm-stopped"
	keptCompacted store.HandoffWhat = "compacted"
	compactFailed store.HandoffWhat = "compact-failed"
)

// keep is the record.
type keep struct {
	Kind     string `json:"kind"`
	Step     string `json:"step"`
	Typed    int64  `json:"typed"`    // unix ms
	Deadline int64  `json:"deadline"` // unix ms
	// The agent's process, and its start time.
	Pid   int    `json:"pid"`
	Start string `json:"start"`
	// The session, and the agent's id of the ping, once its hook ran.
	Session  string `json:"session"`
	PromptID string `json:"prompt_id,omitempty"`
	// ByCommand is a compaction that tmux-agent compact waits on: it moves
	// nothing when it does not end.
	ByCommand bool `json:"by_command,omitempty"`
	// Kept is a ping that another prompt came after: a rewind to before
	// it would drop that prompt too, so the ping stays.
	Kept   bool   `json:"kept,omitempty"`
	Before int64  `json:"before,omitempty"` // the context in tokens
	Agent  string `json:"agent,omitempty"`
}

func readKeep(v string) (k keep, ok bool) {
	if v == "" || json.Unmarshal([]byte(v), &k) != nil {
		return keep{}, false
	}
	return k, true
}

// underWay reports whether the ping or compaction goes on at now.
func (k keep) underWay(now time.Time) bool {
	return k.Step != keepIsDone && now.UnixMilli() < k.Deadline && k.processLives()
}

// processLives reports whether the record's agent process runs.
func (k keep) processLives() bool {
	return proc.Lives(k.Pid, k.Start)
}

// keepingAt reports whether the record v is of a ping or compaction under
// way.
func keepingAt(v string, now time.Time) bool {
	k, ok := readKeep(v)
	return ok && k.underWay(now)
}

// busy reports whether tmux-agent changes the pane's session now: a move,
// a ping or a compaction.
func (e *Env) busy(l live) bool { return e.moving(l) || keepingAt(l.keep, e.now()) }

// keepArgs are the tmux arguments that set the record.
func (e *Env) keepArgs(k keep) ([]string, error) {
	b, err := json.Marshal(k)
	if err != nil {
		return nil, err
	}
	return []string{"set-option", "-p", "-t", e.Pane, OptKeep, string(b)}, nil
}

func (e *Env) saveKeep(ctx context.Context, k keep) error {
	args, err := e.keepArgs(k)
	if err != nil {
		return err
	}
	if _, err = e.Tmux.Run(ctx, args...); err != nil {
		return err
	}
	e.keptStep(k)
	return nil
}

// keptStep writes the event of the step k's record took.
func (e *Env) keptStep(k keep) {
	e.emit(events.Event{Kind: keepEvent(k.Kind), Agent: k.Agent, Session: k.Session, Step: k.Step})
}

// logKeep adds the handoff log's line of k.
func (e *Env) logKeep(k keep, what store.HandoffWhat, why string) {
	trigger := store.TriggerIdle
	if k.Kind == keepCompact {
		trigger = store.TriggerFull
	}
	e.logHandoff(store.Handoff{What: what, Agent: k.Agent, Pane: e.Pane, Old: k.Session, Trigger: trigger, Before: k.Before, Why: why})
}

// keepOrMove keeps the context of an armed pane at its time, the
// adapter's way, or moves it; warmFor is the pane's, for a ping. why is
// why nothing started, and cold what the session shows for it once its
// cache went cold.
func (e *Env) keepOrMove(ctx context.Context, w *watchState, h spec.HandoffTurner, l live, m move, warmFor time.Duration) (why, cold string, err error) {
	o := l.handoff
	g, goals := w.a.(spec.GoalReader)
	if goals {
		w.goal = g.ReadGoal(l.transcript, w.goal)
	}
	goalOpen := goals && w.goal.Open
	if o.mode == HandoffMove {
		if h == nil {
			return "", "", e.disarm(ctx)
		}
		if goalOpen {
			return whyGoal, coldGoal, nil
		}
		why, err = e.fire(ctx, w, h, l, o, m)
		return why, coldOf(why), err
	}
	c, compacts := w.a.(spec.Compactor)
	full := m.Trigger == store.TriggerFull
	switch wr, warms := w.a.(spec.Warmer); {
	case full && compacts:
		_, why, err = e.startKeep(ctx, w, l, keep{Kind: keepCompact, Before: m.Before}, c.CompactInput())
	case goalOpen && (warms || h != nil):
		return whyGoal, coldGoal, nil
	case !full && warms:
		if !l.turnEnded.IsZero() && !e.now().Before(l.turnEnded.Add(warmFor)) {
			return "kept warm for " + warmFor.String(), warmForShown(warmFor) + " over", nil
		}
		_, why, err = e.startKeep(ctx, w, l, keep{Kind: keepWarm, Before: m.Before}, wr.WarmPrompt())
	case h != nil:
		why, err = e.fire(ctx, w, h, l, o, m)
	default:
		return "", "", e.disarm(ctx)
	}
	return why, coldOf(why), err
}

// warmFor is how long after its last real turn the pane's idle session
// is kept warm; 0 for not at all.
func (e *Env) warmFor(ctx context.Context, a Agent, wr spec.Warmer, o handoffOpts) (time.Duration, error) {
	v, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", e.Pane, "#{"+optWarmFor+"_"+a.Name()+"}")
	if err != nil {
		return 0, err
	}
	if d, ok := warmForOf(v); ok {
		return d, nil
	}
	if o.warmForSet {
		return o.warmFor, nil
	}
	return wr.WarmFor(), nil
}

// warmForOf reads a value of optWarmFor: off and 0 are 0; ok is false when
// unset or unreadable.
func warmForOf(v string) (d time.Duration, ok bool) {
	if v == optionOff {
		return 0, true
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, false
	}
	return d, true
}

// warmBase is when the pane's idle session last read its cache: its last
// real turn's end, or a ping since that stays in the session.
func warmBase(l live) time.Time {
	base := l.turnEnded
	if k, ok := readKeep(l.keep); ok && k.Kind == keepWarm && k.Session == l.session {
		if typed := time.UnixMilli(k.Typed); typed.After(base) {
			base = typed
		}
	}
	return base
}

// warmForShown is d as @agent_warm_for is written: 24h, not 24h0m0s or
// 1d.
func warmForShown(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}

// What a session whose cache went cold shows for why, besides the
// reasons that say it themselves.
const (
	coldOff      = "off"         // auto-handoff is off
	coldShort    = "5m cache"    // the cache lasts 5 minutes
	coldLate     = "late"        // no look came before the cache went cold
	coldBusy     = "busy"        // the agent's runs, subagents or shell
	coldLimit    = "5h limit"    // the 5-hour limit is near
	coldPing     = "ping failed" // the ping was not taken back
	coldNotTyped = "not typed"   // the ping, compaction or move was not typed in
	coldGoal     = "goal open"   // a ping or a move would wake the session's goal
)

// whyGoal is why a session whose goal is open gets no ping and no move.
const whyGoal = "a goal is open"

// whyWarmOff is why a session whose agent's warm-for is off gets no ping.
const whyWarmOff = "warming is off"

// coldOf is what a session shows for why, a reason that typing in gave.
func coldOf(why string) string {
	switch why {
	case "":
		return ""
	case whyReady:
		return "draft"
	case whyKeys:
		return "typing"
	case whyMode:
		return "in a mode"
	}
	return coldNotTyped
}

// startKeep types text in for k, its record set first, and returns the saved record.
func (e *Env) startKeep(ctx context.Context, w *watchState, l live, k keep, text string) (saved keep, why string, err error) {
	p, err := proc.ReadProc(w.process)
	if err != nil {
		return keep{}, "the agent is gone", nil
	}
	now := e.now()
	k.Step, k.Typed, k.Deadline = keepIsTyped, now.UnixMilli(), now.Add(l.handoff.timeout).UnixMilli()
	k.Pid, k.Start, k.Session, k.Agent = w.process, p.Start, l.session, w.a.Name()
	args, err := e.keepArgs(k)
	if err != nil {
		return keep{}, "", err
	}
	if why, err := e.typeIn(ctx, w.a, w.process, l, text, nil, args...); err != nil || why != "" {
		return keep{}, why, err
	}
	e.keptStep(k)
	e.logf("keep %s: typed %q (session %s, context %s%%)", e.Pane, text, l.session, l.context)
	e.changed(ctx)
	w.in(l.handoff.timeout)
	return k, "", nil
}

// keepStep takes the record k under way on, at a look of the pane's
// watcher, who holds the lock.
func (e *Env) keepStep(ctx context.Context, w *watchState, h spec.HandoffTurner, l live, k keep) error {
	left := time.UnixMilli(k.Deadline).Sub(e.now())
	alive := k.processLives()
	if !alive || k.ByCommand && left <= 0 {
		if err := e.paneOpts(ctx, map[string]string{OptKeep: ""}); err != nil {
			return err
		}
		if alive {
			w.in(time.Millisecond)
		}
		return nil // its agent, or its command, ended
	}
	if k.Kind == keepCompact {
		return e.compactStep(ctx, w, h, l, k, left)
	}
	return e.warmStep(ctx, w, h, l, k, left)
}

// compactStep takes an in-flight compaction record k on.
func (e *Env) compactStep(ctx context.Context, w *watchState, h spec.HandoffTurner, l live, k keep, left time.Duration) error {
	c, ok := w.a.(spec.Compactor)
	switch {
	case !ok:
		return nil
	case k.ByCommand:
		w.in(left)
		return nil // its command ends it
	case c.Compacted(l.transcript, time.UnixMilli(k.Typed)):
		if err := e.compacted(ctx, k); err != nil {
			return err
		}
		w.in(time.Millisecond)
		return nil
	case left <= 0:
		return e.compactFailed(ctx, w, h, l, k, "not done in "+l.handoff.timeout.String())
	}
	w.in(left)
	return nil
}

// warmStep takes an in-flight warm ping or rewind record k on.
func (e *Env) warmStep(ctx context.Context, w *watchState, h spec.HandoffTurner, l live, k keep, left time.Duration) error {
	wr, ok := w.a.(spec.Warmer)
	if !ok {
		return nil
	}
	rw, rewinds := w.a.(spec.Rewinder)
	ping := wr.WarmPrompt()
	if k.Kept && rewinds && (k.Step == keepIsRewinding || k.Step == keepIsLeaving) {
		return e.leaveRewind(ctx, w, rw, ping, l, k)
	}
	if left <= 0 {
		if !rewinds {
			return e.stopWarm(ctx, l, k, "not answered in "+l.handoff.timeout.String())
		}
		return e.stopWarm(ctx, l, k, "not taken back in "+l.handoff.timeout.String())
	}
	w.in(left)
	if k.Kept && (k.Step == keepIsTyped || k.Step == keepIsAnswered) {
		return e.pingStays(ctx, k)
	}
	if !rewinds {
		if k.Step != keepIsAnswered {
			return nil // the ping's turn end
		}
		w.in(time.Millisecond) // the next ping's time
		return e.warmed(ctx, k, true)
	}
	switch k.Step {
	case keepIsTyped:
		return nil // the ping's turn end
	case keepIsAnswered:
		if !e.idle(ctx, w, l) {
			return nil // its status file looks again
		}
		k.Step = keepIsRewinding
		if err := e.saveKeep(ctx, k); err != nil {
			return err
		}
		w.in(rewindLook)
		return e.SendText(ctx, w.a, e.Pane, rw.RewindInput())
	}
	screen, err := e.screen(ctx, e.Pane)
	if err != nil {
		return err
	}
	w.in(rewindLook)
	if k.Step == keepIsRewinding {
		if key := rw.RewindKey(screen, ping); key != "" {
			_, err := e.Tmux.Run(ctx, "send-keys", "-t", e.Pane, key)
			return err
		}
		if !rw.InputHolds(screen, ping) {
			return nil // not drawn yet
		}
		k.Step = keepIsClearing
		if err := e.saveKeep(ctx, k); err != nil {
			return err
		}
	}
	if rw.InputHolds(screen, ping) {
		args := append([]string{"send-keys", "-t", e.Pane}, rw.ClearInput(screen)...)
		_, err := e.Tmux.Run(ctx, args...)
		return err
	}
	if !e.boxReady(w.a, w.process, l.session, screen) {
		return nil
	}
	if h == nil {
		w.in(time.Millisecond) // the next ping's time
	}
	return e.warmed(ctx, k, h == nil)
}

// pingStays ends a ping that a prompt came after.
func (e *Env) pingStays(ctx context.Context, k keep) error {
	e.logf("keep %s: a prompt came after the ping, which stays", e.Pane)
	e.logKeep(k, keptWarm, "a prompt came after the ping, which stays")
	return e.paneOpts(ctx, map[string]string{OptKeep: ""})
}

// leaveRewind closes the rewind of a ping that a prompt came after, once
// the rewind was typed: the agent takes that prompt first, and opens the
// rewind only after its turn, however long that is.
func (e *Env) leaveRewind(ctx context.Context, w *watchState, rw spec.Rewinder, ping string, l live, k keep) error {
	if l.inTurn() || !e.idle(ctx, w, l) {
		k.Deadline = e.now().Add(l.handoff.timeout).UnixMilli()
		w.in(l.handoff.timeout / 2) // before the record's time is over
		return e.saveKeep(ctx, k)
	}
	screen, err := e.screen(ctx, e.Pane)
	if err != nil {
		return err
	}
	if rw.RewindKey(screen, ping) == "" {
		if k.Step == keepIsLeaving || !k.underWay(e.now()) {
			w.in(time.Millisecond)
			return e.pingStays(ctx, k)
		}
		w.in(rewindLook)
		return nil // not drawn yet
	}
	k.Step = keepIsLeaving
	if err := e.saveKeep(ctx, k); err != nil {
		return err
	}
	w.in(rewindLook)
	_, err = e.Tmux.Run(ctx, "send-keys", "-t", e.Pane, "Escape")
	return err
}

// boxReady reports whether the agent's input box on screen is visible and
// empty: Namer.Ready for agents with a Namer, else DraftReader.Draft.
func (e *Env) boxReady(a Agent, pid int, session, screen string) bool {
	if n, ok := a.(spec.Namer); ok {
		return n.Ready(pid, session, screen, e.getenv)
	}
	if dr, ok := a.(spec.DraftReader); ok {
		draft, ok := dr.Draft(screen)
		return ok && !draft
	}
	return false
}

// warmed ends a ping that was taken back, or one that stays, whose record
// stays done.
func (e *Env) warmed(ctx context.Context, k keep, stays bool) error {
	if stays {
		k.Step = keepIsDone
		if err := e.saveKeep(ctx, k); err != nil {
			return err
		}
	} else if err := e.paneOpts(ctx, map[string]string{OptKeep: ""}); err != nil {
		return err
	}
	e.logf("keep %s: warmed session %s", e.Pane, k.Session)
	e.logKeep(k, keptWarm, "")
	e.changed(ctx)
	return nil
}

// stopWarm ends the warming of the session: the ping's turn did not end, or
// the rewind did not take it back. The agent may still show the rewind.
func (e *Env) stopWarm(ctx context.Context, l live, k keep, why string) error {
	if k.Step == keepIsRewinding {
		if _, err := e.Tmux.Run(ctx, "send-keys", "-t", e.Pane, "Escape"); err != nil {
			e.logf("keep %s: %v", e.Pane, err)
		}
	}
	e.logf("keep %s: warming stopped: %s", e.Pane, why)
	e.logKeep(k, warmStopped, why)
	err := errors.Join(e.paneOpts(ctx, map[string]string{OptKeep: ""}), e.disarm(ctx), e.coldWhy(ctx, l, coldPing))
	return errors.Join(err, e.Core.Report(ctx, e.Pane, e.stopLabel(why)))
}

// coldWhy notes why the idle session is not kept warm past its cache's
// time: the panel shows it once the cache went cold.
func (e *Env) coldWhy(ctx context.Context, l live, why string) error {
	w, ok := attention.ParseWarm(l.warm)
	if !ok || w.Why == why {
		return nil
	}
	w.Why = why
	defer e.changed(ctx)
	return e.paneOpts(ctx, map[string]string{attention.OptWarm: w.String()})
}

// cacheStep keeps the pane's attention.Warm current while its session
// idles: since its last real turn's end, until its cache goes cold. It
// returns the option's value now. The caller holds the lock.
func (e *Env) cacheStep(ctx context.Context, w *watchState, l live) (string, error) {
	h, hands := w.a.(spec.Handoffer)
	_, warms := w.a.(spec.Warmer)
	if !hands && !warms || l.inTurn() || (l.held && !l.tasksHeld()) || e.moving(l) {
		return l.warm, nil
	}
	var last, until time.Time
	if hands {
		ok := h.LastCallWritten(l.transcript, l.turnEnded)
		if ok {
			last, until, _, ok = h.CacheExpiry(l.transcript)
		}
		if !ok {
			return l.warm, nil
		}
	} else {
		if last = warmBase(l); last.IsZero() {
			return l.warm, nil
		}
		until = last.Add(warmHorizon)
	}
	was, _ := attention.ParseWarm(l.warm)
	now := attention.Warm{Since: cmp.Or(l.turnEnded, last).Unix(), Until: until.Unix(), Why: was.Why}
	if !l.handoff.on && now.Why == "" {
		now.Why = coldOff
	}
	if now == was {
		return l.warm, nil
	}
	v := now.String()
	if err := e.paneOpts(ctx, map[string]string{attention.OptWarm: v}); err != nil {
		return l.warm, err
	}
	e.changed(ctx)
	return v, nil
}

// compacted ends a compaction that the agent ended.
func (e *Env) compacted(ctx context.Context, k keep) error {
	k.Step = keepIsDone
	if err := e.saveKeep(ctx, k); err != nil {
		return err
	}
	e.logf("keep %s: compacted session %s", e.Pane, k.Session)
	e.logKeep(k, keptCompacted, "")
	e.changed(ctx)
	return nil
}

// compactFailed ends a compaction that did not end, and moves the session
// when the adapter hands off.
func (e *Env) compactFailed(ctx context.Context, w *watchState, h spec.HandoffTurner, l live, k keep, why string) error {
	if err := e.paneOpts(ctx, map[string]string{OptKeep: ""}); err != nil {
		return err
	}
	e.logf("keep %s: compaction failed: %s", e.Pane, why)
	e.logKeep(k, compactFailed, why)
	if h == nil {
		return e.disarm(ctx)
	}
	m := move{Version: moveVersion, Agent: w.a.Name(), Pane: e.Pane, Old: l.session, Trigger: store.TriggerFull, Before: k.Before}
	why, err := e.fire(ctx, w, h, l, l.handoff, m)
	if err != nil || why == "" {
		return err
	}
	return e.skip(ctx, l, m, why, coldOf(why))
}

// warmTurn takes the events of the pane's ping: the agent's, not the
// user's, which change nothing of the pane. kept is the pane's OptKeep.
// ok is false for any other event; another prompt keeps the ping in the
// session, and wrote says so. The caller holds the lock.
func (e *Env) warmTurn(ctx context.Context, a Agent, ev spec.Event, kept string) (ok, wrote bool, err error) {
	wr, warms := a.(spec.Warmer)
	if !warms || ev.By != "" {
		return false, false, nil
	}
	ping := ev.Submitted && spec.PromptKey(ev.Prompt) == spec.PromptKey(wr.WarmPrompt())
	if !ev.Submitted && ev.Kind != spec.TurnEnd {
		return false, false, nil
	}
	k, has := readKeep(kept)
	if !has || k.Kind != keepWarm || ev.SessionID != k.Session || !k.underWay(e.now()) {
		return false, false, nil
	}
	if ev.Submitted && !ping {
		if k.Step != keepIsTyped && k.Step != keepIsAnswered && k.Step != keepIsRewinding || k.Kept {
			return false, false, nil
		}
		k.Kept = true
		return false, true, e.saveKeep(ctx, k)
	}
	if k.Step != keepIsTyped {
		return false, false, nil
	}
	id := cmp.Or(ev.PromptID, noPromptID)
	switch {
	case ping && k.PromptID == "":
		k.PromptID = id
	case ev.Kind == spec.TurnEnd && k.PromptID == id:
		k.Step = keepIsAnswered
	default:
		return false, false, nil
	}
	return true, true, e.saveKeep(ctx, k)
}

// Compact results.
var (
	// ErrAgentBusy is an agent that works, waits on the user, has a
	// draft, or whose session tmux-agent changes now.
	ErrAgentBusy = errors.New("the agent is busy")
	// ErrNotCompacted is a compaction typed that did not end in time.
	ErrNotCompacted = errors.New("the compaction did not end in time")
)

// compactLook is how often Compact reads the transcript for the
// compaction's end.
const compactLook = 250 * time.Millisecond

// Compact compacts the session of the pane's agent its adapter's way, and
// waits for its end until timeout; an agent that does not compact its own
// context moves to a new session, which the pane's watcher takes on.
func (e *Env) Compact(ctx context.Context, timeout time.Duration) error {
	k, c, transcript, err := e.startCompact(ctx, timeout)
	if err != nil || c == nil {
		return err
	}
	tick := time.NewTicker(compactLook)
	defer tick.Stop()
	for {
		if c.Compacted(transcript, time.UnixMilli(k.Typed)) {
			unlock := e.lock(ctx)
			defer unlock()
			if v, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", e.Pane, "#{"+OptKeep+"}"); err != nil {
				return err
			} else if now, ok := readKeep(v); !ok || now.Typed != k.Typed {
				return nil
			}
			if err := e.compacted(ctx, k); err != nil {
				return err
			}
			e.wake(e.Pane, wakeLook)
			return nil
		}
		if !e.now().Before(time.UnixMilli(k.Deadline)) {
			return errors.Join(ErrNotCompacted, e.clearKeep(ctx, k, "not done in "+timeout.String()))
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), e.clearKeep(ctx, k, ""))
		case <-tick.C:
		}
	}
}

// clearKeep clears OptKeep if it still holds k, using a fresh bounded
// context so cleanup runs even after ctx is canceled. When why is
// non-empty it logs compactFailed under the same lock.
func (e *Env) clearKeep(ctx context.Context, k keep, why string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	defer e.lock(ctx)()
	if why != "" {
		e.logKeep(k, compactFailed, why)
	}
	v, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", e.Pane, "#{"+OptKeep+"}")
	if err != nil {
		return err
	}
	if now, ok := readKeep(v); !ok || now.Typed != k.Typed {
		return nil
	}
	if err := e.paneOpts(ctx, map[string]string{OptKeep: ""}); err != nil {
		return err
	}
	e.wake(e.Pane, wakeLook)
	return nil
}

// startCompact types the compaction in, under the lock; c is nil when the
// pane's agent moves instead.
func (e *Env) startCompact(ctx context.Context, timeout time.Duration) (k keep, c spec.Compactor, transcript string, err error) {
	defer e.lock(ctx)()
	l, err := e.readLive(ctx)
	if err != nil {
		return keep{}, nil, "", err
	}
	tree := proc.ProcessTree()
	pid := 0
	if l.session != "" && tree != nil {
		pid = proc.FirstAgentBelow(l.panePid, e.Registry.ProcessNames(), tree)
	}
	if pid <= 0 {
		return keep{}, nil, "", ErrNoAgentRuns
	}
	return e.compactNow(ctx, &watchState{a: e.Registry.Get(l.agent), process: pid}, l, timeout)
}

// compactNow types in the compaction of w's agent, or starts its move. The
// caller holds the lock.
func (e *Env) compactNow(ctx context.Context, w *watchState, l live, timeout time.Duration) (k keep, c spec.Compactor, transcript string, err error) {
	a := w.a
	if l.inTurn() || l.held || e.busy(l) {
		return keep{}, nil, "", ErrAgentBusy
	}
	if c, ok := a.(spec.Compactor); ok {
		l.handoff.timeout = timeout
		var why string
		k, why, err = e.startKeep(ctx, w, l, keep{Kind: keepCompact, ByCommand: true, Before: e.contextOf(a, l)}, c.CompactInput())
		if err != nil {
			return keep{}, nil, "", err
		}
		if why != "" {
			return keep{}, nil, "", fmt.Errorf("%w: %s", ErrAgentBusy, why)
		}
		return k, c, l.transcript, nil
	}
	h, ok := a.(spec.Handoffer)
	if !ok {
		return keep{}, nil, "", fmt.Errorf("%s keeps no context of its own and does not move", a.Name())
	}
	m := move{Version: moveVersion, Agent: a.Name(), Pane: e.Pane, Old: l.session, Trigger: store.TriggerFull, Before: e.contextOf(a, l)}
	why, err := e.fire(ctx, w, h, l, l.handoff, m)
	if err != nil {
		return keep{}, nil, "", err
	}
	if why != "" {
		return keep{}, nil, "", fmt.Errorf("%w: %s", ErrAgentBusy, why)
	}
	e.wake(e.Pane, wakeLook) // its watcher takes the move on
	return keep{}, nil, "", nil
}
