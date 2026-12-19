package cli

import (
	"testing"
	"time"
)

func TestParseAt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 20, 18, 30, 0, time.UTC)
	for _, c := range []struct{ at, want string }{
		{"21:00", "2026-12-18 21:00:00"},
		{"9:05", "2026-12-19 09:05:00"},
		{"20:18", "2026-12-19 20:18:00"},
		{"tomorrow 10:00", "2026-12-19 10:00:00"},
		{"tomorrow 21:00", "2026-12-19 21:00:00"},
		{"2027-01-02 03:04", "2027-01-02 03:04:00"},
		{"+30m", "2026-12-18 20:48:30"},
		{"+24h", "2026-12-19 20:18:30"},
		{"+3d", "2026-12-21 20:18:30"},
		{"2026-12-18 20:18", ""},
		{"2026-02-30 10:00", ""},
		{"25:00", ""},
		{"tomorrow", ""},
		{"+30", ""},
		{"+1.5h", ""},
		{"-30m", ""},
		{"in an hour", ""},
		{"", ""},
	} {
		t.Run(c.at, func(t *testing.T) {
			t.Parallel()
			got, err := parseAt(c.at, now)
			if c.want == "" {
				if err == nil {
					t.Errorf("parseAt(%q) = %v, want an error", c.at, got)
				}
				return
			}
			if err != nil || got.Format(time.DateTime) != c.want {
				t.Errorf("parseAt(%q) = %v, %v; want %s", c.at, got, err, c.want)
			}
		})
	}
}
