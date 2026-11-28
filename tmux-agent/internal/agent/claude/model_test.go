package claude

import (
	"path/filepath"
	"strings"
	"testing"
)

// The model is the main agent's last model call's, at the turn's effort,
// else the session's; Claude Code's own lines and a subagent's do not
// count, and a model with no call yet is none.
func TestModel(t *testing.T) {
	call := func(model, effort string) string {
		return `{"type":"assistant","isSidechain":false,` + effort + `"message":{"model":"` + model + `","usage":{"input_tokens":1,"output_tokens":1}}}`
	}
	for _, c := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"the turn's effort wins", []string{call("claude-opus-5-5", `"effort":"medium","perTurnEffort":"high",`)}, "opus 5.5 high"},
		{"the session's effort", []string{call("claude-sonnet-5-5", `"effort":"low",`)}, "sonnet 5.5 low"},
		{"no effort", []string{call("claude-haiku-5-5", "")}, "haiku 5.5"},
		{"an effort of another type", []string{call("claude-opus-5-5", `"effort":{"level":"odd"},`)}, "opus 5.5"},
		{"the last call", []string{call("claude-opus-5-5", `"effort":"high",`), call("claude-sonnet-5-5", `"effort":"low",`)}, "sonnet 5.5 low"},
		{"Claude Code's own line", []string{call("claude-opus-5-5", `"effort":"high",`), synthetic}, "opus 5.5 high"},
		{"a subagent's line", []string{call("claude-opus-5-5", `"effort":"high",`), callSide}, "opus 5.5 high"},
		{"a tool result", []string{call("claude-opus-5-5", `"effort":"high",`), toolResult}, "opus 5.5 high"},
		{"no call", []string{toolResult}, ""},
		{"control characters", []string{call("model-x", `"effort":"hi\u001b[2Jgh",`)}, "model-x hi[2Jgh"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			writeFile(t, path, strings.Join(c.lines, "\n")+"\n")
			if got := (Claude{}).Model(path); got != c.want {
				t.Errorf("Model = %q, want %q", got, c.want)
			}
		})
	}
	if got := (Claude{}).Model(filepath.Join(t.TempDir(), "none.jsonl")); got != "" {
		t.Errorf("no transcript: %q", got)
	}
}

func TestShortModel(t *testing.T) {
	for id, want := range map[string]string{
		"claude-opus-5-5":            "opus 5.5",
		"claude-fable-5-2":           "fable 5.2",
		"claude-opus-4-6[1m]":        "opus 4.6",
		"claude-sonnet-4-5-20250929": "sonnet 4.5",
		"claude-3-5-haiku-20241022":  "haiku 3.5",
		"claude-opus-4":              "opus 4",
		"model-x":                    "model-x",
		"claude-":                    "claude-",
		"claude-opus-big-1":          "claude-opus-big-1",
	} {
		if got := shortModel(id); got != want {
			t.Errorf("shortModel(%q) = %q, want %q", id, got, want)
		}
	}
}
