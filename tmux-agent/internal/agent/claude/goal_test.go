package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The rows have the shape Claude Code 2.1.352 writes: one goal_status row at
// /goal (sentinel), one at each check, and one with met at /goal clear.
func TestGoalOpen(t *testing.T) {
	t.Parallel()
	const (
		set     = `{"type":"attachment","isSidechain":false,"attachment":{"type":"goal_status","met":false,"sentinel":true,"condition":"A file named done exists."}}`
		unmet   = `{"type":"attachment","isSidechain":false,"attachment":{"type":"goal_status","met":false,"condition":"A file named done exists.","reason":"No such file."}}`
		met     = `{"type":"attachment","isSidechain":false,"attachment":{"type":"goal_status","met":true,"condition":"A file named done exists.","reason":"The file exists."}}`
		cleared = `{"type":"attachment","isSidechain":false,"attachment":{"type":"goal_status","met":true,"sentinel":true}}`
		side    = `{"type":"attachment","isSidechain":true,"attachment":{"type":"goal_status","met":false,"condition":"A file named done exists."}}`
		prompt  = `{"type":"user","isSidechain":false,"message":{"role":"user","content":"the goal_status of it?"}}`
	)
	for _, tc := range []struct {
		name  string
		lines []string
		open  bool
	}{
		{name: "no goal", lines: []string{prompt}},
		{name: "set", lines: []string{set, prompt}, open: true},
		{name: "checked unmet", lines: []string{set, unmet, unmet}, open: true},
		{name: "met", lines: []string{set, unmet, met}},
		{name: "cleared", lines: []string{set, unmet, cleared, prompt}},
		{name: "set again after met", lines: []string{set, met, set}, open: true},
		{name: "a subagent's row", lines: []string{set, met, side}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "t.jsonl")
			if err := os.WriteFile(p, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := (Claude{}).GoalOpen(p); got != tc.open {
				t.Errorf("GoalOpen = %v, want %v", got, tc.open)
			}
		})
	}
	if (Claude{}).GoalOpen(filepath.Join(t.TempDir(), "none.jsonl")) {
		t.Error("GoalOpen of no transcript = true, want false")
	}
}
