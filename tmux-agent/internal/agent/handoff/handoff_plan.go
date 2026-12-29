package handoff

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// What the moves, pings and compactions decide, from values alone: nothing
// here reads the agent, tmux, a file or the clock.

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

const (
	// hookGrace is how long a hook has, once the agent's own file tells
	// what it would: the new session's start, the handoff turn's end.
	hookGrace = 3 * time.Second
	// waitLookEvery is how often what waits on the user looks again: a
	// client that leaves the pane for another window or session, or
	// detaches, sends no hook the watcher hears, nor does a mode's end.
	waitLookEvery = 10 * time.Second
)

const (
	defaultWarmEvery = 40 * time.Minute
	// warmHorizon is how long the cache of an agent that tells no expiry
	// counts as warm after its last read: agy's kept 82% of returns at
	// 30-60 min, 42% past an hour (Dec 2026).
	warmHorizon    = time.Hour
	defaultWarmMin = 40_000
	// ModeMove, the value of OptHandoff, moves a session where the
	// agent's own ways would keep it.
	ModeMove = "move"
	// OptionOff turns an option off. As the value of optWarmFor it keeps no
	// session warm, as 0 does; any other value of OptHandoff is on.
	OptionOff = "off"
)

// What a keep record is of.
const (
	keepWarm    = "warm"
	keepCompact = "compact"
)

// The steps of a keep record.
const (
	keepIsTyped     = "typed"     // the ping or the compaction is typed in
	keepIsAnswered  = "answered"  // the ping's turn ended
	keepIsRewinding = "rewinding" // the rewind is typed in
	keepIsLeaving   = "leaving"   // the rewind was closed again: a prompt came after the ping
	keepIsClearing  = "clearing"  // the rewind put the ping back in the input box
	keepIsDone      = "done"      // a compaction that ended
)

// keep is the record of a ping or compaction.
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

// The steps of a move.
const (
	moveTyped     = "typed"     // the handoff prompt is typed, its turn runs
	movePreparing = "preparing" // the new session is made, or waits for the switch
	moveSwitching = "switching" // the switch is typed, the pane not yet seen in the new session
	moveMoved     = "moved"     // in the new session, until its first prompt
	moveOver      = "over"      // in the new session
	moveStopped   = "stopped"   // the pane stays in the old session
	moveLost      = "lost"      // the switch was not seen: it can still come
)

// move is the record.
type move struct {
	Version  int    `json:"version"`
	Step     string `json:"step"`
	Deadline int64  `json:"deadline"` // of the step, unix ms
	Pane     string `json:"pane"`
	// The agent's process, and its start time.
	Pid   int    `json:"pid"`
	Start string `json:"start"`
	// The old session.
	Old           string `json:"old"`
	OldTranscript string `json:"old_transcript"`
	Cwd           string `json:"cwd"`
	// The handoff prompt: its text, when it was typed (unix ms), and the
	// agent's id of it, once its hook ran.
	Prompt   string `json:"prompt"`
	Typed    int64  `json:"typed"`
	PromptID string `json:"prompt_id,omitempty"`
	// The turn's last message, when it came (unix ms), and the session's
	// jobs then.
	Answer   string     `json:"answer,omitempty"`
	Answered int64      `json:"answered,omitempty"`
	Jobs     []spec.Job `json:"jobs,omitempty"`
	// The new session, named before it is made, and what it holds.
	New           string `json:"new,omitempty"`
	NewTranscript string `json:"new_transcript,omitempty"`
	Text          string `json:"text,omitempty"`
	// What is known of the new session's jobs after the move.
	NewJobs   []spec.Job `json:"new_jobs,omitempty"`
	JobsAfter bool       `json:"jobs_after,omitempty"`
	Why       string     `json:"why,omitempty"` // of a stop
	// For the handoff log: the agent, what fired the move, the context in
	// tokens then, and whether the end of the new session's first turn is
	// logged.
	Agent   string `json:"agent,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	Before  int64  `json:"before,omitempty"`
	Told    bool   `json:"told,omitempty"`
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

func (p armedPlan) trigger() string {
	if p.full {
		return store.TriggerFull
	}
	return store.TriggerIdle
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
