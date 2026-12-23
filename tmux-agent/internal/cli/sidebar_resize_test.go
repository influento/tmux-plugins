package cli_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// The panel's rows follow its width: rows read while it was zoomed (the
// window's full width) are read again when it is back at its own. A
// panel alone in its window, which a closed window leaves, is as wide.
func TestPanelRowsFollowItsWidth(t *testing.T) {
	t.Parallel()
	s, origin, panel := openPanel(t)
	if out, err := s.Command(t, origin, "tmux-agent", "flag", "done", "--pane", origin).CombinedOutput(); err != nil {
		t.Fatalf("flag: %v: %s", err, out)
	}
	s.WaitForContent(t, panel, "w-one")
	// Two hours old: the next tick, which reads the rows again, is an
	// hour away.
	s.MustTmux(t, "set-option", "-p", "-t", origin, "@attention_at", strconv.FormatInt(time.Now().Add(-2*time.Hour).Unix(), 10))

	s.MustTmux(t, "resize-pane", "-Z", "-t", panel)
	s.MustTmux(t, "rename-window", "-t", "=proj-a:0", "w-wide") // a reload at the full width
	tmuxtest.WaitFor(t, 5*time.Second, "rows read at the full width", func() bool {
		for _, l := range strings.Split(s.MustTmux(t, "capture-pane", "-p", "-t", panel), "\n") {
			if strings.Contains(l, "w-wide") && strings.HasSuffix(strings.TrimRight(l, " "), "2h") && len(l) > 60 {
				return true
			}
		}
		return false
	})
	s.MustTmux(t, "resize-pane", "-Z", "-t", panel)
	tmuxtest.WaitFor(t, 5*time.Second, "rows that fit the panel again", func() bool {
		text := s.MustTmux(t, "capture-pane", "-p", "-t", panel)
		return strings.Contains(text, " 2h") && !strings.Contains(text, "…")
	})
}

// A resize that keeps the panel's width reads no rows: a window shown for
// the first time gives the panel a line more for a moment, and the reload
// stopped the one that opens the row a move went to. The command runs in
// the pane the panel opened from: its files are not the panel's.
func TestPanelResizeKeepsRowsOfItsWidth(t *testing.T) {
	t.Parallel()
	s, origin, _ := openPanel(t)
	run := func(cols string, args ...string) string {
		t.Helper()
		cmd := s.Command(t, origin, "tmux-agent", args...)
		cmd.Env = append(cmd.Env, "FZF_COLUMNS="+cols, "FZF_HEADER_LABEL=tree")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("tmux-agent %v: %v", args, err)
		}
		return string(out)
	}
	run("40", "pick-rows", "--fzf")
	for _, tc := range []struct {
		cols  string
		reads bool
	}{{"40", false}, {"80", true}} {
		out := run(tc.cols, "pick-key", "resize")
		if got := strings.Contains(out, "reload-sync("); got != tc.reads || !strings.Contains(out, "change-header(") {
			t.Errorf("a resize to %s columns prints %q; want a header, and a read %v", tc.cols, out, tc.reads)
		}
	}
}
