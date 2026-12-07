package agy_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

// agy's screen as capture-pane -e shows it, shaped after agy 1.5.25: the
// banner (logo, version, account, model, folder) at the top, the
// conversation below it, the input box at the bottom.
func TestEmptyChatScreen(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	wide := "\x1b[90m" + strings.Repeat("─", 120) + "\x1b[39m"
	banner := []string{
		"",
		"      \x1b[38;5;179m▄\x1b[38;5;208m▀▀\x1b[49m▄\x1b[39m        \x1b[1m\x1b[94mAntigravity CLI 1.5.25\x1b[0m",
		"     ▀▀▀▀▀▀       \x1b[90muser-a@example.org (plan-a)\x1b[39m",
		"    ▀▀▀▀▀▀▀▀      \x1b[90mGemini 4 Neon (Medium)\x1b[39m",
		"   ▄▀▀    ▀▀▄     \x1b[90m~/proj-a\x1b[39m",
		"  ▄▀▀      ▀▀▄",
	}
	box := func(input string) []string {
		return []string{
			wide, "\x1b[94m>\x1b[39m" + input, wide,
			"? for shortcuts                       \x1b[33mauto\x1b[2m\x1b[39m · Gemini 4 Neon · medium",
		}
	}
	blank := func(n int) []string { return make([]string, n) }
	screen := func(parts ...[]string) string {
		var lines []string
		for _, p := range parts {
			lines = append(lines, p...)
		}
		return strings.Join(lines, "\n")
	}
	cases := []struct {
		name   string
		screen string
		want   bool
	}{
		{"a new chat", screen(banner, blank(20), box("")), true},
		{"a new chat with the placeholder", screen(banner, blank(20), box(" \x1b[90mAuto mode: edits & safe commands auto-approved\x1b[39m")), true},
		{"a new chat with a draft", screen(banner, blank(20), box(" half a sentence")), true},
		{"a conversation under the banner", screen(banner, blank(1), []string{
			"\x1b[90m" + strings.Repeat("─", 60) + "\x1b[39m",
			"> Reply with only: ok",
			"",
			"  ok",
		}, blank(15), box("")), false},
		{"a conversation that scrolled the banner away", screen([]string{"  ok", "> next question", "  an answer"}, blank(20), box("")), false},
		{"no input box: a dialog", screen(banner, blank(20), []string{wide, "Select a model:", "  gemini-4-neon"}), false},
		{"booting", "Loading Antigravity...\n", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := a.EmptyChat(tc.screen); got != tc.want {
				t.Errorf("EmptyChat = %v, want %v", got, tc.want)
			}
		})
	}
}

// /new and /clear send no hook; agy writes its input history at them.
func TestWatchedFiles(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	got := a.WatchedFiles("/state/brain/conv-a/.system_generated/logs/transcript.jsonl")
	if want := []string{"/state/history.jsonl"}; !slices.Equal(got, want) {
		t.Errorf("WatchedFiles = %q, want %q", got, want)
	}
	if got := a.WatchedFiles("/elsewhere/transcript.jsonl"); got != nil {
		t.Errorf("WatchedFiles of a transcript outside brain = %q, want none", got)
	}
}
