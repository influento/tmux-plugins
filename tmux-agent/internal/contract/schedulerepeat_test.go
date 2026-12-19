package contract

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// theSchedule is the one schedule there is.
func (e *env) theSchedule(t *testing.T) store.Schedule {
	t.Helper()
	scs, err := e.store().Schedules()
	if err != nil || len(scs) != 1 {
		t.Fatalf("schedules %+v, %v; want one", scs, err)
	}
	return scs[0]
}

// makeDue moves the times of the one schedule back, so that it was due two
// and a half days ago.
func (e *env) makeDue(t *testing.T) {
	t.Helper()
	sc := e.theSchedule(t)
	back := sc.Due - time.Now().Unix() + int64((60 * time.Hour).Seconds())
	sc.Due -= back
	sc.First -= back
	if err := e.store().SaveSchedule(sc); err != nil {
		t.Fatal(err)
	}
}

// waitAhead waits until the schedule's prompt arrived: its next time is
// ahead.
func (e *env) waitAhead(t *testing.T) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, "the next time", func() bool { return e.theSchedule(t).Due > time.Now().Unix() })
}

// A repeating schedule goes on after its prompt; what was missed goes in
// once, and a run by hand changes none of its times.
func TestScheduleRepeats(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	h := startBoxed(t, e, "proj-b")
	id := scheduleID.FindString(e.schedule(t, "add", "--at", "+0m", "--every", "1d", "--to", "proj-b", "Check it"))
	want := func(when string, n int) {
		t.Helper()
		e.waitAhead(t)
		if got := h.times("Check it"); got != n {
			t.Errorf("%s: the agent got the prompt %d times, want %d", when, got, n)
		}
	}
	first := e.theSchedule(t).Due
	e.schedule(t, "look")
	want("the first time", 1)
	if got := e.theSchedule(t).Due; time.Unix(got, 0) != time.Unix(first, 0).AddDate(0, 0, 1) {
		t.Errorf("after %v the next time is %v, not a day later", time.Unix(first, 0), time.Unix(got, 0))
	}
	if list := e.schedule(t, "list"); !strings.Contains(list, "every 1d") {
		t.Errorf("the list does not tell that it repeats:\n%s", list)
	}
	e.makeDue(t)
	e.schedule(t, "look")
	e.schedule(t, "look")
	want("after missed ones", 2)
	next := e.theSchedule(t).Due
	e.schedule(t, "run", id)
	want("run by hand", 3)
	if got := e.theSchedule(t).Due; got != next {
		t.Errorf("run moved the next time from %v to %v", time.Unix(next, 0), time.Unix(got, 0))
	}
	e.schedule(t, "rm", id)
	for _, every := range []string{"1", "0d", "day", "1.5h", "-1d"} {
		if _, stderr, code := e.tmuxAgent(t, "schedule", "add", "--at", "+0m", "--every", every, "--to", "proj-b", "Check it"); code != 2 {
			t.Errorf("--every %s: exit %d, %s; want 2", every, code, stderr)
		}
	}
	if list := e.schedule(t, "list"); list != "" {
		t.Errorf("a refused add kept:\n%s", list)
	}
}

// A repeating --start goes on with the agent it started while that runs.
func TestScheduleRepeatsNew(t *testing.T) {
	t.Parallel()
	e := newStarts(t)
	h := &heldPane{env: e, tag: "proj-b"}
	e.schedule(t, "add", "--at", "+0m", "--every", "1h", "--start", "claude", "--name", "proj-b", "--cwd", e.Home, "Check it")
	for i := range 3 {
		if i == 2 {
			h.closeAgent(t)
		}
		if i > 0 {
			e.makeDue(t)
		}
		e.schedule(t, "look")
		e.waitAhead(t)
		tmuxtest.WaitFor(t, 5*time.Second, "the prompt", func() bool { return h.times("Check it") == i+1 })
		if n := e.windowsOf(t, "proj-b"); n != 1 {
			t.Errorf("after prompt %d there are %d windows, want 1", i+1, n)
		}
	}
}

// One time that did not arrive is told, and does not end the series.
func TestScheduleRepeatMissed(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	startBoxed(t, e, "proj-b")
	e.schedule(t, "add", "--at", "+0m", "--every", "1d", "--to", "proj-b", "Check it")
	sc := e.theSchedule(t)
	sc.Pane, sc.Given, sc.Tries = "%99", time.Now().Add(-time.Minute).UnixMilli(), 2
	if err := e.store().SaveSchedule(sc); err != nil {
		t.Fatal(err)
	}
	e.schedule(t, "look")
	if sc := e.theSchedule(t); sc.Failed != "" || sc.Due <= time.Now().Unix() || sc.Tries != 0 {
		t.Errorf("after a missed time: %+v", sc)
	}
	missed := func(n notification) bool { return strings.Contains(fmt.Sprint(n), "schedule for proj-b did not run") }
	tmuxtest.WaitFor(t, 5*time.Second, "the notification", func() bool { return slices.ContainsFunc(e.notifications(), missed) })
}

func TestScheduleTimeLeft(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	startBoxed(t, e, "proj-b")
	for _, c := range []struct{ at, left string }{{"+29h", "1d 5h"}, {"+345m", "5h 45m"}, {"+25m", "25m"}} {
		id := scheduleID.FindString(e.schedule(t, "add", "--at", c.at, "--every", "1d", "--to", "proj-b", "Check it"))
		if list := e.schedule(t, "list"); !strings.Contains(list, c.left) {
			t.Errorf("--at %s: the list has no %q:\n%s", c.at, c.left, list)
		}
		if _, rows, _ := strings.Cut(e.panelText(t), "▾ scheduled"); !strings.Contains(rows, "every 1d") || !strings.Contains(rows, "in "+c.left) {
			t.Errorf("--at %s: the panel has no \"in %s\":\n%s", c.at, c.left, rows)
		}
		e.schedule(t, "rm", id)
	}
}
