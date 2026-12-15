package claude

import (
	"testing"
	"time"
)

// Claude Code's idle sessions are kept warm for 24 h, the user's choice.
func TestWarmFor(t *testing.T) {
	t.Parallel()
	if got := (Claude{}).WarmFor(); got != 24*time.Hour {
		t.Errorf("WarmFor = %v, want 24h", got)
	}
}
