package agy_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTranscripts(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	home := t.TempDir()
	id := "11111111-2222-4333-8444-555555555555"
	tp := filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(tp), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tp, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := a.Transcripts(func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	})
	if err != nil {
		t.Fatalf("Transcripts: %v", err)
	}
	if len(got) != 1 || got[0].Session != id || got[0].Transcript != tp {
		t.Fatalf("Transcripts = %+v", got)
	}
}

func TestReadUsageIncremental(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	line1 := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-06T23:10:17Z","content":"check build"}`
	line2 := `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-06T23:10:18Z","model":"gemini-4-neon-medium","input_tokens":16000,"cache_read_tokens":0,"output_tokens":500}`
	line3 := `{"step_index":6,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-06T23:10:25Z","model":"gemini-4-neon-medium","input_tokens":4000,"cache_read_tokens":16000,"output_tokens":300}`

	p := writeTranscript(t, line1, line2)
	r1, err := a.ReadUsage(p, 0, nil)
	if err != nil {
		t.Fatalf("ReadUsage 1: %v", err)
	}
	if len(r1.Calls) != 1 {
		t.Fatalf("len(Calls) = %d, want 1", len(r1.Calls))
	}
	c := r1.Calls[0]
	if c.Model != "gemini-4-neon" || c.Effort != "medium" || c.Tokens.Input != 16000 || c.Tokens.CacheRead != 0 || c.Tokens.Output != 500 {
		t.Errorf("call 1 = %+v", c)
	}

	// Append line3 and read incrementally.
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line3 + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	r2, err := a.ReadUsage(p, r1.To, r1.Recent)
	if err != nil {
		t.Fatalf("ReadUsage 2: %v", err)
	}
	if len(r2.Calls) != 1 || r2.Calls[0].Tokens.CacheRead != 16000 || r2.Calls[0].Tokens.Input != 4000 {
		t.Fatalf("call 2 = %+v", r2.Calls)
	}
}

func TestContextAndModel(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	p := writeTranscript(t,
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-2.5-pro","input_tokens":10000,"cache_read_tokens":0,"output_tokens":200}`,
		`{"step_index":6,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-high","input_tokens":5000,"cache_read_tokens":45000,"output_tokens":400}`,
	)

	used, limit, ok := agent.Context(a, p, "", "", 0, nil)
	if !ok || used != 50000 || limit != 1_000_000 {
		t.Errorf("Context = (%d, %d, %v), want (50000, 1000000, true)", used, limit, ok)
	}
	used, limit, ok = agent.Context(a, p, "", "", 200_000, nil)
	if !ok || used != 50000 || limit != 200_000 {
		t.Errorf("Context(window=200k) = (%d, %d, %v)", used, limit, ok)
	}
	for _, tc := range []struct {
		override string
		window   int64
		want     int64
	}{
		{"400000", 0, 400_000},
		{"400K", 0, 400_000},
		{"0.5M", 0, 500_000},
		{"80%", 0, 800_000},
		{"2M", 0, 1_000_000},       // capped by window
		{"400K", 200_000, 200_000}, // capped by smaller window
		{"bogus", 0, 1_000_000},    // invalid falls back to window
		{"NaN%", 0, 1_000_000},     // NaN/Inf fall back to window
		{"Inf%", 0, 1_000_000},
		{"NaNK", 0, 1_000_000},
		{"InfK", 0, 1_000_000},
		{"+InfK", 0, 1_000_000},
		{"-InfK", 0, 1_000_000},
		{"1e308K", 0, 1_000_000},
		{"NaNM", 0, 1_000_000},
		{"InfM", 0, 1_000_000},
		{"1e308M", 0, 1_000_000},
	} {
		getenv := func(k string) string {
			if k == "AGY_CLI_AUTO_COMPACT_OVERRIDE" {
				return tc.override
			}
			return ""
		}
		_, got, ok := agent.Context(a, p, "", "", tc.window, getenv)
		if !ok || got != tc.want {
			t.Errorf("Context(override=%q, window=%d) = (%d, %v), want (%d, true)", tc.override, tc.window, got, ok, tc.want)
		}
	}

	model := a.Model(p)
	if model != "neon 4 high" {
		t.Errorf("Model = %q, want %q", model, "neon 4 high")
	}
	name, level := a.ModelParts(model)
	if name != "neon" || level != 3 {
		t.Errorf("ModelParts(%q) = (%q, %d), want (%q, 3)", model, name, level, "neon")
	}
}

func TestContextAfterCheckpoint(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	pDone := writeTranscript(t,
		`{"step_index":293,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-medium","input_tokens":3358,"cache_read_tokens":361720,"output_tokens":400}`,
		`{"step_index":295,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-12-08T13:28:55Z","input_tokens":2651,"cache_read_tokens":364210,"output_tokens":3410,"content":"summary"}`,
	)
	if used, limit, ok := agent.Context(a, pDone, "", "", 0, nil); ok {
		t.Errorf("Context after DONE CHECKPOINT = (%d, %d, %v), want (_, _, false)", used, limit, ok)
	}

	pCanceled := writeTranscript(t,
		`{"step_index":293,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-medium","input_tokens":3358,"cache_read_tokens":361720,"output_tokens":400}`,
		`{"step_index":295,"source":"SYSTEM","type":"CHECKPOINT","status":"CANCELED","created_at":"2026-12-08T13:28:55Z","content":""}`,
	)
	if used, _, ok := agent.Context(a, pCanceled, "", "", 0, nil); !ok || used != 365078 {
		t.Errorf("Context after CANCELED CHECKPOINT = (%d, _, %v), want (365078, _, true)", used, ok)
	}

	pAfter := writeTranscript(t,
		`{"step_index":293,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-medium","input_tokens":3358,"cache_read_tokens":361720,"output_tokens":400}`,
		`{"step_index":295,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-12-08T13:28:55Z","input_tokens":2651,"cache_read_tokens":364210,"output_tokens":3410,"content":"summary"}`,
		`{"step_index":297,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-medium","input_tokens":3200,"cache_read_tokens":30000,"output_tokens":200}`,
	)
	if used, _, ok := agent.Context(a, pAfter, "", "", 0, nil); !ok || used != 33200 {
		t.Errorf("Context after post-checkpoint PLANNER_RESPONSE = (%d, _, %v), want (33200, _, true)", used, ok)
	}
}

