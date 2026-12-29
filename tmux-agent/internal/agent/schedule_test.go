package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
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

func TestFollowSchedulesLazyLoad(t *testing.T) {
	t.Parallel()
	writeCorruptSession := func(t *testing.T, dir, agent, id string) {
		t.Helper()
		p := filepath.Join(dir, "sessions", agent, id+".json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name        string
		session     string
		wantLogs    int
		wantSession string
	}{
		{"no matching schedule skips session load", "other-sess", 0, "other-sess"},
		{"matching schedule logs session load error", "old-sess", 1, "new-sess"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeCorruptSession(t, dir, roleAgent{}.Name(), "old-sess")
			var logs []string
			e := &Env{
				Store: &store.Store{Dir: dir},
				Log:   func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
			}
			sc := store.Schedule{ID: NewScheduleID(), Agent: roleAgent{}.Name(), Session: tc.session, Text: "prompt"}
			if err := e.Store.SaveSchedule(sc); err != nil {
				t.Fatal(err)
			}

			e.followSchedules(roleAgent{}, "old-sess", "new-sess")

			if len(logs) != tc.wantLogs {
				t.Errorf("logs = %v; want %d", logs, tc.wantLogs)
			}
			got, ok, err := e.Store.LoadSchedule(sc.ID)
			if err != nil || !ok || got.Session != tc.wantSession || got.Before != "" {
				t.Errorf("schedule = %+v, %v, %v; want Session=%s Before=\"\"", got, ok, err, tc.wantSession)
			}
		})
	}

	t.Run("matching schedules follow and set Before", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		var logs []string
		e := &Env{
			Store: &store.Store{Dir: dir},
			Log:   func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
		}
		if err := e.Store.Update(roleAgent{}.Name(), "old-sess", func(s *store.Session) {
			s.TurnEnded = 1234
		}); err != nil {
			t.Fatal(err)
		}
		sc1 := store.Schedule{ID: NewScheduleID(), Agent: roleAgent{}.Name(), Session: "old-sess", Text: "first"}
		sc2 := store.Schedule{ID: NewScheduleID(), Agent: roleAgent{}.Name(), Session: "old-sess", Text: "second"}
		other := store.Schedule{ID: NewScheduleID(), Agent: "other-agent", Session: "old-sess", Text: "other"}
		for _, sc := range []store.Schedule{sc1, sc2, other} {
			if err := e.Store.SaveSchedule(sc); err != nil {
				t.Fatal(err)
			}
		}

		e.followSchedules(roleAgent{}, "old-sess", "new-sess")

		if len(logs) != 0 {
			t.Errorf("unexpected logs: %v", logs)
		}
		for _, id := range []string{sc1.ID, sc2.ID} {
			got, ok, err := e.Store.LoadSchedule(id)
			if err != nil || !ok || got.Session != "new-sess" || got.Before != "old-sess" {
				t.Errorf("schedule %s = %+v, %v, %v; want Session=new-sess Before=old-sess", id, got, ok, err)
			}
		}
		gotOther, ok, err := e.Store.LoadSchedule(other.ID)
		if err != nil || !ok || gotOther.Session != "old-sess" || gotOther.Before != "" {
			t.Errorf("other schedule = %+v, %v, %v; want unchanged", gotOther, ok, err)
		}
	})
}

func TestNilStoreGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := &Env{}

	if here, away := e.scheduleHere(ctx, live{}, "s-0123abcd"); here || away {
		t.Errorf("scheduleHere = %v, %v; want false, false", here, away)
	}

	called := false
	if _, ok, err := e.UpdateSchedule(ctx, "s-0123abcd", func(*store.Schedule) { called = true }); err != nil || ok || called {
		t.Errorf("UpdateSchedule = ok=%v err=%v called=%v; want false, nil, false", ok, err, called)
	}

	if _, ok, err := e.RemoveSchedule(ctx, "s-0123abcd"); err != nil || ok {
		t.Errorf("RemoveSchedule = ok=%v err=%v; want false, nil", ok, err)
	}

	if _, ok, err := e.PastSession(ctx, roleAgent{}, "sess-1", events.Log{}); err != nil || ok {
		t.Errorf("PastSession = ok=%v err=%v; want false, nil", ok, err)
	}

	d, err := e.MoveData(roleAgent{})
	if err != nil {
		t.Fatalf("MoveData error = %v; want nil", err)
	}
	if len(d.Log) != 0 || d.Calls == nil || d.Turns == nil || d.Names == nil {
		t.Errorf("MoveData = %+v; want empty MoveData with initialized maps", d)
	}
}

func TestRunningPanesProcError(t *testing.T) {
	ctx := context.Background()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	e := &Env{
		Tmux:     s.Client,
		Registry: NewRegistry(roleAgent{}),
	}

	old := proc.Root
	proc.Root = filepath.Join(t.TempDir(), "missing")
	t.Cleanup(func() { proc.Root = old })

	if ps, err := e.RunningPanes(ctx); err == nil || ps != nil {
		t.Errorf("RunningPanes = %+v, %v; want nil, non-nil error", ps, err)
	}
	if _, ok, err := e.RunningFor(ctx, store.Schedule{ID: "s-0123abcd", Agent: roleAgent{}.Name(), Session: "sess-1"}); err == nil || ok {
		t.Errorf("RunningFor = ok=%v, err=%v; want false, non-nil error", ok, err)
	}
}
