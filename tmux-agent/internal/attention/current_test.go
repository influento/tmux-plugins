package attention

import (
	"context"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// A panel marks its own client's session ▾, also when its window is in a
// grouped session that another client used last.
func TestPanelMarksItsClientsSession(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	s.MustTmux(t, "new-session", "-d", "-s", "proj-b", "-t", "proj-a")
	s.MustTmux(t, "new-window", "-d", "-t", "proj-a:1")
	panel := s.Display(t, "proj-a:0.0", "#{pane_id}")
	s.Attach(t, "proj-a", 120, 40)
	mine := strings.TrimSpace(s.MustTmux(t, "list-clients", "-F", "#{client_name}"))
	s.MustTmux(t, "set-option", "-p", "-t", panel, "@sidebar_client", mine)
	s.Attach(t, "proj-b", 120, 40)
	s.MustTmux(t, "select-window", "-t", "proj-b:1")
	s.MustTmux(t, "select-window", "-t", "proj-b:0")

	c := &Core{Tmux: &tmux.Client{Socket: s.Socket, Config: s.Config, Env: s.PaneEnv(t, panel)}}
	rows, _, err := c.PickRowsNext(context.Background(), Panel{View: TreeView, Width: 39})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		if r.IsLabel() && r.Label == r.Session {
			got = append(got, escape.ReplaceAllString(r.Display(), ""))
		}
	}
	if want := "▾ proj-a,▸ proj-b"; strings.Join(got, ",") != want {
		t.Errorf("session lines %q, want %q", strings.Join(got, ","), want)
	}
}
