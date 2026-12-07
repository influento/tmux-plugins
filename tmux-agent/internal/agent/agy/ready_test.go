package agy

import "testing"

func TestStartupReady(t *testing.T) {
	t.Parallel()
	var a Agy
	rule := "────────────────────────────────────────────────────────────"
	cases := []struct {
		name   string
		screen string
		want   bool
	}{
		{
			name:   "empty screen",
			screen: "",
			want:   false,
		},
		{
			name:   "booting banner without input box",
			screen: "Loading Antigravity...\nConnecting to language server...",
			want:   false,
		},
		{
			name: "ready empty input box",
			screen: "Antigravity CLI\n\n" +
				rule + "\n" +
				"> \n" +
				rule + "\n" +
				"auto · Gemini · medium\n",
			want: true,
		},
		{
			name: "ready with placeholder and SGR escapes",
			screen: "\x1b[90m" + rule + "\x1b[0m\n" +
				"\x1b[1m>\x1b[0m \x1b[2mAsk anything...\x1b[0m\n" +
				"\x1b[90m" + rule + "\x1b[0m\n",
			want: true,
		},
		{
			name:   "indented markdown divider is not an input box",
			screen: "  ──────\n> quoted text\n  ──────\n",
			want:   false,
		},
		{
			name:   "rules without prompt mark",
			screen: rule + "\nSelect a model:\n" + rule + "\n",
			want:   false,
		},
		{
			name:   "adjacent rules with no input line",
			screen: rule + "\n" + rule + "\n",
			want:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := a.StartupReady(tc.screen); got != tc.want {
				t.Errorf("StartupReady = %v, want %v", got, tc.want)
			}
		})
	}
}
