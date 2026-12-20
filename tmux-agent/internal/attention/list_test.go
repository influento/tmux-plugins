package attention

import (
	"context"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// An agent's row outside git shows the agent's folder on its second line,
// not the folder its pane's process started in.
func TestPanelAgentFolder(t *testing.T) {
	t.Parallel()
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	cmd := s.Display(t, "proj-a:0", "#{pane_current_command}")
	s.MustTmux(t, "set-option", "-p", "-t", "proj-a:0", "@agent", cmd)
	s.MustTmux(t, "set-option", "-p", "-t", "proj-a:0", "@agent_cwd", "/work-x/proj-cwd")
	c := &Core{Tmux: s.Client}
	rows, err := c.PickRows(context.Background(), Panel{View: TreeView, Width: 39})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, l, ok := strings.Cut(r.Display(), "\n"); ok {
			if !strings.Contains(l, "proj-cwd") {
				t.Errorf("second line %q, want the agent's folder proj-cwd", l)
			}
			return
		}
	}
	t.Errorf("no agent row with a second line in %+v", rows)
}
