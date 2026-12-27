package agy_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

// agy's idle sessions are not kept warm unless an option says, the
// user's choice.
func TestWarmFor(t *testing.T) {
	t.Parallel()
	if got := (agy.Agy{}).WarmFor(); got != 0 {
		t.Errorf("WarmFor = %v, want 0", got)
	}
}

// A warm ping's turn gives no answer: the last answer is the real turn's
// before it.
func TestAnswersSkipWarm(t *testing.T) {
	t.Parallel()
	p := writeTranscript(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-15T10:00:00Z","content":"<USER_REQUEST>\nfix the gate\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T10:00:05Z","content":"fixed"}`,
		`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-15T10:40:00Z","content":"<USER_REQUEST>\nReply with only: ok\n</USER_REQUEST>"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T10:40:02Z","content":"ok"}`,
	)
	got := (agy.Agy{}).Answers(p, 2)
	if len(got) != 1 || got[0].Text != "fixed" {
		t.Errorf("Answers = %+v, want the real turn's alone", got)
	}
}

// A ping's call read after its prompt, in the next read, is still the
// ping's.
func TestReadUsageWarmAcrossReads(t *testing.T) {
	t.Parallel()
	text := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\nfix the gate\n</USER_REQUEST>"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T10:00:05Z","model":"gemini-4-neon-medium","input_tokens":50000,"output_tokens":5}` + "\n" +
		`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\nReply with only: ok\n</USER_REQUEST>"}` + "\n"
	p := writeTranscript(t, strings.Split(strings.TrimSuffix(text, "\n"), "\n")...)
	var a agy.Agy
	first, err := a.ReadUsage(p, 0, nil)
	if err != nil || len(first.Calls) != 1 || first.Calls[0].Warm {
		t.Fatalf("first read: %+v, %v; want the real call", first.Calls, err)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T10:40:05Z","model":"gemini-4-neon-medium","cache_read_tokens":50000,"output_tokens":1}` + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	next, err := a.ReadUsage(p, first.To, first.Recent)
	if err != nil || len(next.Calls) != 1 || !next.Calls[0].Warm {
		t.Errorf("next read: %+v, %v; want the ping's call", next.Calls, err)
	}
}