func TestAnswers(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	p := writeTranscript(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-06T23:10:00Z","content":"hi"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-06T23:10:01Z","content":"checking","tool_calls":[{"name":"read_file","args":{"Path":"\"a\""}}]}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-06T23:10:02Z","content":"first answer"}`,
		`{"step_index":5,"type":"PLANNER_RESPONSE","created_at":"2026-12-06T23:10:05Z","content":"second answer"}`,
	)

	got := a.Answers(p, 1)
	if len(got) != 1 || got[0].Text != "second answer" || !got[0].At.Equal(time.Date(2026, 12, 6, 23, 10, 5, 999_000_000, time.UTC)) {
		t.Fatalf("Answers(1) = %+v", got)
	}
	got = a.Answers(p, 5)
	if len(got) != 2 || got[0].Text != "first answer" || got[1].Text != "second answer" {
		t.Fatalf("Answers(5) = %+v", got)
	}
}

func TestLastCommand(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	p := writeTranscript(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"run tests"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file","args":{"Path":"\"a.go\""}},{"name":"run_command","args":{"CommandLine":"\"go test ./...\""}}]}`,
	)
	if got := a.LastCommand(p); got != "go test ./..." {
		t.Errorf("LastCommand = %q, want %q", got, "go test ./...")
	}

	// Non-shell last tool call returns "".
	p2 := writeTranscript(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"read"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"ls\""}},{"name":"read_file","args":{"Path":"\"a.go\""}}]}`,
	)
	if got := a.LastCommand(p2); got != "" {
		t.Errorf("LastCommand (non-shell) = %q, want empty", got)
	}

	// New user prompt with no tool calls yet returns "".
	p3 := writeTranscript(t,
		`{"step_index":1,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"ls\""}}]}`,
		`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"next"}`,
	)
	if got := a.LastCommand(p3); got != "" {
		t.Errorf("LastCommand (after prompt) = %q, want empty", got)
	}
}

func TestTitle(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	p := writeTranscript(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"/plan"}`,
		`{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"can you please fix the flaky test?"}`,
	)
	title, sure := a.Title(p)
	if sure || title != "fix the flaky" {
		t.Errorf("Title = (%q, %v), want (%q, false)", title, sure, "fix the flaky")
	}
}

// agy wraps each prompt in <USER_REQUEST>, often with metadata after it.
func TestTitleWrapped(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	tests := []struct {
		name, want string
		lines      []string
	}{
		{"request", "fix the gate", []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\nfix the gate\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-10T02:01:23+02:00.\n</ADDITIONAL_METADATA>"}`,
		}},
		{"warm_ping", "fix the gate", []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\nReply with only: ok\n</USER_REQUEST>"}`,
			`{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\nfix the gate\n</USER_REQUEST>"}`,
		}},
		{"slash_command", "", []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\n/compact\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-10T02:01:23+02:00.\n</ADDITIONAL_METADATA>"}`,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if title, sure := a.Title(writeTranscript(t, tt.lines...)); sure || title != tt.want {
				t.Errorf("Title = (%q, %v), want (%q, false)", title, sure, tt.want)
			}
		})
	}
}

func TestCompact(t *testing.T) {
	t.Parallel()
	var a agy.Agy

	if got := a.CompactInput(); got != "/compact" {
		t.Fatalf("CompactInput = %q, want /compact", got)
	}

	since := time.Date(2026, 12, 7, 10, 44, 19, 450_000_000, time.UTC)

	// No checkpoint yet.
	pNone := writeTranscript(t,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T10:44:10Z","content":"hi"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T10:44:12Z","content":"hello"}`,
	)
	if a.Compacted(pNone, since) {
		t.Errorf("Compacted = true with no checkpoint")
	}

	// Whole-second checkpoint in the same second as ms since counts as done.
	pSameSec := writeTranscript(t,
		`{"step_index":3,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T10:44:19Z","content":"/compact"}`,
		`{"step_index":4,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-12-07T10:44:19Z","input_tokens":3013,"cache_read_tokens":8731,"output_tokens":355,"content":"summary"}`,
	)
	if !a.Compacted(pSameSec, since) {
		t.Errorf("Compacted = false for same-second whole-second checkpoint")
	}
	if a.Compacted(pSameSec, time.Date(2026, 12, 7, 10, 44, 20, 0, time.UTC)) {
		t.Errorf("Compacted = true for older checkpoint")
	}

	// Non-DONE checkpoint does not count.
	pCanceled := writeTranscript(t,
		`{"step_index":4,"source":"SYSTEM","type":"CHECKPOINT","status":"CANCELED","created_at":"2026-12-07T10:44:25Z","content":""}`,
	)
	if a.Compacted(pCanceled, since) {
		t.Errorf("Compacted = true for canceled checkpoint")
	}

	// Sub-second timestamp is compared precisely without rounding.
	pSubSec := writeTranscript(t,
		`{"step_index":4,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-12-07T10:44:19.200Z","content":"summary"}`,
	)
	if a.Compacted(pSubSec, since) {
		t.Errorf("Compacted = true for earlier sub-second checkpoint")
	}
}
