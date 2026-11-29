package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func handoffTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func cacheCall(ts string, long, short int) string {
	return `{"type":"assistant","timestamp":"` + ts + `","message":{"model":"claude-opus-5-5","id":"m","usage":{"input_tokens":1,"cache_read_input_tokens":100,"cache_creation":{"ephemeral_1h_input_tokens":` +
		strconv.Itoa(long) + `,"ephemeral_5m_input_tokens":` + strconv.Itoa(short) + `}}}}`
}

func TestCacheExpiry(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, tc := range []struct {
		name        string
		lines       []string
		last, until string
		short, ok   bool
	}{
		{"an hour", []string{cacheCall("2026-01-01T10:00:00Z", 5, 0)}, "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", false, true},
		{"five minutes", []string{cacheCall("2026-01-01T10:00:00Z", 0, 5)}, "2026-01-01T10:00:00Z", "2026-01-01T10:05:00Z", true, true},
		{
			"a read takes an earlier write's time",
			[]string{cacheCall("2026-01-01T09:00:00Z", 5, 0), cacheCall("2026-01-01T10:00:00Z", 0, 0)},
			"2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", false, true,
		},
		{
			"a subagent's call does not count",
			[]string{
				cacheCall("2026-01-01T10:00:00Z", 5, 0),
				strings.Replace(cacheCall("2026-01-01T10:30:00Z", 0, 5), `"type":"assistant"`, `"type":"assistant","isSidechain":true`, 1),
			},
			"2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", false, true,
		},
		{"no call", []string{`{"type":"user","message":{"content":"hi"}}`}, "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			last, until, short, ok := Claude{}.CacheExpiry(handoffTranscript(t, tc.lines...))
			if ok != tc.ok || short != tc.short || (ok && (!last.Equal(at(tc.last)) || !until.Equal(at(tc.until)))) {
				t.Errorf("CacheExpiry = %v %v %v %v, want %s %s %v %v", last, until, short, ok, tc.last, tc.until, tc.short, tc.ok)
			}
		})
	}
}

func TestHandoffTurn(t *testing.T) {
	since, _ := time.Parse(time.RFC3339, "2026-01-01T10:00:00Z")
	before := `{"type":"user","uuid":"u0","timestamp":"2026-01-01T09:59:00Z","message":{"content":"old"}}`
	prompt := `{"type":"user","uuid":"u1","timestamp":"2026-01-01T10:00:01Z","message":{"content":"<command-name>/handoff</command-name>"}}`
	skill := `{"type":"user","uuid":"u2","isMeta":true,"timestamp":"2026-01-01T10:00:01Z","message":{"content":[{"type":"text","text":"Write the first prompt"}]}}`
	bash := `{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T10:00:02Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Bash"}]}}`
	edit := `{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T10:00:02Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Edit"}]}}`
	result := `{"type":"user","uuid":"r1","timestamp":"2026-01-01T10:00:03Z","message":{"content":[{"type":"tool_result","content":"x"}]}}`
	thinking := `{"type":"assistant","uuid":"a3","timestamp":"2026-01-01T10:00:04Z","message":{"id":"m2","stop_reason":"end_turn","content":[{"type":"thinking","thinking":""}]}}`
	answer := `{"type":"assistant","uuid":"a2","timestamp":"2026-01-01T10:00:04Z","message":{"id":"m2","stop_reason":"end_turn","content":[{"type":"text","text":"~~~handoff\nbody\n~~~"}]}}`
	notice := `{"type":"user","uuid":"u3","timestamp":"2026-01-01T10:00:09Z","message":{"content":"<task-notification>done</task-notification>"}}`
	for _, tc := range []struct {
		name    string
		lines   []string
		found   bool
		ended   bool
		changed []string
		after   bool
	}{
		{"no prompt yet", []string{before}, false, false, nil, false},
		{"no answer yet", []string{before, prompt, skill, bash, result}, true, false, nil, false},
		{"answered", []string{before, prompt, skill, bash, result, answer}, true, true, nil, false},
		{"a thinking block first", []string{prompt, skill, thinking, answer}, true, true, nil, false},
		{"an edit", []string{prompt, edit, result, answer}, true, true, []string{"Edit"}, false},
		{"a turn after", []string{prompt, answer, notice}, true, true, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, found := Claude{}.HandoffTurn(handoffTranscript(t, tc.lines...), since)
			if found != tc.found || got.Ended != tc.ended || !slices.Equal(got.Changed, tc.changed) || got.After != tc.after {
				t.Fatalf("HandoffTurn = %+v %v", got, found)
			}
			if tc.ended && (got.PromptID != "u1" || got.AnswerID != "a2" || got.Text != "~~~handoff\nbody\n~~~") {
				t.Errorf("HandoffTurn = %+v", got)
			}
		})
	}
}

func TestScratchFiles(t *testing.T) {
	const a = "11111111-2222-4333-8444-555555555555"
	const b = "66666666-7777-4888-9999-aaaaaaaaaaaa"
	pad := "/tmp/claude-1000/-work-proj-a/" + a + "/scratchpad"
	text := "Drafts: " + pad + "/plan.md → ~/.local/state/handoff/" + a + "/plan.md\n" +
		"Read: `" + pad + "/sub/x.txt`, " + pad + "/plan.md.\n" +
		"other: /tmp/claude-1000/-work-proj-a/" + b + "/scratchpad/y.md and " + pad + "/../../etc/z\n"
	got := Claude{}.ScratchFiles(text, a)
	want := []string{pad + "/plan.md", pad + "/sub/x.txt"}
	if !slices.Equal(got, want) {
		t.Errorf("ScratchFiles = %q, want %q", got, want)
	}
}
