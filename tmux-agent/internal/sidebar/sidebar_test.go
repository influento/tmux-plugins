package sidebar_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/foreground"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// env is a private server with one attached client on proj-a, 120×31
// (one status line: windows are 120×30).
type env struct {
	*tmuxtest.Server
	side   *sidebar.Sidebar
	client string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	tmuxtest.Require(t, "tmux")
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a", Width: 120, Height: 30})
	s.Attach(t, "proj-a", 120, 31)
	client := s.MustTmux(t, "list-clients", "-F", "#{client_name}")
	side := &sidebar.Sidebar{
		Tmux:    s.Client,
		Command: func(client, origin string) string { return "exec sleep 600" },
		Labels:  attention.LabelLines,
	}
	return &env{Server: s, side: side, client: client}
}

func (e *env) ctx() context.Context { return context.Background() }

func (e *env) follow(t *testing.T) {
	t.Helper()
	_, err := e.side.Follow(e.ctx())
	must(t, err)
}

// panel is the client's panel pane, "" for none.
func (e *env) panel(t *testing.T) string {
	t.Helper()
	p, err := e.side.PanelOf(e.ctx(), e.client)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type geo struct{ left, top, width, height int }

func (e *env) geo(t *testing.T, pane string) geo {
	t.Helper()
	f := strings.Fields(e.Display(t, pane, "#{pane_left} #{pane_top} #{pane_width} #{pane_height}"))
	n := func(i int) int { v, _ := strconv.Atoi(f[i]); return v }
	return geo{n(0), n(1), n(2), n(3)}
}

// wantPanel checks the panel sits in window w at the left edge, full
// height, 40 wide, and the main panes fill the rest.
func (e *env) wantPanel(t *testing.T, w string) {
	t.Helper()
	p := e.panel(t)
	if p == "" {
		t.Fatal("no panel")
	}
	if got := e.Display(t, p, "#{window_id}"); got != w {
		t.Fatalf("panel in %s, want %s", got, w)
	}
	g := e.geo(t, p)
	height, _ := strconv.Atoi(e.Display(t, w, "#{window_height}"))
	width, _ := strconv.Atoi(e.Display(t, w, "#{window_width}"))
	if g != (geo{0, 0, 40, height}) {
		t.Errorf("panel at %+v, want the left edge, 40 wide, %d high", g, height)
	}
	for id := range strings.FieldsSeq(e.MustTmux(t, "list-panes", "-t", w, "-F", "#{pane_id}")) {
		if id == p {
			continue
		}
		g := e.geo(t, id)
		if g.left < 41 || g.left+g.width > width || g.width < 5 {
			t.Errorf("main pane %s at %+v: not in the 41..%d columns", id, g, width)
		}
	}
}

// wantFull checks window w has no panel and its panes span its width.
func (e *env) wantFull(t *testing.T, w string) {
	t.Helper()
	width, _ := strconv.Atoi(e.Display(t, w, "#{window_width}"))
	right := 0
	for id := range strings.FieldsSeq(e.MustTmux(t, "list-panes", "-t", w, "-F", "#{pane_id}")) {
		if e.Display(t, id, "#{"+sidebar.OptClient+"}") != "" {
			t.Fatalf("window %s still has the panel %s", w, id)
		}
		g := e.geo(t, id)
		right = max(right, g.left+g.width)
		if g.left == 0 && g.width < 20 {
			t.Errorf("pane %s squeezed to %+v", id, g)
		}
	}
	if right != width {
		t.Errorf("panes of %s end at column %d, want %d", w, right, width)
	}
}

func (e *env) where(t *testing.T) string {
	t.Helper()
	return e.MustTmux(t, "list-clients", "-F", "#{window_id}")
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// The key opens the panel at the left edge with the focus, the main panes
// keeping their proportions, and closes it again, the window as before.
func TestToggle(t *testing.T) {
	e := newEnv(t)
	w := e.Display(t, "=proj-a:", "#{window_id}")
	e.MustTmux(t, "split-window", "-h", "-t", w)
	before := e.Display(t, w, "#{window_layout}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	e.wantPanel(t, w)
	p := e.panel(t)
	if got := e.Display(t, w, "#{pane_id}"); got != p {
		t.Errorf("active pane = %s, want the panel %s", got, p)
	}
	if got := e.Display(t, p, "#{@revive_skip}"); got != "1" {
		t.Errorf("@revive_skip = %q, want 1", got)
	}
	if got := e.MustTmux(t, "show-options", "-gqv", sidebar.OptOpen); got != "1" {
		t.Errorf("%s = %q, want 1", sidebar.OptOpen, got)
	}
	var widths []int
	for id := range strings.FieldsSeq(e.MustTmux(t, "list-panes", "-t", w, "-F", "#{pane_id}")) {
		if id != p {
			widths = append(widths, e.geo(t, id).width)
		}
	}
	if len(widths) != 2 || widths[0]-widths[1] > 1 || widths[1]-widths[0] > 1 {
		t.Errorf("main pane widths = %v, want two equal", widths)
	}

	must(t, e.side.Toggle(e.ctx(), e.client))
	if p := e.panel(t); p != "" {
		t.Fatalf("panel %s still open", p)
	}
	if after := e.Display(t, w, "#{window_layout}"); after != before {
		t.Errorf("layout after close =\n%s\nwant as before\n%s", after, before)
	}
	if got := e.MustTmux(t, "show-options", "-gqv", sidebar.OptOpen); got != "" {
		t.Errorf("%s = %q after the last panel closed", sidebar.OptOpen, got)
	}
}

// Go takes the panel along to another window and another session, keeps
// the focus where it was, and gives the window it left its width back.
func TestGoMovesThePanel(t *testing.T) {
	e := newEnv(t)
	w1 := e.Display(t, "=proj-a:", "#{window_id}")
	e.MustTmux(t, "split-window", "-h", "-t", w1)
	w2 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:", "-P", "-F", "#{window_id}")
	e.MustTmux(t, "split-window", "-v", "-t", w2)
	w3 := e.MustTmux(t, "new-session", "-d", "-s", "proj-b", "-x", "80", "-y", "20", "-P", "-F", "#{window_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)

	must(t, e.side.Go(e.ctx(), e.client, w2))
	e.wantPanel(t, w2)
	e.wantFull(t, w1)
	if got := e.where(t); got != w2 {
		t.Errorf("client on %s, want %s", got, w2)
	}
	if got := e.Display(t, w2, "#{pane_id}"); got != p {
		t.Errorf("active pane in %s = %s, want the panel", w2, got)
	}

	// Another session, made at 80×20: it takes the client's size.
	must(t, e.side.Go(e.ctx(), e.client, "=proj-b:0"))
	e.wantPanel(t, w3)
	e.wantFull(t, w2)

	// With the focus in a main pane, the panel comes along without it.
	main := e.MustTmux(t, "list-panes", "-t", w3, "-F", "#{?#{"+sidebar.OptClient+"},,#{pane_id}}")
	e.MustTmux(t, "select-pane", "-t", strings.TrimSpace(main))
	must(t, e.side.Go(e.ctx(), e.client, w1))
	e.wantPanel(t, w1)
	if got := e.Display(t, w1, "#{pane_id}"); got == p {
		t.Error("the panel took the focus it did not have")
	}
}

// A session can have a status of its own: the window a panel joins is laid
// out for the rows that session's status leaves the client, by Go and by
// Follow.
func TestMoveSessionStatus(t *testing.T) {
	t.Parallel()
	e := newEnv(t) // the global status is one line, the client 120×31
	wb := e.MustTmux(t, "new-session", "-d", "-s", "proj-b", "-P", "-F", "#{window_id}")
	e.MustTmux(t, "set-option", "-t", "=proj-b:", "status", "off")
	wc := e.MustTmux(t, "new-session", "-d", "-s", "proj-c", "-P", "-F", "#{window_id}")
	e.MustTmux(t, "set-option", "-t", "=proj-c:", "status", "2")
	must(t, e.side.Toggle(e.ctx(), e.client))
	wantSize := func(w, want string) {
		t.Helper()
		e.wantPanel(t, w)
		if got := e.Display(t, w, "#{"+sidebar.OptSize+"}"); got != want {
			t.Errorf("%s of %s = %q, want %q", sidebar.OptSize, w, got, want)
		}
	}

	must(t, e.side.Go(e.ctx(), e.client, "=proj-b:"))
	wantSize(wb, "120 31")

	e.MustTmux(t, "switch-client", "-c", e.client, "-t", "=proj-c:")
	e.follow(t)
	wantSize(wc, "120 29")
}

// fzf fires its focus event twice for one move when a reload ends while
// the move's key is in: the second go to the row does nothing. One took
// the client back from a window it went to since, before the panel
// followed. A go there after the cursor was placed in another window
// moves the client.
func TestGoFocusOnce(t *testing.T) {
	e := newEnv(t)
	w0 := e.Display(t, "=proj-a:", "#{window_id}")
	w1 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	pane := e.MustTmux(t, "split-window", "-d", "-t", w1, "-P", "-F", "#{pane_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	goFocus := func(target string, want bool) {
		t.Helper()
		moved, err := e.side.GoFocus(e.ctx(), e.client, target)
		must(t, err)
		if moved != want {
			t.Errorf("GoFocus %s: moved %v, want %v", target, moved, want)
		}
	}

	goFocus("=proj-a:1", true)
	e.wantPanel(t, w1)
	e.MustTmux(t, "switch-client", "-c", e.client, "-t", w0) // the panel follows later
	goFocus("=proj-a:1", false)
	goFocus(pane, false) // a row of a pane in the window
	if got := e.where(t); got != w0 {
		t.Errorf("client on %s after the second go, want %s", got, w0)
	}

	must(t, e.side.Placed(e.ctx(), p, "=proj-a:0"))
	goFocus("=proj-a:1", true)
	if got := e.where(t); got != w1 {
		t.Errorf("client on %s after a go from another row, want %s", got, w1)
	}
}

// Step goes to the next, previous or numbered window, panel and all.
func TestStep(t *testing.T) {
	e := newEnv(t)
	w0 := e.Display(t, "=proj-a:", "#{window_id}")
	w1 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	var wentPane, wentWin string
	must(t, e.side.Step(e.ctx(), e.client, "+", func(pane, window string) {
		wentPane, wentWin = pane, window
	}))
	e.wantPanel(t, w1)
	if wentPane != p || wentWin != w1 {
		t.Errorf("Step went callback got (%q, %q), want (%q, %q)", wentPane, wentWin, p, w1)
	}
	must(t, e.side.Step(e.ctx(), e.client, "+", nil)) // wraps
	e.wantPanel(t, w0)
	must(t, e.side.Step(e.ctx(), e.client, "1", nil))
	e.wantPanel(t, w1)
	must(t, e.side.Step(e.ctx(), e.client, "-", nil))
	e.wantPanel(t, w0)
}

// Keep puts the panel back after a split, a resize of the window and a
// preset layout, and leaves a window it laid out alone.
func TestKeep(t *testing.T) {
	e := newEnv(t)
	w := e.Display(t, "=proj-a:", "#{window_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	main := strings.TrimSpace(e.MustTmux(t, "list-panes", "-t", w, "-F", "#{?#{"+sidebar.OptClient+"},,#{pane_id}}"))

	e.MustTmux(t, "split-window", "-h", "-t", main)
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w)

	e.MustTmux(t, "resize-pane", "-t", p, "-x", "60")
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w)

	must(t, e.side.Preset(e.ctx(), e.client, "even-vertical"))
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w)
	var tops []int
	for id := range strings.FieldsSeq(e.MustTmux(t, "list-panes", "-t", w, "-F", "#{pane_id}")) {
		if id != p {
			tops = append(tops, e.geo(t, id).top)
		}
	}
	if len(tops) != 2 || tops[0] == tops[1] {
		t.Errorf("main pane tops = %v, want one above the other", tops)
	}

	before := e.Display(t, w, "#{window_layout}")
	must(t, e.side.Keep(e.ctx()))
	if after := e.Display(t, w, "#{window_layout}"); after != before {
		t.Errorf("keep changed a window it laid out:\n%s\n%s", before, after)
	}
}

// A failed Preset rejoins the panel into its window instead of leaving it
// stranded in the detached window break-pane created.
func TestPresetErrorRejoinsPanel(t *testing.T) {
	t.Parallel()
	for _, panelActive := range []bool{true, false} {
		name := "main_active"
		if panelActive {
			name = "panel_active"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			w := e.Display(t, "=proj-a:", "#{window_id}")
			must(t, e.side.Toggle(e.ctx(), e.client))
			p := e.panel(t)
			main := strings.TrimSpace(e.MustTmux(t, "list-panes", "-t", w, "-F", "#{?#{"+sidebar.OptClient+"},,#{pane_id}}"))
			e.MustTmux(t, "split-window", "-h", "-t", main)
			must(t, e.side.Keep(e.ctx()))
			if panelActive {
				e.MustTmux(t, "select-pane", "-t", p)
			} else {
				e.MustTmux(t, "select-pane", "-t", main)
			}
			activeBefore := e.Display(t, w, "#{pane_id}")
			before := e.Display(t, w, "#{window_layout}")

			if err := e.side.Preset(e.ctx(), e.client, "no-such-layout"); err == nil {
				t.Fatal("Preset(no-such-layout) = nil, want error")
			}
			e.wantPanel(t, w)
			if ws := strings.Fields(e.MustTmux(t, "list-windows", "-a", "-F", "#{window_id}")); !slices.Equal(ws, []string{w}) {
				t.Errorf("windows = %v, want [%s]", ws, w)
			}
			if after := e.Display(t, w, "#{window_layout}"); after != before {
				t.Errorf("layout after failed Preset =\n%s\nwant\n%s", after, before)
			}
			if got := e.Display(t, w, "#{pane_id}"); got != activeBefore {
				t.Errorf("active pane = %s, want %s", got, activeBefore)
			}
		})
	}
}

// A panel left alone in its window, its last other pane closed, moves to
// another window with its client; the empty window goes.
func TestAlonePanelMoves(t *testing.T) {
	e := newEnv(t)
	w0 := e.Display(t, "=proj-a:", "#{window_id}")
	w1 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	main := strings.TrimSpace(e.MustTmux(t, "list-panes", "-t", w0, "-F", "#{?#{"+sidebar.OptClient+"},,#{pane_id}}"))
	e.MustTmux(t, "kill-pane", "-t", main)
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w1)
	if got := e.where(t); got != w1 {
		t.Errorf("client on %s, want %s", got, w1)
	}
	if ws := e.MustTmux(t, "list-windows", "-a", "-F", "#{window_id}"); strings.Contains(ws, w0) {
		t.Errorf("window %s is still there: %s", w0, ws)
	}
}

