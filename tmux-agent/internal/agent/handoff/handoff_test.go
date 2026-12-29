package handoff

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// lateCall is an agent that writes its turn's last call right after the
// first read of its transcript; the call before it is of two hours ago.
type lateCall struct {
	spec.Generic
	spec.Handoffer
	reads  *int
	called time.Time // when the turn's last call was
}

const (
	lateBefore = 200_000 // the context of the call before
	lateAfter  = 30_000
)

func (a lateCall) written() bool { *a.reads++; return *a.reads > 1 }

func (a lateCall) CacheExpiry(string) (last, expiry time.Time, short, ok bool) {
	last = a.called
	if !a.written() {
		last = last.Add(-2 * time.Hour)
	}
	return last, last.Add(time.Hour), false, true
}

func (a lateCall) LastCallWritten(string, time.Time) bool { return a.written() }

func (a lateCall) ContextUsed(string) (used int64, model string, ok bool) {
	if !a.written() {
		return lateBefore, "", true
	}
	return lateAfter, "", true
}

func (lateCall) ContextLimit(string, string, string, int64, func(string) string) int64 {
	return 400_000
}

// A turn's last call can be written while a look reads the transcript: what
// the look does comes from that call, or waits for the next look.
func TestCallWrittenDuringALook(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	called := time.Now().Truncate(time.Second)
	lateEnv := func(t *testing.T) (*Env, lateCall) {
		t.Helper()
		dir := t.TempDir()
		return newEnv(s.Client, pane, dir, func() time.Time { return called }), lateCall{Generic: "fakeagent", reads: new(int), called: called}
	}
	logged := func(t *testing.T, e *Env) []store.Handoff {
		t.Helper()
		rows, err := store.ReadRows[store.Handoff](filepath.Join(e.Store.Dir, "handoffs.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	t.Run("the time a move fires", func(t *testing.T) {
		e, a := lateEnv(t)
		s.MustTmux(t, "set-option", "-p", "-t", pane, OptHandoff, "on", ";", "set-option", "-p", "-t", pane, OptArmed, "1")
		want := strconv.FormatInt(called.Add(time.Hour-defaultLead).Unix(), 10)
		for range 2 { // the write of the call has the watcher look again
			l, err := e.Host.Live(context.Background(), e.Pane)
			if err != nil {
				t.Fatal(err)
			}
			l.Session = "s-1"
			if err := e.armed(context.Background(), lookAt(a, 0), a, l); err != nil {
				t.Fatal(err)
			}
		}
		if got := s.Display(t, pane, "#{"+OptArmed+"} #{"+attention.OptHandoffAt+"}"); got != "1 "+want {
			t.Errorf("armed and fires at: %q, want %q", got, "1 "+want)
		}
		if got := logged(t, e); len(got) > 0 {
			t.Errorf("logged %+v, want no skip", got)
		}
	})

	t.Run("the context after a move", func(t *testing.T) {
		e, a := lateEnv(t)
		m := move{Version: moveVersion, Step: moveOver, Pane: pane, Old: "s-1", New: "s-2"}
		for range 2 {
			if err := e.firstTurnOver(a, Live{Session: "s-2"}, m, false); err != nil {
				t.Fatal(err)
			}
			if len(logged(t, e)) > 0 {
				break
			}
		}
		if got := logged(t, e); len(got) != 1 || got[0].After != lateAfter {
			t.Errorf("logged %+v, want one line with the context %d", got, lateAfter)
		}
	})

	// A look acts on the options of the moment it read the pane: a lead
	// set after that read waits for the next look.
	t.Run("options set during a look", func(t *testing.T) {
		e, a := lateEnv(t)
		s.MustTmux(t, "set-option", "-p", "-t", pane, OptHandoff, "on", ";", "set-option", "-p", "-t", pane, OptArmed, "1",
			";", "set-option", "-p", "-t", pane, optHandoffLead, "1m")
		l, err := e.Host.Live(context.Background(), e.Pane)
		if err != nil {
			t.Fatal(err)
		}
		l.Session = "s-1"
		s.MustTmux(t, "set-option", "-p", "-t", pane, optHandoffLead, "1h") // a move fires at once
		for range 2 {
			if err := e.armed(context.Background(), lookAt(a, 0), a, l); err != nil {
				t.Fatal(err)
			}
		}
		want := strconv.FormatInt(called.Add(time.Hour-time.Minute).Unix(), 10)
		if got := s.Display(t, pane, "#{"+attention.OptHandoffAt+"}"); got != want {
			t.Errorf("fires at %q, want %q: the lead of the look's moment", got, want)
		}
		if got := logged(t, e); len(got) > 0 {
			t.Errorf("logged %+v, want nothing", got)
		}
	})
}

// coldAt is an agent whose last call was requested at called; its cache
// lasts an hour.
type coldAt struct {
	spec.Generic
	spec.Handoffer
	called time.Time
}

func (a coldAt) CacheExpiry(string) (last, expiry time.Time, short, ok bool) {
	return a.called, a.called.Add(time.Hour), false, true
}

func (coldAt) LastCallWritten(string, time.Time) bool { return true }

func (coldAt) BackgroundWork(int, string, func(string) string) bool { return false }

// With no lead set, an idle move fires 3 minutes before the cache goes
// cold. The fire's first step finds no agent process (the watch state has
// none) and logs that skip: the look that logs it is the one that fired.
func TestIdleMoveDefaultLead(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
	called := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.MustTmux(t, "set-option", "-p", "-t", pane, OptHandoff, "on", ";", "set-option", "-p", "-t", pane, OptArmed, "1")
	now := called
	e := newEnv(s.Client, pane, t.TempDir(), func() time.Time { return now })
	a := coldAt{Generic: "fakeagent", called: called}
	look := func(t *testing.T, at time.Time) []store.Handoff {
		t.Helper()
		now = at
		l, err := e.Host.Live(context.Background(), e.Pane)
		if err != nil {
			t.Fatal(err)
		}
		l.Session = "s-1"
		if err := e.armed(context.Background(), lookAt(a, 0), a, l); err != nil {
			t.Fatal(err)
		}
		rows, err := store.ReadRows[store.Handoff](filepath.Join(e.Store.Dir, "handoffs.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	fire := called.Add(57 * time.Minute)
	if got := look(t, fire.Add(-time.Second)); len(got) > 0 {
		t.Errorf("at 12:56:59: logged %+v, want no fire yet", got)
	}
	if got, want := s.Display(t, pane, "#{"+attention.OptHandoffAt+"}"), strconv.FormatInt(fire.Unix(), 10); got != want {
		t.Errorf("fires at %q, want %q (12:57:00)", got, want)
	}
	if got := look(t, fire); len(got) != 1 || got[0].Why != "the agent is gone" {
		t.Errorf("at 12:57:00: logged %+v, want the fire's skip", got)
	}
}

// A lead of the cache's whole hour fires a move at the look of the turn's
// end, at the moment of its last call already: the handoff tests set it so
// that no move waits. One a second short waits that second. The fire's
// first step finds no agent process and logs that skip.
func TestIdleMoveLeadOfTheHour(t *testing.T) {
	t.Parallel()
	called := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		lead string
		fire time.Time
	}{
		{"1h", called},
		{"59m59s", called.Add(time.Second)},
	} {
		t.Run(tc.lead, func(t *testing.T) {
			t.Parallel()
			s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
			pane := s.Display(t, "proj-a:0.0", "#{pane_id}")
			s.MustTmux(t, "set-option", "-p", "-t", pane, OptHandoff, "on", ";", "set-option", "-p", "-t", pane, OptArmed, "1",
				";", "set-option", "-p", "-t", pane, optHandoffLead, tc.lead)
			now := called
			e := newEnv(s.Client, pane, t.TempDir(), func() time.Time { return now })
			a := coldAt{Generic: "fakeagent", called: called}
			for _, at := range []time.Time{called, called.Add(time.Second)} {
				now = at
				l, err := e.Host.Live(context.Background(), e.Pane)
				if err != nil {
					t.Fatal(err)
				}
				l.Session = "s-1"
				if err := e.armed(context.Background(), lookAt(a, 0), a, l); err != nil {
					t.Fatal(err)
				}
				rows, err := store.ReadRows[store.Handoff](filepath.Join(e.Store.Dir, "handoffs.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				fired := len(rows) == 1 && rows[0].Why == "the agent is gone"
				if want := !at.Before(tc.fire); fired != want || len(rows) > 1 {
					t.Fatalf("at the call +%v: logged %+v, want a fire: %v", at.Sub(called), rows, want)
				}
				if fired {
					break
				}
			}
		})
	}
}

// TestHandoffOnUnlessOff: auto-handoff (warm, compact, move) runs unless the
// option says off; unset is on.
func TestHandoffOnUnlessOff(t *testing.T) {
	for _, tc := range []struct {
		value string
		on    bool
	}{
		{"", true},
		{"on", true},
		{ModeMove, true},
		{"off", false},
	} {
		t.Run("value="+tc.value, func(t *testing.T) {
			f := make([]string, OptsFields)
			f[0] = tc.value
			if got := ParseHandoffOpts(f).On; got != tc.on {
				t.Errorf("@agent_handoff %q: on = %v, want %v", tc.value, got, tc.on)
			}
		})
	}
}

type notReadyKeeper struct{ keeper }

func (notReadyKeeper) Ready(int, string, string, func(string) string) bool { return false }

// armed measures how long the agent process has been up against Env.Now,
// not wall-clock time.
func TestArmedStartTimeUsesEnvNow(t *testing.T) {
	t.Parallel()
	now := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	_, e := keepPane(t, now)
	a := notReadyKeeper{keeper{Generic: "fakeagent", expiry: now.Add(time.Minute)}}
	l := liveNow(t, e, a, "40", now.Add(-time.Minute))
	for _, tc := range []struct {
		name      string
		processAt time.Time
		wantNext  time.Duration
	}{
		{"within StartTime", now.Add(-time.Second), PauseRetry},
		{"past StartTime", now.Add(-StartTime), waitLookEvery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := lookAt(a, os.Getpid())
			w.ProcessAt = tc.processAt
			if err := e.armed(context.Background(), w, a, l); err != nil {
				t.Fatal(err)
			}
			if w.next != tc.wantNext {
				t.Errorf("next = %v, want %v", w.next, tc.wantNext)
			}
		})
	}
}

// What an armed pane's time brings: a full context is compacted by an agent
// that compacts, an idle session of an agent that keeps warm gets a ping,
// and every other one moves, as all do with @agent_handoff move.
func TestPlanArmed(t *testing.T) {
	t.Parallel()
	ended := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	compacted, err := json.Marshal(keep{Kind: keepCompact, Step: keepIsDone, Typed: ended.Add(time.Second).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		a       spec.Agent
		mode    string
		context string
		keep    string
		want    armedPlan
		trigger string
	}{
		{"neither, idle", keeper{}, "", "40", "", armedPlan{}, store.TriggerIdle},
		{"neither, full", keeper{}, "", "95", "", armedPlan{full: true}, store.TriggerFull},
		{"warms, idle", warmer{}, "", "40", "", armedPlan{pings: true, keeps: true}, store.TriggerIdle},
		{"warms, full", warmer{}, "", "95", "", armedPlan{full: true}, store.TriggerFull},
		{"compacts, idle", compacter{}, "", "40", "", armedPlan{}, store.TriggerIdle},
		{"compacts, full", compacter{}, "", "95", "", armedPlan{full: true, keeps: true}, store.TriggerFull},
		{"compacts, full at the default share", compacter{}, "", strconv.Itoa(defaultFull), "", armedPlan{full: true, keeps: true}, store.TriggerFull},
		{"compacts, compacted since the turn's end", compacter{}, "", "95", string(compacted), armedPlan{}, store.TriggerIdle},
		{"warms, idle, move", warmer{}, ModeMove, "40", "", armedPlan{}, store.TriggerIdle},
		{"compacts, full, move", compacter{}, ModeMove, "95", "", armedPlan{full: true}, store.TriggerFull},
		{"no share read", warmer{}, "", "", "", armedPlan{pings: true, keeps: true}, store.TriggerIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := make([]string, OptsFields)
			f[0] = tc.mode
			l := Live{Opts: ParseHandoffOpts(f), Context: tc.context, Keep: tc.keep, TurnEnded: ended}
			got := evalArmedPolicy(capsOf(tc.a), l)
			if got != tc.want {
				t.Errorf("plan = %+v, want %+v", got, tc.want)
			}
			if got.trigger() != tc.trigger {
				t.Errorf("trigger = %q, want %q", got.trigger(), tc.trigger)
			}
		})
	}
}

// What the user's keys or a mode keep off is tried again; any other reason
// is not.
func TestRetryIn(t *testing.T) {
	t.Parallel()
	now := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	e := &Env{}
	w := lookAt(keeper{}, 0)
	for _, tc := range []struct {
		why   string
		pings bool
		want  time.Duration
	}{
		{WhyKeys, false, PauseRetry},
		{WhyKeys, true, PauseRetry},
		{WhyMode, true, waitLookEvery},
		{WhyMode, false, 0},
		{"the agent is working", true, 0},
	} {
		got, err := e.retryIn(context.Background(), w, tc.why, tc.pings, now)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("retryIn(%q, pings=%v) = %v, want %v", tc.why, tc.pings, got, tc.want)
		}
	}
}

// A handoff's block ends at its first bare ~~~ line, so the end of a fence
// nested in it cuts it short: what the answer holds after the block's end
// shows that, and nothing of such an answer is taken.
func TestHandoffBlock(t *testing.T) {
	t.Parallel()
	const goesOn = "the answer goes on after its handoff block"
	for _, tc := range []struct {
		name, text, want, err string
	}{
		{name: "the block alone", text: "~~~handoff\nGoal: proj-a.\n~~~", want: "Goal: proj-a."},
		{name: "text before it, blank lines after", text: "Here it is.\n\n~~~handoff\nGoal: proj-a.\n~~~\n\n  \n", want: "Goal: proj-a."},
		{name: "a nested fence", text: "~~~handoff\nGoal: proj-a.\n~~~sh\nls\n~~~\nNext: proj-b.\n~~~", err: goesOn},
		{name: "a nested fence at its end", text: "~~~handoff\nGoal: proj-a.\n~~~sh\nls\n~~~\n~~~", err: goesOn},
		{name: "a nested fence with no name", text: "~~~handoff\nGoal: proj-a.\n~~~\nls\n~~~\nNext: proj-b.\n~~~", err: goesOn},
		{name: "text after it", text: "~~~handoff\nGoal: proj-a.\n~~~\nThat is all.", err: goesOn},
		{name: "two blocks", text: "~~~handoff\nGoal: proj-a.\n~~~\n~~~handoff\nGoal: proj-b.\n~~~", err: "the answer has 2 handoff blocks"},
		{name: "a second block with no end", text: "~~~handoff\nGoal: proj-a.\n~~~\n~~~handoff\nGoal: proj-b.", err: goesOn},
		{name: "a second block with no end and no body", text: "~~~handoff\nGoal: proj-a.\n~~~\n~~~handoff", err: goesOn},
		{name: "no block", text: "No block here.", err: "the answer has no handoff block"},
		{name: "a block with no end", text: "~~~handoff\nGoal: proj-a.", err: "the answer has no handoff block"},
		{name: "an empty block", text: "~~~handoff\n\n~~~", err: "the handoff block is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := handoffBlock(tc.text)
			if msg := errText(err); got != tc.want || msg != tc.err {
				t.Errorf("handoffBlock(%q) = %q, %q; want %q, %q", tc.text, got, msg, tc.want, tc.err)
			}
		})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// An agent that tells of no status file counts as idle.
func TestIdleWithNoStatusFile(t *testing.T) {
	t.Parallel()
	e := &Env{Getenv: func(string) string { return "" }}
	if !e.idle(context.Background(), lookAt(statusless{}, os.Getpid()), Live{Session: "s-1"}) {
		t.Error("idle = false, want true")
	}
}

type statusless struct{ spec.Generic }

func (statusless) StatusFile(int, func(string) string) string { return "" }

func (statusless) IdleSince(context.Context, int, string, func(string) string) (time.Time, bool) {
	return time.Time{}, false
}
