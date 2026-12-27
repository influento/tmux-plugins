package claude

import (
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

func TestPrice(t *testing.T) {
	t.Parallel()
	opus := tally.Rates{Input: 4, Write5m: 5, Write1h: 8, Read: 0.20, Output: 20}
	sonnet := tally.Rates{Input: 2, Write5m: 2.50, Write1h: 4, Read: 0.10, Output: 10}
	for _, tc := range []struct {
		model  string
		want   tally.Rates
		wantOK bool
	}{
		{"claude-opus-5-6", opus, true},
		{"claude-opus-5-5", opus, true},
		{"claude-sonnet-5-6", sonnet, true},
		{"claude-sonnet-5-5", sonnet, true},
		{"claude-unknown", tally.Rates{}, false},
	} {
		got, ok := (Claude{}).Price(tc.model)
		if want := (tally.Price{Rates: tc.want}); ok != tc.wantOK || got != want {
			t.Errorf("Price(%q) = %+v, %v; want %+v, %v", tc.model, got, ok, want, tc.wantOK)
		}
	}
}