// Follow moves the panel after a switch that did not go through Go, and
// closes the panel of a client that is gone.
func TestFollow(t *testing.T) {
	e := newEnv(t)
	w1 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	e.MustTmux(t, "select-window", "-t", w1)
	e.follow(t)
	e.wantPanel(t, w1)

	e.MustTmux(t, "detach-client", "-t", e.client)
	tmuxtest.WaitFor(t, 0, "the client to go", func() bool {
		out, _ := e.Tmux("list-clients")
		return out == ""
	})
	e.follow(t)
	if p := e.panel(t); p != "" {
		t.Errorf("panel %s of a gone client still open", p)
	}
	e.wantFull(t, w1)
}

// switchFirst is a tmux on which the client switches to window to just
// before the first command list with a join-pane: the user's next switch,
// between the follow's read of the client and its move.
type switchFirst struct {
	sidebar.Tmux
	t      *testing.T
	s      *tmuxtest.Server
	to     string
	joined bool
}

func (f *switchFirst) Run(ctx context.Context, args ...string) (string, error) {
	if !f.joined && slices.Contains(args, "join-pane") {
		f.joined = true
		f.s.MustTmux(f.t, "select-window", "-t", f.to)
	}
	return f.Tmux.Run(ctx, args...)
}

// A follow that read the client's window just before the client's next
// switch moves the panel to the window it read, and leaves the client
// where it went: the panel has the focus, and its move does not take the
// session's window along. The next follow brings the panel.
func TestFollowLeavesTheNextSwitch(t *testing.T) {
	e := newEnv(t)
	w1 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	w2 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:2", "-P", "-F", "#{window_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	e.MustTmux(t, "select-window", "-t", w1)
	plain := e.side.Tmux
	e.side.Tmux = &switchFirst{Tmux: plain, t: t, s: e.Server, to: w2}
	e.follow(t)
	e.side.Tmux = plain
	if got := e.where(t); got != w2 {
		t.Fatalf("client on %s after the follow, want %s, where it went", got, w2)
	}
	if got := e.Display(t, w1, "#{pane_id}"); got != p {
		t.Errorf("active pane in %s = %s, want the panel, which had the focus", w1, got)
	}
	e.follow(t)
	e.wantPanel(t, w2)
	if got := e.Display(t, w2, "#{pane_id}"); got != p {
		t.Errorf("active pane in %s = %s, want the panel", w2, got)
	}
}

