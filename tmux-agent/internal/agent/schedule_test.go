package agent

import (
	"context"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// A schedule whose prompt a closed pane held is removed as any other.
func TestRemoveScheduleOfClosedPane(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	pane := s.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}")
	e := newPromptHeldTestEnv(t, s, pane, roleAgent{})
	e.Store = &store.Store{Dir: t.TempDir()}
	sc := store.Schedule{ID: NewScheduleID(), Text: "hello", Pane: pane}
	if err := e.Store.SaveSchedule(sc); err != nil {
		t.Fatal(err)
	}
	path, err := e.heldPath(ctx, pane)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.writeHeld(ctx, pane, path, []heldPrompt{{ID: sc.ID, Text: sc.Text, Schedule: true}}); err != nil {
		t.Fatal(err)
	}
	s.MustTmux(t, "kill-pane", "-t", pane)

	if got, ok, err := e.RemoveSchedule(ctx, sc.ID); err != nil || !ok || got.ID != sc.ID {
		t.Errorf("RemoveSchedule = %+v, %v, %v; want the schedule and no error", got, ok, err)
	}
	if _, ok, err := e.Store.LoadSchedule(sc.ID); err != nil || ok {
		t.Errorf("the schedule is still there: %v, %v", ok, err)
	}
	if ps, err := readHeldPrompts(path); err != nil || len(ps) != 0 {
		t.Errorf("held prompts = %+v, %v; want none", ps, err)
	}
}

func TestNextRun(t *testing.T) {
	t.Parallel()
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	for _, c := range []struct{ every, first, now, want string }{
		{"1d", "2026-12-18 10:00", "2026-12-18 09:00", "2026-12-18 10:00"},
		{"1d", "2026-12-18 10:00", "2026-12-18 10:00", "2026-12-19 10:00"},
		{"1d", "2026-12-18 10:00", "2026-12-21 15:00", "2026-12-22 10:00"},
		{"3d", "2026-12-18 10:00", "2026-12-22 10:00", "2026-12-24 10:00"},
		{"2w", "2026-12-18 10:00", "2026-12-18 10:01", "2027-01-01 10:00"},
		{"30m", "2026-12-18 10:00", "2026-12-18 11:10", "2026-12-18 11:30"},
		{"2h", "2026-12-18 10:00", "2026-12-18 23:00", "2026-12-19 00:00"},
		// The clock goes back on 25 October, and forward on 28 March.
		{"1d", "2026-10-24 10:00", "2026-10-24 10:00", "2026-10-25 10:00"},
		{"1d", "2026-10-24 10:00", "2026-10-25 09:30", "2026-10-25 10:00"},
		{"1d", "2027-03-27 10:00", "2027-03-28 09:30", "2027-03-28 10:00"},
		{"weekdays", "2026-12-18 10:00", "2026-12-18 10:00", "2026-12-21 10:00"},
		{"weekdays", "2026-12-19 10:00", "2026-12-19 09:59", "2026-12-21 10:00"},
		{"weekdays", "2026-12-21 10:00", "2026-12-21 10:00", "2026-12-22 10:00"},
	} {
		at := func(s string) time.Time {
			d, err := time.ParseInLocation(ScheduleTime, s, zone)
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
		if got := NextRun(c.every, at(c.first), at(c.now)).Format(ScheduleTime); got != c.want {
			t.Errorf("every %s from %s: after %s comes %s, want %s", c.every, c.first, c.now, got, c.want)
		}
	}
}

// A schedule's prompt is known by its sender, not by its text alone.
func TestSentBySchedule(t *testing.T) {
	t.Parallel()
	pr := SchedulePrompt(store.Schedule{ID: "s-0123abcd", Text: "go on"})
	for _, c := range []struct {
		name, from, prompt string
		want               bool
	}{
		{"the schedule", pr.From, pr.Text, true},
		{"an agent with a schedule's text", "proj-a", pr.Text, false},
		{"another schedule", "schedule s-89abcdef", pr.Text, false},
		{"a window named as a schedule", pr.From, "go on", false},
	} {
		if got := sentBySchedule(c.from, c.prompt); got != c.want {
			t.Errorf("%s: %t, want %t", c.name, got, c.want)
		}
	}
}
