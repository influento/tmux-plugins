package attention

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// Every idle agent shows its cache's state on its row's second line: ♨ and
// how long while it is warm, its first hour too; once it went cold, cold
// and why, in red.
func TestPanelWarmCold(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	s.MustTmux(t, "set-option", "-g", "@color_red", "#f38ba8")
	s.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", "beta")
	s.MustTmux(t, "rename-window", "-t", "proj-a:0", "alpha")
	now := time.Unix(1_000_000, 0)
	c := &Core{Tmux: s.Client, Now: func() time.Time { return now }}
	at := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).Unix(), 10) }
	for target, warm := range map[string]string{
		"proj-a:alpha": at(-10*time.Minute) + " " + at(50*time.Minute),
		"proj-a:beta":  at(-2*time.Hour) + " " + at(-time.Minute) + " on screen",
	} {
		cmd := s.Display(t, target, "#{pane_current_command}")
		s.MustTmux(t, "set-option", "-p", "-t", target, "@agent", cmd)
		s.MustTmux(t, "set-option", "-p", "-t", target, "@attention", "idle")
		s.MustTmux(t, "set-option", "-p", "-t", target, OptWarm, warm)
	}
	rows, _, err := c.PickRowsNext(context.Background(), Panel{View: TreeView, Width: 39})
	if err != nil {
		t.Fatal(err)
	}
	second := map[string]string{}
	for _, r := range rows {
		if _, l, ok := strings.Cut(r.Display(), "\n"); ok {
			second[r.Window] = l
		}
	}
	if got := second["alpha"]; !strings.Contains(got, "♨  10m") {
		t.Errorf("warm in its first hour: %q, want ♨  10m", got)
	}
	if got, want := second["beta"], "\x1b[38;2;243;139;168mcold · on screen"; !strings.Contains(got, want) {
		t.Errorf("gone cold: %q, want %q", got, want)
	}
}
