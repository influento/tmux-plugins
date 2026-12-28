package tally

import (
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The table of moves and the dashboard count a skip's reason once, however
// its sizes, durations and shares differ.
func TestSkipReasonsCountAlike(t *testing.T) {
	t.Parallel()
	whys := []string{
		"context 102185 under 120000 tokens", "context 63429 under 120000 tokens",
		"kept warm for 2h3m1s", "kept warm for 3m1s",
		"the 5-hour limit is at 91%", "the 5-hour limit is at 97.5%",
		"a background shell runs",
	}
	want := map[string]int{
		"context under 120000 tokens": 2, "kept warm": 2, "the 5-hour limit": 2, "a background shell runs": 1,
	}

	var r MoveReport
	var handoffs []store.Handoff
	for i, why := range whys {
		at := dashNow.Add(-time.Duration(i+1) * time.Hour)
		r.Moves = append(r.Moves, Move{At: at, What: store.HandoffSkipped, Trigger: store.TriggerIdle, Why: why})
		handoffs = append(handoffs, store.Handoff{At: at, What: store.HandoffSkipped, Agent: "claude", Why: why})
	}

	var b strings.Builder
	if err := r.WriteTable(&b, 0); err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(b.String(), "\n\n")
	got := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(table), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 3 {
			t.Fatalf("skip line %q; want a reason, its trigger and its count", line)
		}
		n, err := strconv.Atoi(f[len(f)-1])
		if err != nil {
			t.Fatalf("skip line %q: %v", line, err)
		}
		got[strings.Join(f[:len(f)-2], " ")] = n
	}
	if !maps.Equal(got, want) {
		t.Errorf("the table's skips:\n%s\nwant the reasons %v", table, want)
	}

	d := BuildDashboard(DashInput{
		Handoffs: handoffs, Prices: dashPrices, Now: dashNow, Period: 7 * 24 * time.Hour, Loc: time.UTC,
		Group: func(string, string) string { return "" }, PlanName: func(a, _ string) string { return a },
	})
	if !maps.Equal(d.Workflow.Moves.Why, want) {
		t.Errorf("the dashboard's skips %v; want %v", d.Workflow.Moves.Why, want)
	}
}
