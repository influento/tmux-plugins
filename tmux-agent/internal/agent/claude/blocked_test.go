package claude

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBlocked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(t *testing.T, lines ...map[string]any) string {
		t.Helper()
		var out []string
		for _, v := range lines {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, string(b))
		}
		p := filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "-")+".jsonl")
		if err := os.WriteFile(p, []byte(strings.Join(out, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	prompt := func(text string) map[string]any {
		return map[string]any{
			"type":    "user",
			"message": map[string]any{"role": "user", "content": text},
		}
	}
	toolUse := func(id, name string, input map[string]any) map[string]any {
		return map[string]any{
			"type": "assistant",
			"message": map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": id, "name": name, "input": input},
			}},
		}
	}
	toolResult := func(id string, extra map[string]any) map[string]any {
		m := map[string]any{
			"type": "user",
			"message": map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": id, "content": "result"},
			}},
		}
		maps.Copy(m, extra)
		return m
	}
	answer := func(text string) map[string]any {
		return map[string]any{
			"type": "assistant",
			"message": map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "text", "text": text},
			}},
		}
	}
	blockedExtra := map[string]any{
		"toolDenialKind":       "automode-blocked",
		"toolDenialAskedLater": true,
		"permissionDecision":   map[string]any{"classifierCategory": "destructive_or_unwanted_actions"},
	}

	t.Run("last_call_blocked_bash", func(t *testing.T) {
		p := write(t,
			prompt("stop the process"),
			toolUse("toolu_1", "Bash", map[string]any{"command": "kill -TERM 1234"}),
			toolResult("toolu_1", blockedExtra),
			answer("What's left is to stop the process."),
		)
		if got := (Claude{}).Blocked(p); got != "blocked: Bash(kill -TERM 1234)" {
			t.Errorf("Blocked = %q, want %q", got, "blocked: Bash(kill -TERM 1234)")
		}
	})

	t.Run("parallel_calls_last_blocked", func(t *testing.T) {
		p := write(t,
			prompt("fix and stop"),
			toolUse("toolu_a", "Bash", map[string]any{"command": "echo ok"}),
			toolUse("toolu_b", "Edit", map[string]any{"file_path": "/work/proj-a/main.go"}),
			toolResult("toolu_a", nil),
			toolResult("toolu_b", blockedExtra),
			answer("What's left is the edit."),
		)
		if got := (Claude{}).Blocked(p); got != "blocked: Edit(main.go)" {
			t.Errorf("Blocked = %q, want %q", got, "blocked: Edit(main.go)")
		}
	})

	t.Run("earlier_blocked_later_succeeded", func(t *testing.T) {
		p := write(t,
			prompt("do it"),
			toolUse("toolu_1", "Bash", map[string]any{"command": "rm -rf /tmp/x"}),
			toolResult("toolu_1", blockedExtra),
			toolUse("toolu_2", "Bash", map[string]any{"command": "echo done"}),
			toolResult("toolu_2", nil),
			answer("Done another way."),
		)
		if got := (Claude{}).Blocked(p); got != "" {
			t.Errorf("Blocked = %q, want empty", got)
		}
	})

	t.Run("previous_turn_blocked_next_turn_plain", func(t *testing.T) {
		p := write(t,
			prompt("stop it"),
			toolUse("toolu_1", "Bash", map[string]any{"command": "kill -TERM 1234"}),
			toolResult("toolu_1", blockedExtra),
			answer("What's left is to stop it."),
			prompt("never mind"),
			answer("Okay."),
		)
		if got := (Claude{}).Blocked(p); got != "" {
			t.Errorf("Blocked = %q, want empty", got)
		}
	})

	t.Run("not_asked_later", func(t *testing.T) {
		p := write(t,
			prompt("stop it"),
			toolUse("toolu_1", "Bash", map[string]any{"command": "kill -TERM 1234"}),
			toolResult("toolu_1", map[string]any{"toolDenialKind": "automode-blocked", "toolDenialAskedLater": false}),
			answer("Denied."),
		)
		if got := (Claude{}).Blocked(p); got != "" {
			t.Errorf("Blocked = %q, want empty", got)
		}
	})

	t.Run("sidechain_ignored", func(t *testing.T) {
		side := toolResult("toolu_s", blockedExtra)
		side["isSidechain"] = true
		p := write(t,
			prompt("do it"),
			toolUse("toolu_1", "Bash", map[string]any{"command": "echo ok"}),
			toolResult("toolu_1", nil),
			side,
			answer("Done."),
		)
		if got := (Claude{}).Blocked(p); got != "" {
			t.Errorf("Blocked = %q, want empty", got)
		}
	})

	t.Run("missing_tool_use_falls_back_to_category", func(t *testing.T) {
		p := write(t,
			prompt("stop it"),
			toolResult("toolu_missing", blockedExtra),
			answer("What's left is to stop it."),
		)
		if got := (Claude{}).Blocked(p); got != "blocked: destructive or unwanted actions" {
			t.Errorf("Blocked = %q, want %q", got, "blocked: destructive or unwanted actions")
		}
	})
}
