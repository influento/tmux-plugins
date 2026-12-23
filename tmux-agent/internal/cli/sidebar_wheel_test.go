package cli_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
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
		defer func() {
			if t.Failed() {
				l, _ := os.ReadFile(log)
				t.Logf("client on %s, wheeling %q, panel:\n%s\nlog:\n%s", s.Display(t, "=proj-a:", "#{window_name}"),
					s.Display(t, "=proj-a:", "#{SIDEBAR_WHEELING}"), s.MustTmux(t, "capture-pane", "-p", "-t", panel), l)
			}
		}()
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

// A place that read the panel's files before the wheel moved the client
// leaves the row the wheel noted: it wrote the window the client had left
// over it, and the cursor waited there for a go that was over.
func TestPanelPlaceDuringWheel(t *testing.T) {
	s, panel, client, two, files := openQuietPanel(t)
	if err := os.Remove(files + ".want"); err != nil {
		t.Fatal(err)
	}
	// Place notes the client's window on the panel just before it writes.
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.Relay(t, func(c tmuxtest.Sent) bool {
		if slices.Contains(c.Args, sidebar.OptWent) && slices.Contains(c.Args, "set-option") {
			first := false
			once.Do(func() { first = true })
			if first {
				close(held)
				<-release
			}
		}
		return true
	})
	place := s.Command(t, panel, "tmux-agent", "pick-key", "place", client)
	var out strings.Builder
	place.Stdout, place.Stderr = &out, &out
	if err := place.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("place noted no window")
	}
	// The end of a burst one window on, as WheelBinding leaves it.
	s.MustTmux(t, "set-environment", "-gh", "SIDEBAR_WHEEL", "1", ";", "set-environment", "-gh", "SIDEBAR_WHEELING", "2", ";",
		"wait-for", "-S", sidebar.WheelEnd)
	wheel, werr := s.Command(t, panel, "tmux-agent", "sidebar", "wheel", client).CombinedOutput()
	close(release)
	if err := errors.Join(werr, place.Wait()); err != nil {
		t.Fatalf("wheel %s, place %s: %v", wheel, out.String(), err)
	}
	if got := s.MustTmux(t, "list-clients", "-F", "=#{session_name}:#{window_index}"); got != "=proj-a:1" {
		t.Fatalf("client on %s after the wheel, want =proj-a:1", got)
	}
	if data, err := os.ReadFile(files + ".want"); err != nil || string(data) != two {
		t.Errorf(".want = %q, %v after place, want %s, the wheel's row", data, err, two)
	}
	after, err := s.Command(t, panel, "tmux-agent", "pick-key", "place", client).CombinedOutput()
	if err != nil || !strings.Contains(string(after), "pos(2)") { // the rows: proj-a, w-two, w-one
		t.Errorf("the next place printed %q, %v, want the cursor on row 2, w-two's", after, err)
	}
}

// A resize between a place's move of the cursor and fzf's focus event for
// it leaves the client where it is: the event named the header the resize
// changed, and the client went to the cursor's row as at a click.
func TestPanelResizeAfterPlace(t *testing.T) {
	s, _, _, two, files := openQuietPanel(t)
	postPanel(t, files+".sock", "unbind(focus)+pos(2)+rebind(focus)+change-header(x)")
	tmuxtest.WaitFor(t, 5*time.Second, "the cursor on w-two", func() bool { return panelCursor(t, files+".sock") == "=proj-a:1" })
	// fzf runs this after the focus event of the move.
	ran := filepath.Join(t.TempDir(), "ran")
	postPanel(t, files+".sock", "execute-silent(touch "+ran+")")
	tmuxtest.WaitFor(t, 5*time.Second, "fzf's next action", func() bool { _, err := os.Stat(ran); return err == nil })
	if data, _ := os.ReadFile(files + ".want"); string(data) == two {
		t.Error("the focus event of a place's move asked the client to go to w-two")
	}
	if got := s.MustTmux(t, "list-clients", "-F", "=#{session_name}:#{window_index}"); got != "=proj-a:0" {
		t.Errorf("client on %s, want =proj-a:0, where it was", got)
	}
}

// A row that leaves its repository's group leaves the client there, as at
// a /clear, which drops the window's git label until the new session sets
// it: the panel's cursor falls on the next group's rule line, and its step
// off that line is no move of the user's.
func TestPanelRowLeavesGroup(t *testing.T) {
	var pane string
	s, _, panel := openPanelAfter(t, func(s *tmuxtest.Server, origin string) {
		for _, w := range []struct{ name, repo string }{{"w-two", "repo-a"}, {"w-three", "repo-a"}, {"w-four", "repo-b"}, {"w-five", "repo-b"}} {
			pane := s.MustTmux(t, "new-window", "-d", "-n", w.name, "-P", "-F", "#{pane_id}")
			for _, args := range [][]string{{"flag", "working"}, {"report", "--source", "git", "--text", "main", "--token", "repo=" + w.repo}} {
				if out, err := s.Command(t, origin, "tmux-agent", append(args, "--pane", pane)...).CombinedOutput(); err != nil {
					t.Fatalf("tmux-agent %v: %v: %s", args, err, out)
				}
			}
		}
		s.MustTmux(t, "select-window", "-t", "=proj-a:w-four")
		pane = s.Display(t, "=proj-a:w-four", "#{pane_id}")
	})
	socket := s.Display(t, panel, "#{"+sidebar.OptListen+"}")
	waitPanelRows(t, socket, "=proj-a:3", "=proj-a:1", "=proj-a:2", "=proj-a:3", "=proj-a:4", "=proj-a:0")
	if out, err := s.Command(t, pane, "tmux-agent", "report", "--source", "git", "--clear", "--pane", pane).CombinedOutput(); err != nil {
		t.Fatalf("report --clear: %v: %s", err, out)
	}
	waitPanelRows(t, socket, "=proj-a:3", "=proj-a:3", "=proj-a:1", "=proj-a:2", "=proj-a:4", "=proj-a:0")
	if got := s.MustTmux(t, "list-clients", "-F", "#{window_name}"); got != "w-four" {
		t.Errorf("client on %s, want w-four", got)
	}
}