// Before its window or session is killed, the panel moves out, with its
// client: the window's last window, else another session.
func TestEvacuate(t *testing.T) {
	e := newEnv(t)
	w0 := e.Display(t, "=proj-a:", "#{window_id}")
	w1 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	wb := e.MustTmux(t, "new-session", "-d", "-s", "proj-b", "-P", "-F", "#{window_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	must(t, e.side.Evacuate(e.ctx(), "=proj-a:0"))
	e.wantPanel(t, w1)
	e.wantFull(t, w0)
	must(t, e.side.Evacuate(e.ctx(), "=proj-a:"))
	e.wantPanel(t, wb)
	if got := e.where(t); got != wb {
		t.Errorf("client on %s, want %s", got, wb)
	}
}

// Evacuate accepts window and pane ids, leaves the panel when a split
// window still has another pane, and ignores stale ids.
func TestEvacuateByID(t *testing.T) {
	e := newEnv(t)
	w0 := e.Display(t, "=proj-a:", "#{window_id}")
	p0 := e.Display(t, w0, "#{pane_id}")
	p1 := e.MustTmux(t, "split-window", "-d", "-t", w0, "-P", "-F", "#{pane_id}")
	w1 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	must(t, e.side.Toggle(e.ctx(), e.client))

	// Killing one of two main panes leaves the window open: panel stays.
	must(t, e.side.Evacuate(e.ctx(), p0))
	e.wantPanel(t, w0)

	// Kill p0 so only p1 + panel remain; a stale id must not evacuate w0.
	e.MustTmux(t, "kill-pane", "-t", p0)
	must(t, e.side.Evacuate(e.ctx(), p0))
	e.wantPanel(t, w0)

	// Evacuating the last main pane by id moves the panel to w1.
	must(t, e.side.Evacuate(e.ctx(), p1))
	e.wantPanel(t, w1)
	e.wantFull(t, w0)

	// Evacuating w1 by window id moves the panel back to w0.
	must(t, e.side.Evacuate(e.ctx(), w1))
	e.wantPanel(t, w0)
	e.wantFull(t, w1)
}

// A split key pressed with the focus in the panel splits the panel: the
// new pane moves to the main pane that had the focus last, split the same
// way at half its size, its shell started again in that pane's folder.
func TestSplitFromThePanel(t *testing.T) {
	e := newEnv(t)
	w := e.Display(t, "=proj-a:", "#{window_id}")
	main := e.Display(t, w, "#{pane_id}")
	cwd := e.Display(t, main, "#{pane_current_path}")
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)

	right := e.MustTmux(t, "split-window", "-h", "-c", "/", "-t", p, "-P", "-F", "#{pane_id}")
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w)
	m, r := e.geo(t, main), e.geo(t, right)
	if m.top != r.top || m.height != r.height || r.left != m.left+m.width+1 || m.width-r.width > 1 || r.width-m.width > 1 {
		t.Errorf("after | from the panel: main %+v, new %+v; want two halves side by side", m, r)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the new shell in the main pane's folder", func() bool {
		return e.Display(t, right, "#{pane_current_path}") == cwd
	})

	e.MustTmux(t, "select-pane", "-t", p)
	below := e.MustTmux(t, "split-window", "-v", "-t", p, "-P", "-F", "#{pane_id}")
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w)
	m, b := e.geo(t, main), e.geo(t, below)
	if b.left != m.left || b.width != m.width || b.top != m.top+m.height+1 {
		t.Errorf("after - from the panel: main %+v, new %+v; want the new one below the main pane", m, b)
	}
}

