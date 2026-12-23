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

// A hard spin of the wheel over the panel ends with the wheel: fzf ran a
// shell for each tick, and the client went on through the windows for
// seconds after the last one.
func TestPanelWheelSpin(t *testing.T) {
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
	on := func(window string) bool {
		return s.Display(t, "=proj-a:", "#{window_name}") == window &&
			slices.ContainsFunc(strings.Split(s.MustTmux(t, "capture-pane", "-p", "-t", panel), "\n"), func(l string) bool {
				return strings.HasPrefix(l, "▌") && strings.Contains(l, window)
			})
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the panel's cursor on w-0", func() bool { return on("w-0") })
	const down, up = "\x1b[<65;10;10M", "\x1b[<64;10;10M" // over the panel
	for _, tick := range []struct{ keys, window string }{{down, "w-1"}, {down, "w-2"}, {up, "w-1"}, {up, "w-0"}} {
		client.Type(t, tick.keys)
		tmuxtest.WaitFor(t, 5*time.Second, "one tick to take the client to "+tick.window, func() bool { return on(tick.window) })
	}
	before, _ := os.ReadFile(log)
	start := time.Now()
	// 413 ticks, down and up the list, that end three windows above the last.
	client.Type(t, strings.Repeat(strings.Repeat(down, 10)+strings.Repeat(up, 10), 20)+strings.Repeat(down, 10)+strings.Repeat(up, 3))
	t.Cleanup(func() {
		if t.Failed() {
			after, _ := os.ReadFile(log)
			t.Logf("client on %s\n%s\n%s", s.Display(t, "=proj-a:", "#{window_name}"), s.MustTmux(t, "capture-pane", "-p", "-t", panel), after[len(before):])
		}
	})
	tmuxtest.WaitFor(t, 6*time.Second, "the client on w-5 to stay", func() bool {
		for range 5 {
			if !on("w-5") {
				return false
			}
			time.Sleep(100 * time.Millisecond)
		}
		return true
	})
	took := time.Since(start) - 500*time.Millisecond
	after, _ := os.ReadFile(log)
	moves := strings.Count(string(after[len(before):]), "go to the row in .want")
	t.Logf("%d windows shown, settled after %v", moves, took)
	if most := 10; moves > most {
		t.Errorf("a spin of 413 ticks took the client to %d windows, want at most %d", moves, most)
	}
}
