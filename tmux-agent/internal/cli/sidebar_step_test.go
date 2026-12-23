package cli_test

import (
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// prefix n and prefix p (sidebar step) take the client to the next window and
// back, and the panel's cursor to its row, which opens.
func TestPanelStepOpensRow(t *testing.T) {
	t.Parallel()
	s, origin, panel := openPanel(t, []string{"new-window", "-d", "-t", "=proj-a:1", "-n", "w-two"})
	client := s.Display(t, panel, "#{"+sidebar.OptClient+"}")
	for _, tc := range []struct{ spec, window string }{{"+", "w-two"}, {"-", "w-one"}} {
		if out, err := s.Command(t, origin, "tmux-agent", "sidebar", "step", client, tc.spec).CombinedOutput(); err != nil {
			t.Fatalf("sidebar step %s: %v: %s", tc.spec, err, out)
		}
		if got := s.Display(t, "=proj-a:", "#{window_name}"); got != tc.window {
			t.Errorf("step %s went to %s, want %s", tc.spec, got, tc.window)
		}
		tmuxtest.WaitFor(t, 5*time.Second, "the cursor on "+tc.window, func() bool {
			for l := range strings.SplitSeq(s.MustTmux(t, "capture-pane", "-p", "-t", panel), "\n") {
				if strings.HasPrefix(l, "▌") && strings.Contains(l, tc.window) {
					return true
				}
			}
			return false
		})
	}
}