// An existing shell pane moved into the panel's column while running a
// foreground program is moved to the main area without killing the program.
func TestAdoptKeepsLiveProgram(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	w := e.Display(t, "=proj-a:", "#{window_id}")
	other := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:", "-c", "/", "-P", "-F", "#{pane_id}")
	started := time.Now()
	e.MustTmux(t, "send-keys", "-t", other, "sleep 600", "Enter")
	tmuxtest.WaitFor(t, 5*time.Second, "sleep to run in the other pane", func() bool {
		return e.Display(t, other, "#{pane_current_command}") == "sleep"
	})
	pidBefore := e.Display(t, other, "#{pane_pid}")

	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	// Let the pane age past the fresh-split window so it is treated as an existing pane.
	if wait := time.Until(started.Add(2200 * time.Millisecond)); wait > 0 {
		time.Sleep(wait)
	}
	e.MustTmux(t, "join-pane", "-h", "-s", other, "-t", p)
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w)
	if got := e.Display(t, other, "#{pane_pid}"); got != pidBefore {
		t.Errorf("pane_pid = %s, want %s (pane was respawned)", got, pidBefore)
	}
	if got := e.Display(t, other, "#{pane_current_command}"); got != "sleep" {
		t.Errorf("pane_current_command = %q, want sleep", got)
	}
	if got := e.Display(t, other, "#{pane_current_path}"); got != "/" {
		t.Errorf("pane_current_path = %q, want /", got)
	}
}

// A fresh split off the panel whose shell startup runs an external foreground
// command (e.g. .zshrc) is still respawned into the main pane's folder.
func TestAdoptRespawnsFreshPaneRunningRC(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	w := e.Display(t, "=proj-a:", "#{window_id}")
	main := e.Display(t, w, "#{pane_id}")
	cwd := e.Display(t, main, "#{pane_current_path}")

	rcShell := filepath.Join(t.TempDir(), "rc-shell")
	script := "#!/bin/sh\nif [ \"$PWD\" = \"/\" ]; then\n\tset -m\n\tsleep 60\nfi\nexec /bin/sh\n"
	must(t, os.WriteFile(rcShell, []byte(script), 0o700))
	e.MustTmux(t, "set-option", "-g", "default-shell", rcShell)

	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	fresh := e.MustTmux(t, "split-window", "-h", "-c", "/", "-t", p, "-P", "-F", "#{pane_id}")
	pidBeforeStr := e.Display(t, fresh, "#{pane_pid}")
	pidBefore, err := strconv.Atoi(pidBeforeStr)
	must(t, err)
	tmuxtest.WaitFor(t, 5*time.Second, "rc startup command to run in the foreground", func() bool {
		return e.Display(t, fresh, "#{pane_current_command}") == "sleep" &&
			!foreground.IsShell("/proc", pidBefore, rcShell)
	})

	// Treat the pane as fresh without depending on wall-clock speed under load;
	// the 2 s age cutoff itself is tested in TestIsFreshPane.
	sidebar.SetIsFresh(e.side, func(pid int) bool { return pid == pidBefore })
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w)
	if got := e.Display(t, fresh, "#{pane_pid}"); got == pidBeforeStr {
		t.Errorf("pane_pid = %s, want a new pid (fresh pane was not respawned)", got)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the respawned shell in the main pane's folder", func() bool {
		return e.Display(t, fresh, "#{pane_current_path}") == cwd
	})
}

