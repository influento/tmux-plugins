package resume

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

var now = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC) // a Friday

func sessions(n int) []spec.PastSession {
	var out []spec.PastSession
	for i := range n {
		out = append(out, spec.PastSession{
			Agent: "claude", Session: fmt.Sprint(i), Window: "世界-a-window-with-a-long-name-" + fmt.Sprint(i), Repo: "proj-a",
			Branch: "a-branch-with-a-name-that-is-long-too", Model: "opus 5.5 high", ModelName: "opus", Context: 41,
			First: strings.Repeat("fix the 🔴 kettle\n", 8), Last: "x\x1b[31m" + strings.Repeat("y", 300), Answer: strings.Repeat("done ", 400),
			At: now.Add(-time.Duration(i) * 5 * time.Hour),
		})
	}
	return out
}

// At every size each line is as wide as the screen, there are as many as
// it has rows, and the session under the cursor shows.
func TestRenderFits(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{30, 8}, {80, 24}, {100, 10}, {101, 25}, {200, 60}} {
		for _, n := range []int{0, 1, 30} {
			p := New(sessions(n), "proj-a")
			v := View{Width: size[0], Height: size[1], Now: now}
			for _, move := range []int{0, v.Page(), n} { // the start, a page on, the end
				p.Move(move)
				lines := p.lines(v)
				if len(lines) != v.Height {
					t.Fatalf("%v, %d sessions: %d lines", size, n, len(lines))
				}
				shown := n == 0
				for i, l := range lines {
					if l.Width() != v.Width {
						t.Errorf("%v, %d sessions: line %d is %d cells", size, n, i, l.Width())
					}
					for _, seg := range l {
						shown = shown || strings.Contains(seg.Text, "▌")
						if strings.ContainsAny(seg.Text, "\x1b\n") {
							t.Errorf("%v: line %d has a control character: %q", size, i, seg.Text)
						}
					}
				}
				if !shown {
					t.Errorf("%v, %d sessions: the cursor's row does not show", size, n)
				}
			}
		}
	}
}

func TestDayName(t *testing.T) {
	t.Parallel()
	for hours, want := range map[int]string{1: "today", 9: "today", 10: "yesterday", 34: "wednesday", 6*24 + 9: "saturday", 6*24 + 10: "last friday"} {
		if got := dayName(now.Add(-time.Duration(hours)*time.Hour), now); got != want {
			t.Errorf("%d hours ago = %q; want %q", hours, got, want)
		}
	}
}

// A day of another year is no day of this week, whatever its place in
// its year; the days before a new year still count back across it.
func TestDayNameAcrossYears(t *testing.T) {
	t.Parallel()
	newYear := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC) // a Friday
	for _, tt := range []struct {
		name    string
		at, now time.Time
		want    string
	}{
		{"today's date a year ago", now.AddDate(-1, 0, 0), now, "last thursday"},
		{"yesterday's date a year ago", now.AddDate(-1, 0, -1), now, "last wednesday"},
		{"the last day of the old year", newYear.AddDate(0, 0, -1), newYear, "yesterday"},
		{"three days before the new year", newYear.AddDate(0, 0, -3), newYear, "tuesday"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := dayName(tt.at, tt.now); got != tt.want {
				t.Errorf("dayName(%s, %s) = %q; want %q", tt.at.Format(time.DateOnly), tt.now.Format(time.DateOnly), got, tt.want)
			}
		})
	}
}

// Outside every repository with sessions the popup opens on all of them.
func TestNewWithNoSessionsInRepo(t *testing.T) {
	t.Parallel()
	p := New(sessions(2), "proj-b")
	if s, ok := p.Session(); !ok || s.Session != "0" || !p.all {
		t.Errorf("Session = %v %v, all %v; want the newest of all", s.Session, ok, p.all)
	}
}

func TestClickNegativeCoords(t *testing.T) {
	t.Parallel()
	p := New(sessions(2), "proj-a")
	v := View{Width: 80, Height: 24, Now: now}

	// Negative or out-of-range coordinates must not panic or move the cursor.
	for _, pt := range [][2]int{{0, -1}, {-1, -1}, {-1, 5}, {0, v.Height}} {
		p.Click(v, pt[0], pt[1])
		if p.cursor != 0 || p.all {
			t.Fatalf("Click(%d, %d): cursor = %d, all = %v; want 0, false", pt[0], pt[1], p.cursor, p.all)
		}
	}

	// Confirm row 5 is a clickable row for session 1.
	p.Click(v, 0, 5)
	if p.cursor != 1 {
		t.Fatalf("Click(0, 5): cursor = %d; want 1", p.cursor)
	}
}
