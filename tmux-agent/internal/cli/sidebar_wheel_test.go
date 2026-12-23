package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/selftest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// A turn of the wheel over the status line, with the panel open, takes the
// client to the window it ends on, past those between, and the panel's
// cursor with it; one tick goes to the window beside.
func TestWheelSkipsWindows(t *testing.T) {
	tmuxtest.Require(t, "tmux", "fzf")
	sb := tmuxtest.NewSandbox(t)
	selftest.Install(t, sb)
	s := tmuxtest.StartIn(t, sb, tmuxtest.Options{Session: "proj-a"})
	origin := s.Display(t, "=proj-a:0", "#{pane_id}")
	s.MustTmux(t, "rename-window", "-t", "=proj-a:0", "w-0", ";", "set-option", "-g", "mouse", "on")
	for i := 1; i < 9; i++ {
		s.MustTmux(t, "new-window", "-d", "-n", fmt.Sprintf("w-%d", i))
	}
	client := s.Attach(t, "proj-a", 120, 31)
	name := s.MustTmux(t, "list-clients", "-F", "#{client_name}")
	for _, args := range [][]string{{"tmux-init"}, {"popup", name}} {
		if out, err := s.Command(t, origin, "tmux-agent", args...).CombinedOutput(); err != nil {
			t.Fatalf("tmux-agent %v: %v: %s", args, err, out)
		}
	}
	panel := strings.TrimSpace(s.MustTmux(t, "list-panes", "-a", "-F", "#{?#{"+sidebar.OptClient+"},#{pane_id},}"))
	log := filepath.Join(sb.StateHome, "tmux-agent", "log")
	settled := func(window string) {
		t.Helper()
		tmuxtest.WaitFor(t, 5*time.Second, "the panel's cursor on "+window+" and the burst over", func() bool {
			return s.Display(t, "=proj-a:", "#{window_name}") == window && s.Display(t, "=proj-a:", "#{SIDEBAR_WHEELING}") == "" &&
				slices.ContainsFunc(strings.Split(s.MustTmux(t, "capture-pane", "-p", "-t", panel), "\n"), func(l string) bool {
					return strings.HasPrefix(l, "▌") && strings.Contains(l, window)
				})
		})
	}
	settled("w-0")
	const down, up = "\x1b[<65;15;31M", "\x1b[<64;15;31M" // over the window list, on the last line
	wheels := regexp.MustCompile(`wheel [+-]\d+`)
	for _, tc := range []struct{ name, ticks, window, jump string }{
		{"one tick", down, "w-1", ""},
		{"six ticks", strings.Repeat(down, 6), "w-7", "wheel +5"},
		{"down and up", strings.Repeat(up, 5) + strings.Repeat(down, 2), "w-4", "wheel -2"},
		{"past the last window", strings.Repeat(down, 6), "w-1", "wheel +5"},
	} {
		before, _ := os.ReadFile(log)
		client.Type(t, tc.ticks)
		settled(tc.window)
		after, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if got := wheels.FindString(string(after[len(before):])); got != tc.jump {
			t.Errorf("%s: the log has %q, want %q:\n%s", tc.name, got, tc.jump, after[len(before):])
		}
	}
}