// An existing shell pane with a suspended job (Ctrl-Z) is back at its prompt
// (foreground.IsShell is true), but still has a live child process and must
// not be respawned when adopted.
func TestAdoptKeepsSuspendedJob(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	w := e.Display(t, "=proj-a:", "#{window_id}")
	other := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:", "-c", "/", "-P", "-F", "#{pane_id}")
	started := time.Now()
	e.MustTmux(t, "send-keys", "-t", other, "sleep 600", "Enter")
	tmuxtest.WaitFor(t, 5*time.Second, "sleep to run in the other pane", func() bool {
		return e.Display(t, other, "#{pane_current_command}") == "sleep"
	})
	pidBeforeStr := e.Display(t, other, "#{pane_pid}")
	pidBefore, err := strconv.Atoi(pidBeforeStr)
	must(t, err)

	e.MustTmux(t, "send-keys", "-t", other, "C-z")
	tmuxtest.WaitFor(t, 5*time.Second, "shell back at prompt after Ctrl-Z", func() bool {
		return foreground.IsShell("/proc", pidBefore, "/bin/sh")
	})

	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	// Let the pane age past the fresh-split window so it is treated as an existing pane.
	if wait := time.Until(started.Add(2200 * time.Millisecond)); wait > 0 {
		time.Sleep(wait)
	}
	e.MustTmux(t, "join-pane", "-h", "-s", other, "-t", p)
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w)
	if got := e.Display(t, other, "#{pane_pid}"); got != pidBeforeStr {
		t.Errorf("pane_pid = %s, want %s (pane with suspended job was respawned)", got, pidBeforeStr)
	}
	if got := e.Display(t, other, "#{pane_current_path}"); got != "/" {
		t.Errorf("pane_current_path = %q, want /", got)
	}
}

// The README's | and - keys split the main pane that had the focus last
// when the focus is in the panel, in that pane's folder, with no hook
// after: the panel never splits, so tmux draws once. With the focus in a
// main pane they split it as tmux's own keys do.
func TestSplitKeys(t *testing.T) {
	e := newEnv(t)
	readme, err := os.ReadFile("../../../README.md")
	must(t, err)
	var binds []string
	for l := range strings.Lines(string(readme)) {
		if strings.HasPrefix(l, "bind | ") || strings.HasPrefix(l, "bind - ") {
			binds = append(binds, l)
		}
	}
	if len(binds) != 2 {
		t.Fatalf("README has %d of the | and - lines, want 2", len(binds))
	}
	conf := filepath.Join(t.TempDir(), "split.conf")
	must(t, os.WriteFile(conf, []byte(strings.Join(binds, "")), 0o600))
	e.MustTmux(t, "source-file", conf)
	prefix := e.MustTmux(t, "show-options", "-gv", "prefix")
	press := func(key string) string {
		t.Helper()
		before := strings.Fields(e.MustTmux(t, "list-panes", "-a", "-F", "#{pane_id}"))
		e.MustTmux(t, "send-keys", "-K", "-c", e.client, prefix, key)
		var id string
		tmuxtest.WaitFor(t, 5*time.Second, "a new pane after prefix "+key, func() bool {
			id = e.MustTmux(t, "display-message", "-p", "-c", e.client, "#{pane_id}")
			return !slices.Contains(before, id)
		})
		return id
	}

	w := e.Display(t, "=proj-a:", "#{window_id}")
	main := e.Display(t, w, "#{pane_id}")
	dir := t.TempDir()
	e.MustTmux(t, "respawn-pane", "-k", "-c", dir, "-t", main)
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)

	right := press("|")
	e.wantPanel(t, w)
	m, r := e.geo(t, main), e.geo(t, right)
	if m.top != r.top || m.height != r.height || r.left != m.left+m.width+1 || m.width-r.width > 1 || r.width-m.width > 1 {
		t.Errorf("after | from the panel: main %+v, new %+v; want two halves side by side", m, r)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the new shell in the main pane's folder", func() bool {
		return e.Display(t, right, "#{pane_current_path}") == dir
	})

	e.MustTmux(t, "select-pane", "-t", p)
	below := press("-")
	e.wantPanel(t, w)
	m, b := e.geo(t, main), e.geo(t, below)
	if b.left != m.left || b.width != m.width || b.top != m.top+m.height+1 {
		t.Errorf("after - from the panel: main %+v, new %+v; want the new one below the main pane", m, b)
	}

	// From a main pane: tmux's own split of that pane.
	e.MustTmux(t, "select-pane", "-t", right)
	under := press("-")
	r, u := e.geo(t, right), e.geo(t, under)
	if u.left != r.left || u.width != r.width || u.top != r.top+r.height+1 {
		t.Errorf("after - from a main pane: %+v, new %+v; want the new one below it", r, u)
	}
}

// The panel has the theme's base as its background, and its text is dimmer
// while another pane has the focus.
func TestPanelStyles(t *testing.T) {
	e := newEnv(t)
	for name, colour := range map[string]string{"base": "#010101", "subtext0": "#020202", "text": "#030303"} {
		e.MustTmux(t, "set-option", "-g", "@color_"+name, colour)
	}
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	for option, want := range map[string]string{
		"window-style":        "bg=#010101,fg=#020202",
		"window-active-style": "bg=#010101,fg=#030303",
	} {
		if got := e.MustTmux(t, "show-options", "-pqv", "-t", p, option); got != want {
			t.Errorf("%s = %q, want %q", option, got, want)
		}
	}
}

// seenBySaves runs every tmux call of the sidebar, then lists the panes
// as a hook's process (a save, the border count) would see them between
// two calls: the panes without @revive_skip or without @sidebar_client.
type seenBySaves struct {
	sidebar.Tmux
	t     *testing.T
	s     *tmuxtest.Server
	marks []string // per call: the panes left unmarked after it
}

