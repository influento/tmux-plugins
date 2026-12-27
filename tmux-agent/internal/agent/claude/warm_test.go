package claude

import (
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// Claude Code's idle sessions are kept warm for 24 h, the user's choice.
func TestWarmFor(t *testing.T) {
	t.Parallel()
	if got := (Claude{}).WarmFor(); got != 24*time.Hour {
		t.Errorf("WarmFor = %v, want 24h", got)
	}
}

// RewindKey goes to the ping on the list of prompts, whatever the other
// prompts say, and to Restore conversation on the ways to restore.
func TestRewindKey(t *testing.T) {
	t.Parallel()
	const list = " Rewind\n Restore the conversation to the point before…\n\n"
	const ways = " Rewind\n\n  │ " + adapter.WarmPrompt + "\n\n"
	cases := []struct {
		name, screen, want string
	}{
		{"list, cursor on current", list + "  fix it\n  " + adapter.WarmPrompt + "\n❯ (current)\n", "Up"},
		{"list, cursor on ping", list + "  fix it\n❯ " + adapter.WarmPrompt + "\n  (current)\n", "Enter"},
		{"list, a prompt has the choice's words", list + "  why does Restore conversation fail?\n❯ " + adapter.WarmPrompt + "\n  (current)\n", "Enter"},
		{"list, cursor on a prompt with the choice's words", list + "❯ why does Restore conversation fail?\n  " + adapter.WarmPrompt + "\n  (current)\n", "Down"},
		{"list, cursor on a prompt that is the choice", list + "❯ Restore conversation\n  " + adapter.WarmPrompt + "\n  (current)\n", "Down"},
		{"ways, cursor on the choice", ways + "❯ Restore conversation\n  Never mind\n", "Enter"},
		{"ways, cursor above the choice", ways + "❯ Restore code and conversation\n  Restore conversation\n  Never mind\n", "Down"},
		{"ways, cursor below the choice", ways + "  Restore conversation\n❯ Never mind\n", "Up"},
		{"ways, numbered in a border", "╭─ Rewind ─╮\n│ " + adapter.WarmPrompt + " │\n│ ❯ 1. Restore conversation │\n│   2. Never mind │\n", "Enter"},
		{"no rewind", "❯ " + adapter.WarmPrompt + "\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := (Claude{}).RewindKey(tc.screen, adapter.WarmPrompt); got != tc.want {
				t.Errorf("RewindKey = %q, want %q", got, tc.want)
			}
		})
	}
}
