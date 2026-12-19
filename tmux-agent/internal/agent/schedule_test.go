package agent

import (
	"testing"
	"time"
)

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