func (o *seenBySaves) look() {
	o.marks = append(o.marks, o.s.MustTmux(o.t, "list-panes", "-a", "-f", "#{?#{&&:#{"+sidebar.OptReviveSkip+"},#{"+sidebar.OptClient+"}},0,1}", "-F", "#{pane_id}"))
}

func (o *seenBySaves) Run(ctx context.Context, args ...string) (string, error) {
	defer o.look()
	return o.Tmux.Run(ctx, args...)
}

func (o *seenBySaves) Output(ctx context.Context, args ...string) (string, error) {
	defer o.look()
	return o.Tmux.Output(ctx, args...)
}

// tmux-revive saves, and tmux-agent counts a window's panes for its border
// line, in the background after every split, so either can land between
// any two tmux calls the sidebar makes. The panel is never there unmarked:
// without @revive_skip a save keeps it as a pane of its window, without
// @sidebar_client the border line turns on.
func TestPanelHiddenFromSaves(t *testing.T) {
	e := newEnv(t)
	seen := &seenBySaves{Tmux: e.side.Tmux, t: t, s: e.Server}
	e.side.Tmux = seen
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	if p == "" {
		t.Fatal("no panel")
	}
	for i, unmarked := range seen.marks {
		if slices.Contains(strings.Fields(unmarked), p) {
			t.Errorf("after tmux call %d of %d the panel %s lacks @revive_skip or @sidebar_client", i+1, len(seen.marks), p)
		}
	}
}

// Two clients of one session show one window, and the window keeps one
// panel: the first one's, at the left. The other client's panel closes,
// whether its client went there through Go or some other way, and its
// key opens no second one there.
func TestOnePanelForTwoClients(t *testing.T) {
	for _, via := range []string{"follow", "go"} {
		t.Run(via, func(t *testing.T) {
			e := newEnv(t)
			w0 := e.Display(t, "=proj-a:", "#{window_id}")
			e.MustTmux(t, "split-window", "-h", "-t", w0)
			wb := e.MustTmux(t, "new-session", "-d", "-s", "proj-b", "-P", "-F", "#{window_id}")
			e.Attach(t, "proj-b", 120, 31)
			b := strings.TrimSpace(e.MustTmux(t, "list-clients", "-F",
				"#{?#{==:#{session_name},proj-b},#{client_name},}"))
			must(t, e.side.Toggle(e.ctx(), e.client))
			pa := e.panel(t)
			must(t, e.side.Toggle(e.ctx(), b))

			switch via {
			case "follow":
				e.MustTmux(t, "switch-client", "-c", b, "-t", w0)
				e.follow(t)
			case "go":
				must(t, e.side.Go(e.ctx(), b, w0))
			}
			e.follow(t)
			check := func(after string) {
				t.Helper()
				e.wantPanel(t, w0)
				panels := strings.Fields(e.MustTmux(t, "list-panes", "-a", "-F",
					"#{?#{"+sidebar.OptClient+"},#{pane_id},}"))
				if !slices.Equal(panels, []string{pa}) {
					t.Errorf("after %s: panels %v, want only the first client's, %s", after, panels, pa)
				}
				if got := strings.TrimSpace(e.MustTmux(t, "list-clients", "-F",
					"#{?#{==:#{client_name},"+b+"},#{window_id},}")); got != w0 {
					t.Errorf("after %s: second client on %s, want %s", after, got, w0)
				}
				e.wantFull(t, wb)
			}
			check(via)
			must(t, e.side.Toggle(e.ctx(), b))
			check("the second client's key")
		})
	}
}

// The hooks stop with the last panel, also when one pass closes several:
// two panels each alone in a window of a gone client, or one barred by
// another whose client is gone.
func TestLastPanelStopsHooks(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (e *env, wb, b string) {
		t.Helper()
		e = newEnv(t)
		wb = e.MustTmux(t, "new-session", "-d", "-s", "proj-b", "-P", "-F", "#{window_id}")
		e.MustTmux(t, "new-session", "-d", "-s", "proj-c") // keeps the server
		e.Attach(t, "proj-b", 120, 31)
		b = strings.TrimSpace(e.MustTmux(t, "list-clients", "-F",
			"#{?#{==:#{session_name},proj-b},#{client_name},}"))
		must(t, e.side.Toggle(e.ctx(), e.client))
		must(t, e.side.Toggle(e.ctx(), b))
		return e, wb, b
	}
	detach := func(t *testing.T, e *env, client string) {
		t.Helper()
		e.MustTmux(t, "detach-client", "-t", client)
		tmuxtest.WaitFor(t, 0, "the client to go", func() bool {
			return !slices.Contains(strings.Fields(e.MustTmux(t, "list-clients", "-F", "#{client_name}")), client)
		})
	}
	check := func(t *testing.T, e *env) {
		t.Helper()
		if ps := strings.Fields(e.MustTmux(t, "list-panes", "-a", "-F", "#{?#{"+sidebar.OptClient+"},#{pane_id},}")); len(ps) != 0 {
			t.Fatalf("panels %v still open", ps)
		}
		if got := e.MustTmux(t, "show-options", "-gqv", sidebar.OptOpen); got != "" {
			t.Errorf("%s = %q with no panel open, want it unset", sidebar.OptOpen, got)
		}
	}
	t.Run("keep", func(t *testing.T) {
		t.Parallel()
		e, _, b := setup(t)
		detach(t, e, e.client)
		detach(t, e, b)
		for id := range strings.FieldsSeq(e.MustTmux(t, "list-panes", "-a", "-f", "#{!=:#{session_name},proj-c}",
			"-F", "#{?#{"+sidebar.OptClient+"},,#{pane_id}}")) {
			e.MustTmux(t, "kill-pane", "-t", id)
		}
		must(t, e.side.Keep(e.ctx()))
		check(t, e)
	})
	t.Run("follow", func(t *testing.T) {
		t.Parallel()
		e, wb, b := setup(t)
		detach(t, e, b)
		e.MustTmux(t, "switch-client", "-c", e.client, "-t", wb)
		e.follow(t)
		check(t, e)
	})
}

