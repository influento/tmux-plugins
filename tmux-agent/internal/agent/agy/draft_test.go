package agy_test

import (
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/agy"
)

func TestDraft(t *testing.T) {
	t.Parallel()
	var a agy.Agy
	rule := "\x1b[90m" + strings.Repeat("─", 80) + "\x1b[39m"

	cases := []struct {
		name      string
		screen    string
		wantDraft bool
		wantOK    bool
	}{
		{
			name: "empty box idle",
			screen: strings.Join([]string{
				"  Some previous output",
				rule,
				"\x1b[94m>\x1b[39m",
				rule,
				"? for shortcuts                                         \x1b[33mauto\x1b[2m\x1b[39m · Gemini 4 Neon · medium",
			}, "\n"),
			wantDraft: false,
			wantOK:    true,
		},
		{
			name: "empty box insert mode",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m ",
				rule,
				"\x1b[1m-- INSERT --\x1b[0m \x1b[90m? for shortcuts\x1b[39m",
			}, "\n"),
			wantDraft: false,
			wantOK:    true,
		},
		{
			name: "empty box with faint placeholder",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m \x1b[2mAsk anything...\x1b[0m",
				rule,
				"? for shortcuts",
			}, "\n"),
			wantDraft: false,
			wantOK:    true,
		},
		{
			name: "empty box with gray auto-mode placeholder",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m \x1b[90mAuto mode: edits & safe commands auto-approved (shift+tab to cycle)\x1b[39m",
				rule,
				"? for shortcuts",
			}, "\n"),
			wantDraft: false,
			wantOK:    true,
		},
		{
			name: "single-line draft",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m half a sentence",
				rule,
				"\x1b[1m-- INSERT --\x1b[0m",
			}, "\n"),
			wantDraft: true,
			wantOK:    true,
		},
		{
			name: "single-line draft in visual mode",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m hello worl\x1b[7md\x1b[0m",
				rule,
				"\x1b[1m-- VISUAL --\x1b[0m",
			}, "\n"),
			wantDraft: true,
			wantOK:    true,
		},
		{
			name: "multi-line draft",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m first line",
				"  second line",
				rule,
				"\x1b[1m-- INSERT --\x1b[0m",
			}, "\n"),
			wantDraft: true,
			wantOK:    true,
		},
		{
			name: "slash command draft with autocomplete below",
			screen: strings.Join([]string{
				rule,
				"\x1b[94m>\x1b[39m /model",
				rule,
				"> /model  Set a model",
				"  ↑/↓ Navigate · enter Select · tab Complete",
			}, "\n"),
			wantDraft: true,
			wantOK:    true,
		},
		{
			name: "empty box with running timer banner below",
			screen: strings.Join([]string{
				"  Some previous output",
				rule,
				"\x1b[94m>\x1b[39m",
				rule,
				"  ● [15:52:38] 2m timer running",
				rule,
				"? for shortcuts",
			}, "\n"),
			wantDraft: false,
			wantOK:    true,
		},
		{
			name: "draft with running timer banner below",
			screen: strings.Join([]string{
				"  Some previous output",
				rule,
				"\x1b[94m>\x1b[39m half a sentence",
				rule,
				"  ● [15:52:38] 2m timer running",
				rule,
				"? for shortcuts",
			}, "\n"),
			wantDraft: true,
			wantOK:    true,
		},
		{
			name: "indented markdown rules above box do not confuse scan",
			screen: strings.Join([]string{
				"  ──────",
				"  > quoted text in markdown",
				"  ──────",
				rule,
				"\x1b[94m>\x1b[39m",
				rule,
				"? for shortcuts",
			}, "\n"),
			wantDraft: false,
			wantOK:    true,
		},
		{
			name: "model dialog modal has no input box",
			screen: strings.Join([]string{
				"  Gemini 4 Neon",
				"  Gemini 4 Hydrogen",
				"Keyboard: ↑/↓ Navigate  ←/→ Effort  enter Select  esc Go Back",
			}, "\n"),
			wantDraft: false,
			wantOK:    false,
		},
		{
			name: "shortcuts modal has no input box",
			screen: strings.Join([]string{
				"  ctrl+g   Open prompt in $EDITOR",
				"Keyboard: ↑/↓ Navigate  ←/→ Switch View  esc Close",
			}, "\n"),
			wantDraft: false,
			wantOK:    false,
		},
		{
			name:      "empty screen",
			screen:    "",
			wantDraft: false,
			wantOK:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			draft, ok := a.Draft(tc.screen)
			if draft != tc.wantDraft || ok != tc.wantOK {
				t.Errorf("Draft() = (%v, %v), want (%v, %v)", draft, ok, tc.wantDraft, tc.wantOK)
			}
		})
	}
}
