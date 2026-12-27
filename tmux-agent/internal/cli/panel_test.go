package cli

import (
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// ctrl-x in the panel kills the row it is on: a pane, a window or a
// session. A kill that would end a session follows the session's rule: the
// last session stays, as the terminal would close with it.
func TestKillRow(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	s.MustTmux(t, "split-window", "-d", "-t", "=proj-a:0", ";",
		"new-window", "-d", "-t", "=proj-a:1", ";",
		"new-session", "-d", "-s", "proj-b")
	s.InPane(t, s.Display(t, "=proj-b:0", "#{pane_id}"))
	windows := func() string {
		return s.MustTmux(t, "list-windows", "-a", "-F", "#{session_name}:#{window_index}/#{window_panes}")
	}

	steps := []struct {
		target, want string
	}{
		{"=proj-a:0.1", "proj-a:0/1\nproj-a:1/1\nproj-b:0/1"}, // a pane of a split window
		{"=proj-a:1", "proj-a:0/1\nproj-b:0/1"},               // a window
		{"=proj-a:0.0", "proj-b:0/1"},                         // the last pane of a session
		{"=proj-b:0", "proj-b:0/1"},                           // the last session: refused
		{"=proj-b:0.0", "proj-b:0/1"},
		{"=proj-b:", "proj-b:0/1"},
	}
	for _, st := range steps {
		if _, code := run(t, "kill", st.target); code != 0 {
			t.Fatalf("kill %s: exit %d", st.target, code)
		}
		if got := windows(); got != st.want {
			t.Fatalf("after kill %s: windows\n%s\nwant\n%s", st.target, got, st.want)
		}
	}
}

// A session killed from the panel keeps its clients: each one moves to
// another session first, so its terminal stays open (detach-on-destroy is
// on by default).
func TestKillSessionKeepsItsClient(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	s.MustTmux(t, "new-session", "-d", "-s", "proj-b")
	c := s.Attach(t, "proj-a", 100, 30)
	s.InPane(t, s.Display(t, "=proj-b:0", "#{pane_id}"))
	if _, code := run(t, "kill", "=proj-a:"); code != 0 {
		t.Fatalf("kill exit %d", code)
	}
	if got := s.MustTmux(t, "list-sessions", "-F", "#{session_name}"); got != "proj-b" {
		t.Errorf("sessions = %q, want proj-b", got)
	}
	if exited, _ := c.Exited(); exited {
		t.Fatal("the client exited with its session")
	}
	if got := s.MustTmux(t, "list-clients", "-F", "#{client_session}"); got != "proj-b" {
		t.Errorf("client on %q, want proj-b", got)
	}
}

// Killing by pane or window id kills that exact target even after panes
// renumber, and a stale id whose pane or window is already gone kills
// nothing.
func TestKillRowByID(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	p0 := s.Display(t, "=proj-a:0", "#{pane_id}")
	p1 := s.MustTmux(t, "split-window", "-d", "-t", "=proj-a:0", "-P", "-F", "#{pane_id}")
	w0 := s.Display(t, "=proj-a:0", "#{window_id}")
	w1 := s.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	s.MustTmux(t, "new-session", "-d", "-s", "proj-b")
	wb := s.Display(t, "=proj-b:0", "#{window_id}")
	pb := s.Display(t, "=proj-b:0", "#{pane_id}")
	s.InPane(t, pb)

	windows := func() string {
		return s.MustTmux(t, "list-windows", "-a", "-F", "#{session_name}:#{window_id}/#{window_panes}")
	}

	// Kill pane p0 by id: p1 becomes index 0 and survives.
	if _, code := run(t, "kill", p0); code != 0 {
		t.Fatalf("kill %s: exit %d", p0, code)
	}
	if got := s.MustTmux(t, "list-panes", "-t", w0, "-F", "#{pane_id}"); got != p1 {
		t.Fatalf("after kill %s: panes = %q, want %q", p0, got, p1)
	}
	// Stale pane id p0 must not kill p1 (which now holds index 0).
	if _, code := run(t, "kill", p0); code != 0 {
		t.Fatalf("stale kill %s: exit %d", p0, code)
	}
	if got := s.MustTmux(t, "list-panes", "-t", w0, "-F", "#{pane_id}"); got != p1 {
		t.Fatalf("after stale kill %s: panes = %q, want %q", p0, got, p1)
	}

	// Kill window w1 by id, then repeat stale w1: w0 must survive.
	if _, code := run(t, "kill", w1); code != 0 {
		t.Fatalf("kill %s: exit %d", w1, code)
	}
	if _, code := run(t, "kill", w1); code != 0 {
		t.Fatalf("stale kill %s: exit %d", w1, code)
	}
	want := "proj-a:" + w0 + "/1\nproj-b:" + wb + "/1"
	if got := windows(); got != want {
		t.Fatalf("after kill %s: windows\n%s\nwant\n%s", w1, got, want)
	}

	// Kill last pane of proj-a by id: proj-a closes.
	if _, code := run(t, "kill", p1); code != 0 {
		t.Fatalf("kill %s: exit %d", p1, code)
	}
	want = "proj-b:" + wb + "/1"
	if got := windows(); got != want {
		t.Fatalf("after kill %s: windows\n%s\nwant\n%s", p1, got, want)
	}

	// Last session's window/pane by id: refused.
	for _, target := range []string{wb, pb} {
		if _, code := run(t, "kill", target); code != 0 {
			t.Fatalf("kill %s: exit %d", target, code)
		}
		if got := windows(); got != want {
			t.Fatalf("after kill %s: windows\n%s\nwant\n%s", target, got, want)
		}
	}
}