// exitsAsCloseCounts makes pane exit just before the close's own read of
// the open panels, the second read of all panes.
type exitsAsCloseCounts struct {
	sidebar.Tmux
	pane  string
	reads int
}

func (x *exitsAsCloseCounts) Output(ctx context.Context, args ...string) (string, error) {
	if args[0] == "list-panes" && slices.Contains(args, "-a") {
		if x.reads++; x.reads == 2 {
			if _, err := x.Run(ctx, "kill-pane", "-t", x.pane); err != nil {
				return "", err
			}
		}
	}
	return x.Tmux.Output(ctx, args...)
}

// A panel that exits while it is closed: the hooks go on for another
// client's panel, and stop when it was the last.
func TestPanelExitsWhileClosed(t *testing.T) {
	t.Parallel()
	closeGone := func(t *testing.T, e *env) {
		t.Helper()
		x := &exitsAsCloseCounts{Tmux: e.side.Tmux, pane: e.panel(t)}
		e.side.Tmux = x
		// The kill of a pane that is gone fails; what counts is the option.
		_ = e.side.Close(e.ctx(), e.client)
		if x.reads != 2 {
			t.Fatalf("%d reads of the panels, want 2: the panel's exit was not between them", x.reads)
		}
	}
	t.Run("another open", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.MustTmux(t, "new-session", "-d", "-s", "proj-b")
		e.Attach(t, "proj-b", 120, 31)
		b := strings.TrimSpace(e.MustTmux(t, "list-clients", "-F",
			"#{?#{==:#{session_name},proj-b},#{client_name},}"))
		must(t, e.side.Toggle(e.ctx(), e.client))
		must(t, e.side.Toggle(e.ctx(), b))
		closeGone(t, e)
		if got := e.MustTmux(t, "show-options", "-gqv", sidebar.OptOpen); got != "1" {
			t.Errorf("%s = %q with a panel open, want 1", sidebar.OptOpen, got)
		}
	})
	t.Run("last", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		must(t, e.side.Toggle(e.ctx(), e.client))
		closeGone(t, e)
		if got := e.MustTmux(t, "show-options", "-gqv", sidebar.OptOpen); got != "" {
			t.Errorf("%s = %q with no panel open, want it unset", sidebar.OptOpen, got)
		}
	})
}

// splitWithLines is a new window of proj-a, split, with the label lines
// tmux-agent's borders gives a split window.
func (e *env) splitWithLines(t *testing.T) string {
	t.Helper()
	w := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:", "-P", "-F", "#{window_id}")
	e.MustTmux(t, "split-window", "-d", "-v", "-t", w)
	e.MustTmux(t, "set-option", "-w", "-t", w, "pane-border-status", "top")
	return w
}

func (e *env) lines(t *testing.T, w string) string {
	t.Helper()
	return e.MustTmux(t, "show-options", "-wqv", "-t", w, "pane-border-status")
}

const resizeGap = 300 * time.Millisecond

// The panel keeps the window's full height on its moves between a window
// with label lines and one without: its terminal gets no resize, so fzf
// has nothing to clear and draw again.
func TestPanelFullHeight(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dir := t.TempDir()
	sizes, ready := filepath.Join(dir, "sizes"), filepath.Join(dir, "ready")
	e.side.Command = func(client, origin string) string {
		return "trap 'stty size >> " + sizes + "' WINCH; : > " + ready + "; while :; do sleep 1 & wait $!; done"
	}
	w1 := e.Display(t, "=proj-a:", "#{window_id}")
	w2 := e.splitWithLines(t)
	must(t, e.side.Toggle(e.ctx(), e.client))
	p := e.panel(t)
	tmuxtest.WaitFor(t, 5*time.Second, "the panel's command to start", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})
	height := func(w string) {
		t.Helper()
		// tmux sends a pane's resizes at most every 250 ms, and a size that
		// comes back before it sends is none: each move gets its own.
		time.Sleep(resizeGap)
		want := e.Display(t, w, "#{window_height}")
		if got := e.Display(t, p, "#{pane_height}"); got != want {
			t.Errorf("panel in %s %s rows high, want the window's %s", w, got, want)
		}
	}
	for range 2 {
		must(t, e.side.Go(e.ctx(), e.client, w2))
		height(w2)
		must(t, e.side.Go(e.ctx(), e.client, w1))
		height(w1)
	}
	e.MustTmux(t, "select-window", "-t", w2)
	e.follow(t)
	height(w2)

	// A resize of its own comes after any the moves gave the terminal.
	e.MustTmux(t, "resize-pane", "-t", p, "-x", "39")
	tmuxtest.WaitFor(t, 5*time.Second, "the terminal's own resize", func() bool {
		b, _ := os.ReadFile(sizes)
		return strings.Contains(string(b), " 39")
	})
	b, err := os.ReadFile(sizes)
	must(t, err)
	if got := strings.TrimSpace(string(b)); got != "30 39" {
		t.Errorf("the panel's terminal got the sizes\n%s\nwant only its own 30 39", got)
	}
}

// While the panel is in a window, the window shows no label lines; when it
// leaves, by a move or a close, the window gets the lines of a window
// without a panel.
func TestPanelLabelLines(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	w1 := e.Display(t, "=proj-a:", "#{window_id}")
	w2 := e.splitWithLines(t)
	want := func(w, lines string) {
		t.Helper()
		if got := e.lines(t, w); got != lines {
			t.Errorf("%s: pane-border-status = %q, want %q", w, got, lines)
		}
	}
	must(t, e.side.Toggle(e.ctx(), e.client))
	must(t, e.side.Go(e.ctx(), e.client, w2))
	want(w2, "off")
	must(t, e.side.Go(e.ctx(), e.client, w1))
	want(w2, "top")
	want(w1, "off")
	must(t, e.side.Go(e.ctx(), e.client, w2))
	must(t, e.side.Toggle(e.ctx(), e.client))
	want(w2, "top")

	must(t, e.side.Toggle(e.ctx(), e.client))
	want(w2, "off")
	e.MustTmux(t, "set-option", "-g", "@attention_borders", "off")
	must(t, e.side.Go(e.ctx(), e.client, w1))
	want(w2, "")
}