// A turn agy starts by itself after a ping (a background task's end: a
// SYSTEM_MESSAGE, no USER_INPUT) is no ping's: its answer is the last, and
// its call is the user's.
func TestWakeAfterWarm(t *testing.T) {
	t.Parallel()
	p := writeTranscript(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-15T10:00:00Z","content":"<USER_REQUEST>\nstart the build\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T10:00:05Z","model":"gemini-4-neon-medium","input_tokens":50000,"output_tokens":5,"content":"started"}`,
		`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-15T10:40:00Z","content":"<USER_REQUEST>\nReply with only: ok\n</USER_REQUEST>"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T10:40:02Z","model":"gemini-4-neon-medium","cache_read_tokens":50000,"output_tokens":1,"content":"ok"}`,
		`{"step_index":4,"source":"SYSTEM","type":"SYSTEM_MESSAGE","created_at":"2026-12-15T10:50:00Z","content":"task done"}`,
		`{"step_index":5,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T10:50:02Z","model":"gemini-4-neon-medium","cache_read_tokens":50000,"output_tokens":9,"content":"The build finished. Shall I continue?"}`,
	)
	var a agy.Agy
	if got := a.Answers(p, 1); len(got) != 1 || got[0].Text != "The build finished. Shall I continue?" {
		t.Errorf("Answers = %+v, want the wake turn's", got)
	}
	read, err := a.ReadUsage(p, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	var warm []bool
	for _, c := range read.Calls {
		warm = append(warm, c.Warm)
	}
	if want := []bool{false, true, false}; !slices.Equal(warm, want) {
		t.Errorf("calls warm %v, want %v", warm, want)
	}
}

// After /rewind, agy appends the next turn reusing the rewound turn's
// step_index with a new created_at: every call counts, while a duplicate
// line with the same step_index and created_at is still dropped.
func TestReadUsageAfterRewind(t *testing.T) {
	t.Parallel()
	dup := `{"step_index":8,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T11:00:15Z","model":"gemini-4-neon-medium","cache_read_tokens":50000,"input_tokens":2000,"output_tokens":2,"content":"ok"}`
	p := writeTranscript(t,
		`{"step_index":6,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T10:15:00Z","model":"gemini-4-neon-medium","input_tokens":52000,"output_tokens":10,"content":"ready"}`,
		`{"step_index":7,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-16T11:00:14Z","content":"<USER_REQUEST>\nReply with only: ok\n</USER_REQUEST>"}`,
		dup,
		dup,
		`{"step_index":7,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-16T11:40:14Z","content":"<USER_REQUEST>\nReply with only: ok\n</USER_REQUEST>"}`,
		`{"step_index":8,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T11:40:15Z","model":"gemini-4-neon-medium","cache_read_tokens":51000,"input_tokens":1000,"output_tokens":2,"content":"ok"}`,
		`{"step_index":7,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-16T12:00:00Z","content":"<USER_REQUEST>\ncontinue\n</USER_REQUEST>"}`,
		`{"step_index":8,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T12:00:05Z","model":"gemini-4-neon-medium","cache_read_tokens":51500,"input_tokens":1500,"output_tokens":40,"content":"done"}`,
	)
	read, err := (agy.Agy{}).ReadUsage(p, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	var warm []bool
	for _, c := range read.Calls {
		warm = append(warm, c.Warm)
	}
	if want := []bool{false, true, true, false}; !slices.Equal(warm, want) {
		t.Errorf("calls warm %v (len %d), want %v", warm, len(warm), want)
	}
}

// RewindKey navigates agy's Rewind Conversation picker to the last row
// holding the ping prompt and presses Enter; non-rewind screens return "".
func TestRewindKey(t *testing.T) {
	t.Parallel()
	const prompt = "Reply with only: ok"
	cases := []struct {
		name, screen, want string
	}{
		{
			name: "cursor on current below ping",
			screen: "Rewind Conversation\n\n" +
				"  fix the gate\n    (2m ago)\n\n" +
				"  Reply with only: ok\n    (just now)\n\n" +
				"> (current)\n",
			want: "Up",
		},
		{
			name: "cursor above ping",
			screen: "Rewind Conversation\n\n" +
				"> fix the gate\n    (2m ago)\n\n" +
				"  Reply with only: ok\n    (just now)\n\n" +
				"  (current)\n",
			want: "Down",
		},
		{
			name: "cursor on ping",
			screen: "Rewind Conversation\n\n" +
				"  fix the gate\n    (2m ago)\n\n" +
				"> Reply with only: ok\n    (just now)\n\n" +
				"  (current)\n",
			want: "Enter",
		},
		{
			name: "picks last matching row when prompt appeared earlier",
			screen: "Rewind Conversation\n\n" +
				"> Reply with only: ok\n    (40m ago)\n\n" +
				"  Reply with only: ok\n    (just now)\n\n" +
				"  (current)\n",
			want: "Down",
		},
		{
			name:   "not a rewind screen",
			screen: "──────────\n> Reply with only: ok\n──────────\n",
			want:   "",
		},
	}
	var a agy.Agy
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := a.RewindKey(tc.screen, prompt); got != tc.want {
				t.Errorf("RewindKey = %q, want %q", got, tc.want)
			}
		})
	}
}

// InputHolds matches the restored ping in agy's input box (including wrapped
// lines) and ignores dim placeholders, other text, or screens without a box.
func TestInputHoldsAndClear(t *testing.T) {
	t.Parallel()
	rule := strings.Repeat("─", 40)
	var a agy.Agy
	cases := []struct {
		name, screen string
		want         bool
	}{
		{
			name:   "exact prompt",
			screen: rule + "\n\x1b[94m>\x1b[39m Reply with only: ok\n" + rule + "\n",
			want:   true,
		},
		{
			name:   "wrapped prompt",
			screen: rule + "\n> Reply with\n  only: ok\n" + rule + "\n",
			want:   true,
		},
		{
			name:   "prompt with footer banner below",
			screen: rule + "\n\x1b[94m>\x1b[39m Reply with only: ok\n" + rule + "\n  ● [15:52:38] 2m timer running\n" + rule + "\n",
			want:   true,
		},
		{
			name:   "dim placeholder",
			screen: rule + "\n> \x1b[90mReply with only: ok\x1b[39m\n" + rule + "\n",
			want:   false,
		},
		{
			name:   "faint placeholder",
			screen: rule + "\n> \x1b[2mReply with only: ok\x1b[0m\n" + rule + "\n",
			want:   false,
		},
		{
			name:   "other text",
			screen: rule + "\n> fix the gate\n" + rule + "\n",
			want:   false,
		},
		{
			name:   "no box",
			screen: "Rewind Conversation\n> Reply with only: ok\n",
			want:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := a.InputHolds(tc.screen, "Reply with only: ok"); got != tc.want {
				t.Errorf("InputHolds = %v, want %v", got, tc.want)
			}
		})
	}
	if keys, want := a.ClearInput(""), []string{"A", "C-u"}; !slices.Equal(keys, want) {
		t.Errorf("ClearInput = %v, want %v", keys, want)
	}
}
