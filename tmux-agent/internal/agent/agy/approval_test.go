package agy_test

import (
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

func TestApprovalPrompt(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	rule := "\x1b[90m" + strings.Repeat("─", 80) + "\x1b[39m"

	cases := []struct {
		name        string
		screen      string
		wantWaiting bool
		wantReason  string
	}{
		{
			name: "guarded file edit with Reason line",
			screen: strings.Join([]string{
				"Pending edit",
				rule,
				"Reason: Guarded by workshop: confirm edit to .agents/hooks/guard.py.",
				"/src/proj-a/.agents/hooks/guard.py +5 -4",
				"1  + print(ALLOW)",
				"",
				"Accept this file edit?",
				"\x1b[94m> 1. Yes, accept this change\x1b[39m",
				"  2. No, reject this change",
				"",
				"↑/↓ Navigate · f full diff",
				"esc to cancel                                  auto · Gemini 4 Neon · medium",
			}, "\n"),
			wantWaiting: true,
			wantReason:  "Guarded by workshop: confirm edit to .agents/hooks/guard.py.",
		},
		{
			name: "pending edit without Reason line uses question",
			screen: strings.Join([]string{
				"Pending edit",
				rule,
				"/src/proj-a/main.go +1 -1",
				"",
				"Accept this file edit?",
				"> 1. Yes, accept this change",
				"  2. No, reject this change",
				"",
				"↑/↓ Navigate · f full diff",
				"esc to cancel",
			}, "\n"),
			wantWaiting: true,
			wantReason:  "Accept this file edit?",
		},
		{
			name: "command approval with cursor on option 2",
			screen: strings.Join([]string{
				"Pending command",
				rule,
				"  git push origin main",
				"",
				"Run this command?",
				"  1. Yes, allow once",
				"> 2. No, reject",
				"",
				"↑/↓ Navigate",
				"esc to cancel",
			}, "\n"),
			wantWaiting: true,
			wantReason:  "Run this command?",
		},
		{
			name: "slash autocomplete is not an approval prompt",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m /model",
				rule,
				"> /model  Set a model",
				"  ↑/↓ Navigate · enter Select · tab Complete",
				"-- INSERT -- esc to cancel                     auto · Gemini 4 Neon · medium",
			}, "\n"),
			wantWaiting: false,
		},
		{
			name: "idle input box is not an approval prompt",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m",
				rule,
				"? for shortcuts                                auto · Gemini 4 Neon · medium",
			}, "\n"),
			wantWaiting: false,
		},
		{
			name: "model dialog is not an approval prompt",
			screen: strings.Join([]string{
				"  Gemini 4 Neon",
				"  Gemini 4 Hydrogen",
				"Keyboard: ↑/↓ Navigate  ←/→ Effort  enter Select  esc Go Back",
			}, "\n"),
			wantWaiting: false,
		},
		{
			name:        "empty screen",
			screen:      "",
			wantWaiting: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reason, waiting := a.ApprovalPrompt(tc.screen)
			if waiting != tc.wantWaiting {
				t.Fatalf("ApprovalPrompt() waiting = %v, want %v (reason=%q)", waiting, tc.wantWaiting, reason)
			}
			if waiting && reason != tc.wantReason {
				t.Errorf("ApprovalPrompt() reason = %q, want %q", reason, tc.wantReason)
			}
		})
	}
}