// The hooks of layout changes start Keep only for a window that has a
// panel and is not as the sidebar left it: neither window of a move, but
// one split since. Keep's own work ends it.
func TestKeepNeeded(t *testing.T) {
	e := newEnv(t)
	w0 := e.Display(t, "=proj-a:", "#{window_id}")
	w1 := e.MustTmux(t, "new-window", "-d", "-t", "=proj-a:1", "-P", "-F", "#{window_id}")
	needed := func(when, w string, want bool) {
		t.Helper()
		if got := e.Display(t, w, sidebar.KeepNeeded) == "1"; got != want {
			t.Errorf("%s: keep needed in %s: %v, want %v", when, w, got, want)
		}
	}
	needed("no panel", w0, false)
	must(t, e.side.Toggle(e.ctx(), e.client))
	needed("the panel open", w0, false)
	must(t, e.side.Step(e.ctx(), e.client, "+", nil))
	e.wantPanel(t, w1)
	needed("the window it left", w0, false)
	needed("the window it went to", w1, false)

	e.MustTmux(t, "split-window", "-d", "-t", w0)
	needed("a split where no panel is", w0, false)
	main := strings.TrimSpace(e.MustTmux(t, "list-panes", "-t", w1, "-F", "#{?#{"+sidebar.OptClient+"},,#{pane_id}}"))
	e.MustTmux(t, "split-window", "-h", "-t", main)
	needed("a split beside the panel", w1, true)
	must(t, e.side.Keep(e.ctx()))
	e.wantPanel(t, w1)
	needed("put back", w1, false)
}

type failOnce struct {
	sidebar.Tmux
	match  func(args []string) bool
	err    error
	failed bool
}

func (f *failOnce) Run(ctx context.Context, args ...string) (string, error) {
	if !f.failed && f.match(args) {
		f.failed = true
		return "", f.err
	}
	return f.Tmux.Run(ctx, args...)
}

// A failure after open's split-window kills the newly created pane and
// restores the window and global options instead of leaving an orphaned
// panel behind.
func TestOpenRollback(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")

	for _, tc := range []struct {
		name string
		opt  string
	}{
		{name: "config", opt: sidebar.OptOpen},
		{name: "mark", opt: sidebar.OptMark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			w := e.Display(t, "=proj-a:", "#{window_id}")
			e.MustTmux(t, "split-window", "-h", "-t", w)
			e.MustTmux(t, "set-option", "-w", "-t", w, "pane-border-status", "top")
			before := e.Display(t, w, "#{window_layout}")
			origin := e.Display(t, w, "#{pane_id}")

			plain := e.side.Tmux
			e.side.Tmux = &failOnce{
				Tmux:  plain,
				match: func(args []string) bool { return slices.Contains(args, tc.opt) },
				err:   boom,
			}
			err := e.side.Toggle(e.ctx(), e.client)
			e.side.Tmux = plain
			if !errors.Is(err, boom) {
				t.Fatalf("Toggle error = %v, want %v", err, boom)
			}
			if p := e.panel(t); p != "" {
				t.Errorf("orphaned panel %s left behind", p)
			}
			if panes := strings.Fields(e.MustTmux(t, "list-panes", "-t", w, "-F", "#{pane_id}")); len(panes) != 2 {
				t.Errorf("panes in %s = %v, want 2", w, panes)
			}
			if got := e.MustTmux(t, "show-options", "-gqv", sidebar.OptOpen); got != "" {
				t.Errorf("%s = %q, want unset", sidebar.OptOpen, got)
			}
			for _, opt := range []string{sidebar.OptMain, sidebar.OptSize, sidebar.OptMark, sidebar.OptLast} {
				if got := e.MustTmux(t, "show-options", "-wqv", "-t", w, opt); got != "" {
					t.Errorf("%s = %q, want unset", opt, got)
				}
			}
			if after := e.Display(t, w, "#{window_layout}"); after != before {
				t.Errorf("layout after rollback =\n%s\nwant\n%s", after, before)
			}
			if got := e.lines(t, w); got != "top" {
				t.Errorf("pane-border-status = %q, want top", got)
			}
			if got := e.Display(t, w, "#{pane_id}"); got != origin {
				t.Errorf("active pane = %s, want %s", got, origin)
			}
		})
	}

	t.Run("keeps_open_for_other_client", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		wb := e.MustTmux(t, "new-session", "-d", "-s", "proj-b", "-P", "-F", "#{window_id}")
		e.Attach(t, "proj-b", 120, 31)
		b := strings.TrimSpace(e.MustTmux(t, "list-clients", "-F",
			"#{?#{==:#{session_name},proj-b},#{client_name},}"))
		must(t, e.side.Toggle(e.ctx(), e.client))
		pa := e.panel(t)

		plain := e.side.Tmux
		e.side.Tmux = &failOnce{
			Tmux:  plain,
			match: func(args []string) bool { return slices.Contains(args, sidebar.OptOpen) },
			err:   boom,
		}
		err := e.side.Toggle(e.ctx(), b)
		e.side.Tmux = plain
		if !errors.Is(err, boom) {
			t.Fatalf("Toggle error = %v, want %v", err, boom)
		}
		if pb, err := e.side.PanelOf(e.ctx(), b); err != nil || pb != "" {
			t.Errorf("second client panel = %q (err %v), want none", pb, err)
		}
		if panes := strings.Fields(e.MustTmux(t, "list-panes", "-t", wb, "-F", "#{pane_id}")); len(panes) != 1 {
			t.Errorf("panes in %s = %v, want 1", wb, panes)
		}
		if got := e.MustTmux(t, "show-options", "-gqv", sidebar.OptOpen); got != "1" {
			t.Errorf("%s = %q, want 1 (other client still has panel %s)", sidebar.OptOpen, got, pa)
		}
		if got := e.panel(t); got != pa {
			t.Errorf("first client panel = %q, want %q", got, pa)
		}
	})
}
