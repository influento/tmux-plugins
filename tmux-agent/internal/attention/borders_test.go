package attention

import (
	"context"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// With @attention_borders off, a split window gets no label line: Borders
// leaves it to the global pane-border-status, and takes back one it set.
func TestBordersOff(t *testing.T) {
	tmuxtest.Require(t, "tmux")
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	c := &Core{Tmux: s.Client}
	ctx := context.Background()
	win := s.MustTmux(t, "display-message", "-p", "-t", "=proj-a:", "#{window_id}")
	s.MustTmux(t, "split-window", "-t", win)
	status := func() string {
		return s.MustTmux(t, "show-options", "-wqv", "-t", win, "pane-border-status")
	}
	if err := c.Borders(ctx, win); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "top" {
		t.Fatalf("before: pane-border-status = %q, want top", got)
	}
	s.MustTmux(t, "set-option", "-g", OptBorders, "off")
	if err := c.Borders(ctx, win); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "" {
		t.Errorf("off: the window's pane-border-status = %q, want none of its own", got)
	}
}

// A window that holds the panel shows no label lines, whatever the
// window's split and the global setting: the panel is the window's full
// height.
func TestBordersWithPanel(t *testing.T) {
	t.Parallel()
	tmuxtest.Require(t, "tmux")
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	c := &Core{Tmux: s.Client}
	ctx := context.Background()
	win := s.MustTmux(t, "display-message", "-p", "-t", "=proj-a:", "#{window_id}")
	s.MustTmux(t, "split-window", "-t", win)
	panel := s.MustTmux(t, "split-window", "-h", "-t", win, "-P", "-F", "#{pane_id}")
	s.MustTmux(t, "set-option", "-p", "-t", panel, sidebar.OptClient, "client-a")
	status := func() string {
		return s.MustTmux(t, "show-options", "-wqv", "-t", win, "pane-border-status")
	}
	if err := c.Borders(ctx, win); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "off" {
		t.Errorf("split window with the panel: pane-border-status = %q, want off", got)
	}
	s.MustTmux(t, "set-option", "-g", OptBorders, "off")
	s.MustTmux(t, "set-option", "-g", "pane-border-status", "top")
	if err := c.Borders(ctx, win); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "off" {
		t.Errorf("borders off, global top, the panel: pane-border-status = %q, want off", got)
	}
}
