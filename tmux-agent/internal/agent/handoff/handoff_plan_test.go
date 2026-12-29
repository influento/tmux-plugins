package handoff

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// noon is the moment the plans are made at.
var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func TestParseHandoffOpts(t *testing.T) {
	t.Parallel()
	unset := Opts{
		On: true, lead: 3 * time.Minute, timeout: 5 * time.Minute, full: 90, min: 120_000,
		warmMin: 40_000, warmEvery: 40 * time.Minute,
	}
	for _, tc := range []struct {
		name string
		f    []string
		want Opts
	}{
		{"all unset", make([]string, OptsFields), unset},
		{
			"all set",
			[]string{"move", "10m", "90s", "80", "5000", "go on", "1700000000", "14h", "0", "20m"},
			Opts{
				On: true, Mode: "move", lead: 10 * time.Minute, timeout: 90 * time.Second, full: 80, min: 5000, prompt: "go on",
				at: "1700000000", warmFor: 14 * time.Hour, warmForSet: true, warmMin: 0, warmEvery: 20 * time.Minute,
			},
		},
		{"unreadable values are the defaults", []string{"", "soon", "-1m", "0", "-1", "", "", "long", "x", "0s"}, unset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ParseHandoffOpts(tc.f); got != tc.want {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestWarmForOf(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		value string
		want  time.Duration
		set   bool
	}{
		{"", 0, false},
		{"off", 0, true},
		{"0", 0, true},
		{"0s", 0, true},
		{"14h", 14 * time.Hour, true},
		{"a day", 0, false},
	} {
		if d, ok := warmForOf(tc.value); d != tc.want || ok != tc.set {
			t.Errorf("warmForOf(%q) = %v, %v; want %v, %v", tc.value, d, ok, tc.want, tc.set)
		}
	}
}

// The pings count from the last real turn, or from a ping since that stays
// in the session.
func TestWarmBase(t *testing.T) {
	t.Parallel()
	record := func(k keep) string {
		b, err := json.Marshal(k)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	ping := noon.Add(40 * time.Minute)
	for _, tc := range []struct {
		name string
		l    Live
		want time.Time
	}{
		{"neither", Live{}, time.Time{}},
		{"a turn", Live{TurnEnded: noon}, noon},
		{"a ping since", Live{TurnEnded: noon, Keep: record(keep{Kind: keepWarm, Step: keepIsDone, Typed: ping.UnixMilli()})}, ping},
		{"a ping before", Live{TurnEnded: ping, Keep: record(keep{Kind: keepWarm, Step: keepIsDone, Typed: noon.UnixMilli()})}, ping},
	} {
		if got := warmBase(tc.l); !got.Equal(tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEvalCacheDue(t *testing.T) {
	t.Parallel()
	expiry := noon.Add(time.Hour)
	const at = "1767358620" // 12:57, 3 minutes before the expiry
	warms := agentCaps{hands: true, warms: true}
	for _, tc := range []struct {
		name string
		caps agentCaps
		mode string
		full bool
		now  time.Time
		at   string
		wait time.Duration
		cold bool
	}{
		{name: "before the time", now: noon, at: at, wait: 57 * time.Minute},
		{name: "at the time", now: noon.Add(57 * time.Minute), at: at},
		{name: "full, before the time", full: true, now: noon, at: at},
		{name: "at the expiry", now: expiry, at: at, cold: true},
		{name: "a ping shows no time", caps: warms, now: noon, wait: 57 * time.Minute},
		{name: "one that warms, set to move", caps: warms, mode: ModeMove, now: noon, at: at, wait: 57 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := evalCacheDue(tc.caps, Opts{Mode: tc.mode, lead: 3 * time.Minute}, tc.full, expiry, tc.now)
			if got.at != tc.at || got.wait != tc.wait || got.due.cold != tc.cold {
				t.Errorf("at %q, wait %v, cold %v; want %q, %v, %v", got.at, got.wait, got.due.cold, tc.at, tc.wait, tc.cold)
			}
			if !got.due.expiry.Equal(expiry) || !got.due.fire.Equal(noon.Add(57*time.Minute)) {
				t.Errorf("due %+v", got.due)
			}
		})
	}
}

func TestEvalPingDue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		idle time.Duration
		wait time.Duration
		cold bool
	}{
		{"at the turn's end", 0, 40 * time.Minute, false},
		{"a second early", 40*time.Minute - time.Second, time.Second, false},
		{"at its time", 40 * time.Minute, 0, false},
		{"after an hour", time.Hour, 0, true},
	} {
		due, wait := evalPingDue(noon, 40*time.Minute, noon.Add(tc.idle))
		if wait != tc.wait || due.cold != tc.cold || !due.expiry.Equal(noon.Add(time.Hour)) {
			t.Errorf("%s: wait %v, due %+v; want %v, cold %v", tc.name, wait, due, tc.wait, tc.cold)
		}
	}
}

func TestEvalHindrance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		l     Live
		stays bool
		want  string // every one passes by itself
	}{
		{"idle", Live{Flag: attention.Done}, false, ""},
		{"in a turn", Live{Flag: attention.Working, InTurn: true}, true, "the agent is working"},
		{"a subagent, for a ping too", Live{Subagents: []string{"a"}}, true, "subagents run"},
		{"tasks, a move", Live{Held: true, HeldBy: HeldTasks}, false, "background jobs run"},
		{"tasks, a ping", Live{Held: true, HeldBy: HeldTasks}, true, ""},
		{"nested runs", Live{Nested: []string{"a"}}, true, "nested runs run"},
		{"held by Stop hooks", Live{Held: true, HeldBy: heldHooks}, true, "nested runs run"},
	} {
		why, passes := evalHindrance(tc.l, tc.stays)
		if why != tc.want || passes != (tc.want != "") {
			t.Errorf("%s: %q, passes %v; want %q", tc.name, why, passes, tc.want)
		}
	}
}

func TestEvalRetryDelay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		why          string
		pings, draft bool
		up           time.Duration
		want         time.Duration
	}{
		{name: "a draft", why: WhyReady, draft: true, want: 0},
		{name: "an agent that starts", why: WhyReady, up: 9 * time.Second, want: time.Second},
		{name: "a dialog", why: WhyReady, up: 10 * time.Second, want: 10 * time.Second},
		{name: "keys", why: WhyKeys, want: time.Second},
		{name: "a mode, for a ping", why: WhyMode, pings: true, want: 10 * time.Second},
		{name: "a mode, for a move", why: WhyMode, want: 0},
		{name: "any other", why: "the agent is gone", pings: true, want: 0},
	} {
		if got := evalRetryDelay(tc.why, tc.pings, tc.draft, tc.up); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEvalTurnOver(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		idle   bool
		idleAt time.Time
		want   turnOverPlan
	}{
		{"works", false, noon.Add(-time.Minute), turnOverPlan{}},
		{"idle, first seen", true, time.Time{}, turnOverPlan{idleAt: noon, wait: 3 * time.Second}},
		{"idle, its hook can still come", true, noon.Add(-2 * time.Second), turnOverPlan{idleAt: noon.Add(-2 * time.Second), wait: time.Second}},
		{"idle long enough", true, noon.Add(-3 * time.Second), turnOverPlan{over: true}},
	} {
		if got := evalTurnOver(tc.idle, tc.idleAt, noon); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestEvalSwitching(t *testing.T) {
	t.Parallel()
	const before, after, other = "s-1", "s-2", "s-3"
	for _, tc := range []struct {
		name        string
		inNow, held string
		known       bool
		left        time.Duration
		arrivedAt   time.Time
		want        switchPlan
	}{
		{name: "its start hook ran", inNow: after, held: after, known: true, want: switchPlan{act: switchArrived}},
		{name: "there, no hook yet", inNow: after, held: before, known: true, want: switchPlan{act: switchWaits, arrivedAt: noon, wait: 3 * time.Second}},
		{name: "there, the hook failed", inNow: after, held: before, known: true, arrivedAt: noon.Add(-3 * time.Second), want: switchPlan{act: switchUnheard}},
		{name: "the user went elsewhere", inNow: other, held: before, known: true, left: time.Second, want: switchPlan{act: switchElsewhere}},
		{name: "still in the old one", inNow: before, held: before, known: true, left: time.Second, want: switchPlan{act: switchWaits, wait: time.Second}},
		{name: "not told", held: before, left: time.Second, want: switchPlan{act: switchWaits, wait: time.Second}},
		{name: "out of time", inNow: before, held: before, known: true, want: switchPlan{act: switchLost}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := move{Old: before, New: after, Deadline: noon.Add(tc.left).UnixMilli()}
			if got := evalSwitching(m, tc.inNow, tc.known, tc.held, tc.arrivedAt, noon); got != tc.want {
				t.Errorf("%+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEvalKeepStep(t *testing.T) {
	t.Parallel()
	all := agentCaps{compacts: true, warms: true, rewinds: true}
	noRewind := agentCaps{warms: true}
	for _, tc := range []struct {
		name string
		caps agentCaps
		k    keep
		gone bool
		over bool // its time
		want keepAct
	}{
		{name: "the agent is gone", caps: all, k: keep{Kind: keepWarm, Step: keepIsTyped}, gone: true, want: keepDrops},
		{name: "a command's, out of time", caps: all, k: keep{Kind: keepCompact, ByCommand: true}, over: true, want: keepDrops},
		{name: "a command's", caps: all, k: keep{Kind: keepCompact, ByCommand: true}, want: keepWaits},
		{name: "a compaction", caps: all, k: keep{Kind: keepCompact}, want: keepCompacts},
		{name: "a compaction, out of time", caps: all, k: keep{Kind: keepCompact}, over: true, want: keepCompacts},
		{name: "a compaction of an agent with none", caps: noRewind, k: keep{Kind: keepCompact}, want: keepNothing},
		{name: "a ping of an agent with none", k: keep{Kind: keepWarm}, want: keepNothing},
		{name: "typed", caps: all, k: keep{Kind: keepWarm, Step: keepIsTyped}, want: keepAwaitsTurn},
		{name: "answered", caps: all, k: keep{Kind: keepWarm, Step: keepIsAnswered}, want: keepRewinds},
		{name: "rewinding", caps: all, k: keep{Kind: keepWarm, Step: keepIsRewinding}, want: keepReadsScreen},
		{name: "clearing", caps: all, k: keep{Kind: keepWarm, Step: keepIsClearing}, want: keepReadsScreen},
		{name: "out of time", caps: all, k: keep{Kind: keepWarm, Step: keepIsRewinding}, over: true, want: keepStops},
		{name: "a prompt after it, typed", caps: all, k: keep{Kind: keepWarm, Step: keepIsTyped, Kept: true}, want: keepPingStays},
		{name: "a prompt after it, answered", caps: all, k: keep{Kind: keepWarm, Step: keepIsAnswered, Kept: true}, want: keepPingStays},
		{name: "a prompt after it, rewinding", caps: all, k: keep{Kind: keepWarm, Step: keepIsRewinding, Kept: true}, want: keepLeavesRewind},
		{name: "leaving, out of time", caps: all, k: keep{Kind: keepWarm, Step: keepIsLeaving, Kept: true}, over: true, want: keepLeavesRewind},
		{name: "no rewind, typed", caps: noRewind, k: keep{Kind: keepWarm, Step: keepIsTyped}, want: keepAwaitsTurn},
		{name: "no rewind, answered", caps: noRewind, k: keep{Kind: keepWarm, Step: keepIsAnswered}, want: keepWarmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			left := time.Minute
			if tc.over {
				left = 0
			}
			if got := evalKeepStep(tc.caps, tc.k, !tc.gone, left); got != tc.want {
				t.Errorf("act %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMoveStepWord(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		step               string
		answered, underWay bool
		want               string
	}{
		{moveTyped, false, true, "writing"},
		{moveTyped, true, true, "checking"},
		{movePreparing, true, true, "checking"},
		{moveSwitching, true, true, "switching"},
		{moveTyped, false, false, ""},
	} {
		if got := moveStepWord(tc.step, tc.answered, tc.underWay); got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
	}
}

func TestColdOf(t *testing.T) {
	t.Parallel()
	for why, want := range map[string]string{
		"": "", WhyReady: "draft", WhyKeys: "typing", WhyMode: "in a mode", "the agent is gone": "not typed",
	} {
		if got := coldOf(why); got != want {
			t.Errorf("coldOf(%q) = %q, want %q", why, got, want)
		}
	}
}
