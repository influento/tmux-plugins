package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// The rows have the shape Claude Code 2.1.352 writes: one goal_status row at
// /goal (sentinel), one at each check, and one with met at /goal clear.
func TestReadGoal(t *testing.T) {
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
			if got := (Claude{}).ReadGoal(p, agent.GoalRead{}).Open; got != tc.open {
				t.Errorf("ReadGoal open = %v, want %v", got, tc.open)
			}
		})
	}
	if (Claude{}).ReadGoal(filepath.Join(t.TempDir(), "none.jsonl"), agent.GoalRead{}).Open {
		t.Error("ReadGoal of no transcript: open, want not")
	}
}

// A read goes on from the last one: only what the transcript gained counts,
// a line still being written waits, and another transcript or one written
// anew is read from its start.
func TestReadGoalGoesOn(t *testing.T) {
	t.Parallel()
	const (
		set = `{"type":"attachment","attachment":{"type":"goal_status","met":false}}` + "\n"
		met = `{"type":"attachment","attachment":{"type":"goal_status","met":true}}` + "\n"
	)
	p := filepath.Join(t.TempDir(), "t.jsonl")
	at := func(to int, open bool) agent.GoalRead {
		return agent.GoalRead{Transcript: p, To: int64(to), Open: open}
	}
	for _, tc := range []struct {
		name, text string
		last, want agent.GoalRead
	}{
		{"nothing new", set, at(len(set), true), at(len(set), true)},
		{"what was read is not read again", set, at(len(set), false), at(len(set), false)},
		{"a new row", set + met, at(len(set), true), at(len(set+met), false)},
		{"a row half written", set + met[:len(met)-5], at(len(set), true), at(len(set), true)},
		{"written anew", met, at(len(set+met), true), at(len(met), false)},
		{"another transcript", set, agent.GoalRead{Transcript: "other.jsonl", To: int64(len(set))}, at(len(set), true)},
	} {
		if err := os.WriteFile(p, []byte(tc.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := (Claude{}).ReadGoal(p, tc.last); got != tc.want {
			t.Errorf("%s: ReadGoal = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
