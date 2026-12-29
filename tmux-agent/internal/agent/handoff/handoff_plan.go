package handoff

import (
	"strconv"
	"strings"
	"time"
)

// What the moves, pings and compactions decide, from values alone: nothing
// here reads the agent, tmux, a file or the clock.

// Opts are the user's options, for the pane.
type Opts struct {
	On            bool
	Mode          string // the value of OptHandoff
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

// ParseHandoffOpts reads the fields of OptsFormat.
func ParseHandoffOpts(f []string) Opts {
	o := Opts{
		On: f[0] != OptionOff, Mode: f[0], lead: Duration(f[1], defaultLead), timeout: Duration(f[2], defaultTimeout),
		full: defaultFull, min: defaultMin, warmMin: defaultWarmMin, prompt: f[5], at: f[6],
		warmEvery: Duration(f[9], defaultWarmEvery),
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

// Duration reads an option's duration (10m, 90s); def when unset or
// unreadable.
func Duration(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

// warmForOf reads a value of optWarmFor: off and 0 are 0; ok is false when
// unset or unreadable.
func warmForOf(v string) (d time.Duration, ok bool) {
	if v == OptionOff {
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
func warmBase(l Live) time.Time {
	base := l.TurnEnded
	if k, ok := readKeep(l.Keep); ok && k.Kind == keepWarm && k.Session == l.Session {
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
	case WhyReady:
		return "draft"
	case WhyKeys:
		return "typing"
	case WhyMode:
		return "in a mode"
	}
	return coldNotTyped
}

// Why the agent takes no text now, for a moment only (Host.TypeIn).
const (
	WhyMode  = "the pane is in a mode"
	WhyReady = "the agent is not idle at an empty input box"
	WhyKeys  = "a key in the pane just now"
)

const (
	// PauseRetry is when a look waits out the pause in the user's keys.
	PauseRetry = time.Second
	// StartTime is how long an agent mostly takes to draw its input box: no
	// event tells of the box, so what waits for it looks again.
	StartTime = 10 * time.Second
)

// agentCaps is what an agent's adapter can do for its context.
type agentCaps struct {
	hands    bool // moves to a new session (spec.Handoffer)
	compacts bool // compacts its own context (spec.Compactor)
	warms    bool // takes a ping that keeps its cache warm (spec.Warmer)
	rewinds  bool // takes a ping back (spec.Rewinder)
}

// armedPlan is what an armed pane's time brings.
type armedPlan struct {
	full  bool // the context is at or above full: at once, a move or a compaction
	pings bool // a ping keeps the idle session's cache warm
	keeps bool // the session stays: a ping or a compaction, no move
}

// evalArmedPolicy tells what the time of the armed pane l brings.
func evalArmedPolicy(c agentCaps, l Live) armedPlan {
	o := l.Opts
	var p armedPlan
	if share, err := strconv.Atoi(l.Context); err == nil && share >= o.full {
		p.full = true
	}
	if k, ok := readKeep(l.Keep); ok && k.Kind == keepCompact && k.Step == keepIsDone && k.Typed >= l.TurnEnded.UnixMilli() {
		p.full = false // compacted since the turn ended: the share read before it can be still the old one
	}
	p.pings = c.warms && !p.full && o.Mode != ModeMove
	p.keeps = o.Mode != ModeMove && ((p.full && c.compacts) || (!p.full && c.warms))
	return p
}

// armedDue is when an armed pane's time comes.
type armedDue struct {
	fire   time.Time // when a move fires; zero when no cache's expiry tells it
	expiry time.Time // when the cache goes cold; zero when nothing tells it
	cold   bool      // the cache went cold
}

// cacheLook is what a look at the cache's expiry brings.
type cacheLook struct {
	due  armedDue
	at   string        // attention.OptHandoffAt; "" for a pane that gets a ping
	wait time.Duration // until the time to act; 0 when it came
}

// evalCacheDue works out from when the cache goes cold, expiry, when the
// armed pane's time comes: at once for a full context.
func evalCacheDue(c agentCaps, o Opts, full bool, expiry, now time.Time) cacheLook {
	fire := expiry.Add(-o.lead)
	look := cacheLook{due: armedDue{fire: fire, expiry: expiry, cold: !now.Before(expiry)}}
	if !c.warms || o.Mode == ModeMove {
		look.at = strconv.FormatInt(fire.Unix(), 10) // the panel shows the time to a move, not to a ping
	}
	if !look.due.cold && !full && now.Before(fire) {
		look.wait = fire.Sub(now)
	}
	return look
}

// evalPingDue is evalCacheDue for an agent that tells no cache's expiry,
// whose session last read its cache at base: wait is how long until the
// next ping, 0 when its time came or the cache went cold.
func evalPingDue(base time.Time, every time.Duration, now time.Time) (due armedDue, wait time.Duration) {
	due.expiry = base.Add(warmHorizon)
	due.cold = !now.Before(due.expiry)
	if fire := base.Add(every); !due.cold && now.Before(fire) {
		wait = fire.Sub(now)
	}
	return due, wait
}

// evalHindrance is why the agent of the pane l may not move now, "" for
// nothing its record tells. passes tells what ends by itself. A ping or
// compaction stays in the session, so the background jobs that a move
// cannot take along keep neither off.
func evalHindrance(l Live, stays bool) (why string, passes bool) {
	switch {
	case l.InTurn:
		return "the agent is " + string(l.Flag), true
	case len(l.Subagents) > 0:
		return "subagents run", true
	case l.tasksHeld() && !stays:
		return "background jobs run", true
	case len(l.Nested) > 0 || (l.Held && !l.tasksHeld()):
		return "nested runs run", true
	}
	return "", false
}

// evalRetryDelay is how long until a look tries again what why keeps off
// for a moment only: the user at the pane, an agent that has not drawn its
// input box, up is how long it runs; 0 for what does not pass, as a draft.
func evalRetryDelay(why string, pings, draft bool, up time.Duration) time.Duration {
	switch {
	case why == WhyReady && draft:
		return 0
	case why == WhyReady && up < StartTime:
		return PauseRetry
	case why == WhyReady:
		return waitLookEvery
	case why == WhyKeys:
		return PauseRetry
	case why == WhyMode && pings:
		return waitLookEvery
	}
	return 0
}

// turnOverPlan is what a look at a handoff turn with no end brings.
type turnOverPlan struct {
	idleAt time.Time     // since when the agent was seen idle; zero while it is not
	wait   time.Duration // for the turn end's hook, which may be on its way
	over   bool          // the turn was cut short
}

// evalTurnOver works out whether a handoff turn is over with no end: the
// agent idles, since hookGrace, after a turn that no hook ended. idleAt is
// the last look's.
func evalTurnOver(idle bool, idleAt, now time.Time) turnOverPlan {
	if !idle {
		return turnOverPlan{}
	}
	if idleAt.IsZero() {
		idleAt = now
	}
	if left := idleAt.Add(hookGrace).Sub(now); left > 0 {
		return turnOverPlan{idleAt: idleAt, wait: left}
	}
	return turnOverPlan{over: true}
}

// switchAct is what a look at a switch typed in does.
type switchAct int

const (
	switchLost      switchAct = iota // it was not seen in its time
	switchArrived                    // the pane is in the new session
	switchWaits                      // not over yet: look again
	switchUnheard                    // the agent is there, and no start hook told
	switchElsewhere                  // the user went to another session
)

// switchPlan is evalSwitching's answer.
type switchPlan struct {
	act       switchAct
	arrivedAt time.Time // when the agent was seen in the new session, its hook not yet
	wait      time.Duration
}

// evalSwitching follows the switch of m by the session the agent's process
// is in, inNow (known tells whether it says), and the one the pane holds.
func evalSwitching(m move, inNow string, known bool, held string, arrivedAt, now time.Time) switchPlan {
	left := time.UnixMilli(m.Deadline).Sub(now)
	switch {
	case known && inNow == m.New:
		if held == m.New {
			return switchPlan{act: switchArrived, arrivedAt: arrivedAt}
		}
		if arrivedAt.IsZero() {
			arrivedAt = now
		}
		if grace := arrivedAt.Add(hookGrace).Sub(now); grace > 0 {
			return switchPlan{act: switchWaits, arrivedAt: arrivedAt, wait: grace}
		}
		return switchPlan{act: switchUnheard}
	case known && inNow != m.Old:
		return switchPlan{act: switchElsewhere, arrivedAt: arrivedAt}
	case left > 0:
		return switchPlan{act: switchWaits, arrivedAt: arrivedAt, wait: left}
	}
	return switchPlan{act: switchLost, arrivedAt: arrivedAt}
}

// keepAct is what a look at a ping or compaction under way does.
type keepAct int

const (
	keepNothing      keepAct = iota // the agent does not know this record
	keepDrops                       // its agent or its command ended: the record goes
	keepWaits                       // the command that waits on the compaction ends it
	keepCompacts                    // looks whether the compaction ended
	keepLeavesRewind                // closes the rewind of a ping a prompt came after
	keepStops                       // the time is over: the warming stops
	keepPingStays                   // a prompt came after the ping: no rewind
	keepAwaitsTurn                  // the ping's turn end
	keepWarmed                      // answered, and no rewind takes the ping back
	keepRewinds                     // answered: the rewind is typed in
	keepReadsScreen                 // the rewind goes on by what the screen shows
)

// evalKeepStep tells what the record k, whose agent process runs (alive)
// and whose time is over in left, needs at a look.
func evalKeepStep(c agentCaps, k keep, alive bool, left time.Duration) keepAct {
	switch {
	case !alive || k.ByCommand && left <= 0:
		return keepDrops
	case k.Kind == keepCompact && !c.compacts, k.Kind != keepCompact && !c.warms:
		return keepNothing
	case k.Kind == keepCompact && k.ByCommand:
		return keepWaits
	case k.Kind == keepCompact:
		return keepCompacts
	case k.Kept && c.rewinds && (k.Step == keepIsRewinding || k.Step == keepIsLeaving):
		return keepLeavesRewind
	case left <= 0:
		return keepStops
	case k.Kept && (k.Step == keepIsTyped || k.Step == keepIsAnswered):
		return keepPingStays
	case k.Step == keepIsTyped, !c.rewinds && k.Step != keepIsAnswered:
		return keepAwaitsTurn
	case !c.rewinds:
		return keepWarmed
	case k.Step == keepIsAnswered:
		return keepRewinds
	}
	return keepReadsScreen
}

// moveStepWord is the step of a move in a word for the panel; "" for one
// not under way.
func moveStepWord(step string, answered, underWay bool) string {
	switch {
	case !underWay:
		return ""
	case step == moveTyped && !answered:
		return "writing"
	case step == moveSwitching:
		return "switching"
	}
	return "checking"
}

// fiveHour is the use of the 5-hour limit, in percent, in usage, the
// pane's last reading; ok is false for none, and for one whose window is
// over by now.
func fiveHour(usage string, now time.Time) (used float64, ok bool) {
	five, _, _ := strings.Cut(usage, " ")
	text, resets, timed := strings.Cut(five, "@")
	used, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, false // "-": not told
	}
	if timed {
		at, err := strconv.ParseInt(resets, 10, 64)
		if err != nil || !now.Before(time.Unix(at, 0)) {
			return 0, false
		}
	}
	return used, true
}
