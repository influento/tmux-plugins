package agy_test

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

// agy's idle sessions are kept warm for 12 h, the user's choice.
func TestWarmFor(t *testing.T) {
	t.Parallel()
	if got := (agy.Agy{}).WarmFor(); got != 12*time.Hour {
		t.Errorf("WarmFor = %v, want 12h", got)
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
