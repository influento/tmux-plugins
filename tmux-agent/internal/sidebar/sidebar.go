// Package sidebar keeps the panel (prefix f) as a tmux pane at the left
// edge, full height, that follows its client to every window and session.
//
// One pane per client: the pane option @sidebar_client names the client.
// The pane moves with join-pane into each window the client goes to. Each
// window keeps the layout of its main area (its panes without the panel)
// in @sidebar_main, and the panel's arrival, its departure and every
// resize lay out the whole window again from it: tmux's own resize hands
// the space out unevenly. Moves and layouts go in one tmux command list,
// so tmux draws once.
package sidebar

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/foreground"
	"github.com/influento/tmux-plugins/internal/layout"
	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

// Options the sidebar keeps.
const (
	OptClient = "@sidebar_client" // pane: the client whose panel it is
	OptMain   = "@sidebar_main"   // window: its main area's layout
	OptSize   = "@sidebar_size"   // window: "W H", the size the window was laid out for
	OptMark   = "@sidebar_mark"   // window: its panes' places as the sidebar left them
	OptLast   = "@sidebar_last"   // window: the main pane that had the focus last
	OptOpen   = "@sidebar_open"   // global: 1 while a panel is open; the hooks run only then
	// OptListen is the unix socket a panel's fzf takes actions on: Reload's.
	OptListen = "@sidebar_listen"
	// OptWent is the window (its id) a panel last took its client to, or
	// put its cursor on the row of: a go there again is fzf's focus event
	// fired twice for one move, and would undo a switch made since.
	OptWent = "@sidebar_went"
	// OptReviveSkip keeps the panel out of tmux-revive's saves.
	OptReviveSkip = "@revive_skip"
)

// DefaultWidth is the panel's width in columns.
const DefaultWidth = 40

// RecordLast is the tmux command an after-select-pane hook runs: while a
// panel is open, it records a selected pane that is not a panel as its
// window's OptLast. tmux runs it without a process.
const RecordLast = `if-shell -F "#{&&:#{` + OptOpen + `},#{?#{` + OptClient + `},0,1}}" ` +
	`"set-option -wF ` + OptLast + ` \"#{pane_id}\""`

// Tmux is what the sidebar needs of a tmux client.
type Tmux interface {
	Run(ctx context.Context, args ...string) (string, error)
	Output(ctx context.Context, args ...string) (string, error)
}

// Sidebar opens, closes and moves the panels of one tmux server.
type Sidebar struct {
	Tmux Tmux
	// Width is the panel's width; DefaultWidth when 0.
	Width int
	// LockPath is the file whose lock each change holds; none when "".
	LockPath string
	// Command is the shell command the panel runs for client, opened from
	// the pane origin.
	Command func(client, origin string) string
	// Skip reports a session the panel never goes to; none when nil.
	Skip func(session string) bool
	// Labels is the tmux command that sets a window's label lines as its
	// panes are when tmux runs it: none while the panel is in the window.
	// The sidebar leaves the lines alone when nil.
	Labels func(window string) []string
	// Trace notes each move of a client or a panel, and why, and each
	// switch the follow hook sees; none when nil.
	Trace func(format string, args ...any)
	went  func(pane, window string) // see Step
}

func (s *Sidebar) trace(format string, args ...any) {
	if s.Trace != nil {
		s.Trace(format, args...)
	}
}

const sep = "\x1f"

// panel is one open panel.
type panel struct {
	pane, client, window, session string
	active                        bool
	went                          string // OptWent
}

// client is one tmux client.
type client struct {
	name, window, session string
	pane                  string // the active pane of the window it shows
	index                 string // its window's index
	width, height         int
}

// window is what the sidebar reads of a window.
type window struct {
	id, session   string
	active, last  string // its active pane; OptLast
	layout        string
	width, height int
	zoomed        bool
	main, size    string
	mark          string
}

func (s *Sidebar) width() int {
	if s.Width > 0 {
		return s.Width
	}
	return DefaultWidth
}

// widthIn is the panel's width in a window w columns wide: at most half.
func (s *Sidebar) widthIn(w int) int {
	return max(1, min(s.width(), (w-1)/2))
}

func (s *Sidebar) lock(ctx context.Context) (func(), error) {
	if s.LockPath == "" {
		return func() {}, nil
	}
	return lockfile.Lock(ctx, s.LockPath)
}

func (s *Sidebar) skip(session string) bool { return s.Skip != nil && s.Skip(session) }

// labelsOff is the command that takes window w's label lines away before
// the panel comes in, then ";". Turned off after the join, they would give
// the panel's terminal a row less first, and fzf would draw it all again.
func (s *Sidebar) labelsOff(w string) []string {
	if s.Labels == nil {
		return nil
	}
	return []string{"set-option", "-w", "-t", w, "pane-border-status", "off", ";"}
}

// labels is the command that gives window w the label lines of a window
// without the panel, once it has left, then ";".
func (s *Sidebar) labels(w string) []string {
	if s.Labels == nil {
		return nil
	}
	return append(s.Labels(w), ";")
}

func split(line string, n int) []string {
	f := strings.SplitN(line, sep, n)
	for len(f) < n {
		f = append(f, "")
	}
	return f
}

func lines(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func (s *Sidebar) panels(ctx context.Context) ([]panel, error) {
	out, err := s.Tmux.Output(ctx, "list-panes", "-a", "-F",
		strings.Join([]string{"#{pane_id}", "#{" + OptClient + "}", "#{window_id}", "#{session_name}", "#{pane_active}", "#{" + OptWent + "}"}, sep))
	if err != nil {
		return nil, err
	}
	var ps []panel
	seen := map[string]bool{}
	for _, l := range lines(out) {
		f := split(l, 6)
		if f[1] == "" || seen[f[0]] { // a linked window lists its panes again
			continue
		}
		seen[f[0]] = true
		ps = append(ps, panel{pane: f[0], client: f[1], window: f[2], session: f[3], active: f[4] == "1", went: f[5]})
	}
	return ps, nil
}

func (s *Sidebar) clients(ctx context.Context) (map[string]client, error) {
	out, err := s.Tmux.Output(ctx, "list-clients", "-F",
		strings.Join([]string{"#{client_name}", "#{window_id}", "#{session_name}", "#{client_width}", "#{client_height}",
			"#{pane_id}", "#{window_index}"}, sep))
	if err != nil {
		return nil, err
	}
	cs := map[string]client{}
	for _, l := range lines(out) {
		f := split(l, 7)
		w, _ := strconv.Atoi(f[3])
		h, _ := strconv.Atoi(f[4])
		cs[f[0]] = client{name: f[0], window: f[1], session: f[2], width: w, height: h, pane: f[5], index: f[6]}
	}
	return cs, nil
}

func (s *Sidebar) window(ctx context.Context, target string) (window, error) {
	out, err := s.Tmux.Output(ctx, "display-message", "-p", "-t", target, strings.Join([]string{
		"#{window_id}", "#{session_name}", "#{window_layout}", "#{window_width}", "#{window_height}",
		"#{window_zoomed_flag}", "#{" + OptMain + "}", "#{" + OptSize + "}", "#{" + OptMark + "}",
		"#{pane_id}", "#{" + OptLast + "}",
	}, sep))
	if err != nil {
		return window{}, err
	}
	f := split(out, 11)
	w, _ := strconv.Atoi(f[3])
	h, _ := strconv.Atoi(f[4])
	return window{id: f[0], session: f[1], layout: f[2], width: w, height: h, zoomed: f[5] == "1",
		main: f[6], size: f[7], mark: f[8], active: f[9], last: f[10]}, nil
}

// markFormat is where the window's panes are now, to tell the sidebar's own
// layout from a change. No comma: in a loop over panes it would start the
// format of the active one.
const markFormat = "#{P:#{pane_id}:#{pane_left}.#{pane_top}.#{pane_width}.#{pane_height} }"

// KeepNeeded is the tmux condition of the hooks that run Keep: a panel is in
// the window, whose panes are not as the sidebar left them. Each move changes
// the layouts of two windows several times, and a process for each change
// held up the panel's own reads.
const KeepNeeded = "#{&&:#{" + OptOpen + "},#{&&:#{P:#{" + OptClient + "}},#{!=:#{" + OptMark + "}," + markFormat + "}}}"

func (s *Sidebar) mark(ctx context.Context, w string) (string, error) {
	return s.Tmux.Output(ctx, "display-message", "-p", "-t", w, markFormat)
}

// markNow is the command that notes the window's panes as the sidebar left
// them.
func markNow(w string) []string {
	return []string{"set-option", "-w", "-F", "-t", w, OptMark, markFormat}
}

func (s *Sidebar) setMark(ctx context.Context, w string) error {
	_, err := s.Tmux.Run(ctx, markNow(w)...)
	return err
}

func (s *Sidebar) firstPane(ctx context.Context, w string) (string, error) {
	out, err := s.Tmux.Output(ctx, "list-panes", "-t", w, "-F", "#{pane_id}")
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(out, "\n")
	return first, nil
}

// panelIn is the panel in window w other than pane, "" for none. Clients
// of one session show one window, and a window holds one panel: the
// layout has room for one.
func (s *Sidebar) panelIn(ctx context.Context, w, pane string) (string, error) {
	out, err := s.Tmux.Output(ctx, "list-panes", "-t", w, "-F", "#{pane_id}"+sep+"#{"+OptClient+"}")
	if err != nil {
		return "", err
	}
	for _, l := range lines(out) {
		if f := split(l, 2); f[1] != "" && f[0] != pane {
			return f[0], nil
		}
	}
	return "", nil
}

// statusLines is how many rows the status line takes from a client.
func (s *Sidebar) statusLines(ctx context.Context) int {
	v, err := s.Tmux.Output(ctx, "show-options", "-gv", "status")
	if err != nil {
		return 1
	}
	switch v {
	case "off":
		return 0
	case "on":
		return 1
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return 1
}

// mainNow is the window's layout without the panel ("" for none): its
// main area as it is. ok is false when the panel is all there is.
func mainNow(w window, pane string) (layout.Layout, bool) {
	l, err := layout.Parse(w.layout)
	if err != nil {
		return layout.Layout{}, false
	}
	if pane == "" {
		return l, true
	}
	return l.Without(pane)
}

// mainSaved is the main area to lay the window out from: the saved one
// while it has the same panes, else the one there now (a pane was split
// or closed).
func mainSaved(w window, pane string) (layout.Layout, bool) {
	now, ok := mainNow(w, pane)
	if !ok {
		return now, false
	}
	saved, err := layout.Parse(w.main)
	if err != nil || strings.Join(saved.Panes(), " ") != strings.Join(now.Panes(), " ") {
		return now, true
	}
	return saved, true
}

// craft is the whole window: the panel at the left, full height, active
// when focus is true, and the main area scaled into the rest.
func craft(main layout.Layout, w, h int, pane string, width int, focus bool) layout.Layout {
	zero := 0
	left := layout.Cell{Type: layout.Pane, W: width, H: h, Index: &zero, ID: pane, Active: focus}
	if focus {
		main = main.Inactive()
	}
	right := layout.ScaleCell(main.Root, width+1, 0, w-width-1, h)
	root := layout.Cell{Type: layout.Horizontal, W: w, H: h, Cells: []layout.Cell{left, right}}
	if right.Type == layout.Horizontal {
		// One row of panes joins the root's children, as tmux lays it out.
		root.Cells = append([]layout.Cell{left}, right.Cells...)
	}
	main.Root = root
	return main.Numbered()
}

func size(w, h int) string { return strconv.Itoa(w) + " " + strconv.Itoa(h) }

// Toggle opens the client's panel, or closes it when it is open.
func (s *Sidebar) Toggle(ctx context.Context, clientName string) error {
	if clientName == "" {
		return errors.New("sidebar: no client")
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	ps, err := s.panels(ctx)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.client == clientName {
			return s.close(ctx, p, len(ps) == 1, "")
		}
	}
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	c, ok := cs[clientName]
	if !ok {
		return fmt.Errorf("sidebar: no client %q", clientName)
	}
	return s.open(ctx, clientName, c.pane)
}

func (s *Sidebar) open(ctx context.Context, clientName, origin string) error {
	if s.Command == nil {
		return errors.New("sidebar: no panel command")
	}
	w, err := s.window(ctx, origin)
	if err != nil {
		return err
	}
	if other, err := s.panelIn(ctx, w.id, ""); err != nil || other != "" {
		if other != "" {
			s.trace("open: client %s on %s, which has the panel %s", clientName, w.id, other)
		}
		return err
	}
	main, ok := mainNow(w, "")
	if !ok {
		return fmt.Errorf("sidebar: cannot read the layout of %s", w.id)
	}
	first, err := s.firstPane(ctx, w.id)
	if err != nil {
		return err
	}
	width := s.widthIn(w.width)
	// The split marks the panel in the same command: hooks run in the
	// background after a split, and between two calls tmux-revive's save
	// would keep the panel as a pane of the window, and tmux-agent's border
	// count would take it for a split. Without -d the new pane is the
	// target of the commands after the split.
	split := append(s.labelsOff(w.id), "split-window", "-h", "-b", "-f", "-l", strconv.Itoa(width),
		"-t", first, "-P", "-F", "#{pane_id}", s.Command(clientName, origin), ";",
		"set-option", "-p", OptReviveSkip, "1", ";",
		"set-option", "-p", OptClient, clientName)
	pane, err := s.Tmux.Output(ctx, split...)
	if err != nil {
		return err
	}
	args := []string{
		"select-pane", "-t", pane, "-T", "panel", ";",
		"set-option", "-w", "-t", w.id, OptMain, main.String(), ";",
		"set-option", "-w", "-t", w.id, OptSize, size(w.width, w.height), ";",
		"set-option", "-w", "-t", w.id, OptLast, origin, ";",
		"set-option", "-g", OptOpen, "1", ";",
	}
	colours := theme.Read(ctx, s.Tmux)
	args = append(args,
		"set-option", "-p", "-t", pane, "window-style", "bg="+colours.Base+",fg="+colours.Subtext0, ";",
		"set-option", "-p", "-t", pane, "window-active-style", "bg="+colours.Base+",fg="+colours.Text, ";",
		"select-layout", "-t", w.id, craft(main, w.width, w.height, pane, width, true).String())
	if _, err := s.Tmux.Run(ctx, args...); err != nil {
		return err
	}
	return s.setMark(ctx, w.id)
}

// Close closes the client's panel, if it has one.
func (s *Sidebar) Close(ctx context.Context, clientName string) error {
	return s.closeWhere(ctx, func(p panel) bool { return p.client == clientName }, "")
}

// ClosePane closes the panel in pane, and gives focus the focus when it is
// not "". The panel's own process ends that way, so it must be the last
// thing that process asks of tmux.
func (s *Sidebar) ClosePane(ctx context.Context, pane, focus string) error {
	return s.closeWhere(ctx, func(p panel) bool { return p.pane == pane }, focus)
}

// Landing is the pane that gets the focus when the panel in pane closes:
// the active pane of its window's main area, else its first pane.
func (s *Sidebar) Landing(ctx context.Context, pane string) (string, error) {
	w, err := s.window(ctx, pane)
	if err != nil {
		return "", err
	}
	main, ok := mainSaved(w, pane)
	if !ok {
		return "", nil
	}
	if id := main.ActivePane(); id != "" {
		return id, nil
	}
	return main.Panes()[0], nil
}

func (s *Sidebar) closeWhere(ctx context.Context, which func(panel) bool, focus string) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	ps, err := s.panels(ctx)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if which(p) {
			return s.close(ctx, p, len(ps) == 1, focus)
		}
	}
	return nil
}

// close kills the panel and lays its window out from the main area, then
// gives focus the focus, unless it is "". The hooks stop with the last
// panel.
func (s *Sidebar) close(ctx context.Context, p panel, last bool, focus string) error {
	w, err := s.window(ctx, p.window)
	if err != nil {
		return err
	}
	var args []string
	if last {
		args = append(args, "set-option", "-gu", OptOpen, ";")
	}
	args = append(args, forget(w.id)...)
	args = append(args, "kill-pane", "-t", p.pane)
	if main, ok := mainSaved(w, p.pane); ok {
		args = append(args, ";")
		args = append(args, s.labels(w.id)...)
		args = append(args, "select-layout", "-t", w.id, main.Scale(w.width, w.height).String())
	}
	if focus != "" {
		args = append(args, ";", "select-pane", "-t", focus)
	}
	_, err = s.Tmux.Run(ctx, args...)
	return err
}

// forget is the commands that drop the sidebar's options of a window.
func forget(w string) []string {
	var args []string
	for _, o := range []string{OptMain, OptSize, OptMark, OptLast} {
		args = append(args, "set-option", "-wu", "-t", w, o, ";")
	}
	return args
}

// Go shows target (a window or a pane) on the client. The client's panel
// moves there first, in the same command list, so tmux draws once. With
// a panel the client goes to target's window and the focus stays where
// it was; without one, to target itself.
func (s *Sidebar) Go(ctx context.Context, clientName, target string) error {
	_, err := s.goTo(ctx, clientName, target, false, "go")
	return err
}

// GoFocus is Go for the panel's cursor on target's row: a go to the
// window the panel went to or placed its cursor in last does nothing, and
// moved is false.
func (s *Sidebar) GoFocus(ctx context.Context, clientName, target string) (moved bool, err error) {
	return s.goTo(ctx, clientName, target, true, "go to the cursor's row")
}

// GoWant takes the client's panel and the client to the row the panel's
// keys noted last, which want reads under the panel's lock: of the gos a
// held key starts, the first to get the lock takes the client to the row
// noted last, and the others find it there. A client with no panel (it
// closed meanwhile) stays where it is, as does one already there. want
// names the row by its key, a pane's, window's or session's id (in a
// window that is in two sessions, after the session's): the client goes
// to that pane, or the window's or session's current one.
func (s *Sidebar) GoWant(ctx context.Context, clientName string, want func() string) (target string, moved bool, err error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return "", false, err
	}
	defer unlock()
	target = want()
	if target == "" {
		return "", false, nil
	}
	ps, err := s.panels(ctx)
	if err != nil {
		return target, false, err
	}
	i := slices.IndexFunc(ps, func(p panel) bool { return p.client == clientName })
	if i < 0 {
		return target, false, nil
	}
	cs, err := s.clients(ctx)
	if err != nil {
		return target, false, err
	}
	to, err := s.window(ctx, target)
	if err != nil {
		return target, false, err
	}
	// Where the client is, not where the panel went last: the client can
	// have gone elsewhere some other way since.
	if c, ok := cs[clientName]; !ok || (c.window == to.id && ps[i].window == to.id) {
		return target, false, nil
	}
	// The key as a target the trace can tell, read now: the panel's
	// join renumbers a window's panes. A pane in a split window by its
	// index, as the client goes to that pane, not the window's active one.
	format := "=#{session_name}:#{window_index}"
	if strings.Contains(target, "%") { // a pane's key, maybe after its session and window
		format += "#{?#{==:#{window_panes},1},,.#{pane_index}}"
	}
	at, err := s.Tmux.Output(ctx, "display-message", "-p", "-t", target, format)
	if err != nil {
		return target, false, err
	}
	moved, err = s.goLocked(ctx, clientName, at, false, ps, "go to the row in .want")
	return target, moved, err
}

func (s *Sidebar) goTo(ctx context.Context, clientName, target string, once bool, why string) (moved bool, err error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	return s.goLocked(ctx, clientName, target, once, nil, why)
}

// goLocked is goTo under the lock, with the panels read already (nil:
// not yet). why goes to the trace.
func (s *Sidebar) goLocked(ctx context.Context, clientName, target string, once bool, ps []panel, why string) (moved bool, err error) {
	if ps == nil {
		if ps, err = s.panels(ctx); err != nil {
			return false, err
		}
	}
	cs, err := s.clients(ctx)
	if err != nil {
		return false, err
	}
	return s.goFrom(ctx, clientName, target, once, ps, cs, why)
}

// goFrom is goLocked with the panels and the clients read.
func (s *Sidebar) goFrom(ctx context.Context, clientName, target string, once bool, ps []panel, cs map[string]client, why string) (moved bool, err error) {
	c, ok := cs[clientName]
	for _, p := range ps {
		if ok && p.client == clientName {
			to, err := s.window(ctx, target)
			if err != nil {
				return false, err
			}
			if once && p.went == to.id {
				return false, nil
			}
			closed, err := s.moveTo(ctx, c, p, to, true, why+" "+target)
			if err != nil || closed {
				return true, err
			}
			_, err = s.Tmux.Run(ctx, "set-option", "-p", "-t", p.pane, OptWent, to.id)
			return true, err
		}
	}
	s.trace("%s: client %q to %s, no panel", why, clientName, target)
	args := []string{"switch-client"}
	if clientName != "" {
		args = append(args, "-c", clientName)
	}
	if _, err := s.Tmux.Run(ctx, append(args, "-t", target)...); err != nil {
		return false, err
	}
	return true, nil
}

// Placed notes that the panel pane shows its cursor on the row of
// window, where its client is.
func (s *Sidebar) Placed(ctx context.Context, pane, window string) error {
	id, err := s.Tmux.Output(ctx, "display-message", "-p", "-t", window, "#{window_id}")
	if err != nil {
		return err
	}
	_, err = s.Tmux.Run(ctx, "set-option", "-p", "-t", pane, OptWent, id)
	return err
}

// move joins the panel into target's window and, with take, switches the
// client there. The window it leaves is laid out from its main area; the
// window it joins, for the client's size, which the window takes as the
// client switches to it.
func (s *Sidebar) move(ctx context.Context, c client, p panel, target string, take bool, why string) (closed bool, err error) {
	to, err := s.window(ctx, target)
	if err != nil {
		return false, err
	}
	return s.moveTo(ctx, c, p, to, take, why)
}

// moveTo is move, to the window read already. why goes to the trace. A
// panel whose way is barred by another panel closes: closed is true.
func (s *Sidebar) moveTo(ctx context.Context, c client, p panel, to window, take bool, why string) (closed bool, err error) {
	if to.id != p.window {
		other, err := s.panelIn(ctx, to.id, p.pane)
		if err != nil {
			return false, err
		}
		if other != "" {
			s.trace("%s: panel %s closes, %s has the panel %s; client %s → %s", why, p.pane, to.id, other, c.name, to.id)
			if err := s.close(ctx, p, false, ""); err != nil {
				return false, err
			}
			if take {
				_, err = s.Tmux.Run(ctx, "switch-client", "-c", c.name, "-t", to.id)
			}
			return true, err
		}
	}
	if take {
		s.trace("%s: client %s %s → %s, panel %s %s → %s", why, c.name, c.window, to.id, p.pane, p.window, to.id)
	} else if to.id != p.window {
		s.trace("%s: panel %s %s → %s, client %s stays on %s", why, p.pane, p.window, to.id, c.name, c.window)
	}
	if to.id == p.window {
		if !take {
			return false, nil
		}
		_, err := s.Tmux.Run(ctx, "switch-client", "-c", c.name, "-t", to.id)
		return false, err
	}
	from, err := s.window(ctx, p.window)
	if err != nil {
		return false, err
	}
	toMain, ok := mainNow(to, "")
	if !ok {
		return false, fmt.Errorf("sidebar: cannot read the layout of %s", to.id)
	}
	first, err := s.firstPane(ctx, to.id)
	if err != nil {
		return false, err
	}
	w, h := c.width, c.height-s.statusLines(ctx)
	if w < 3 || h < 1 { // no size known: the window's own
		w, h = to.width, to.height
	}
	width := s.widthIn(w)
	// Without -d, join-pane gives the panel its focus and also makes the
	// window its session's current one. With take the client goes there
	// anyway. Without, a follow that read the client's window just before
	// the client's next switch would take it back: select-pane gives the
	// focus, and no window.
	args := append(s.labelsOff(to.id), "join-pane")
	if !p.active || !take {
		args = append(args, "-d")
	}
	args = append(args, "-h", "-b", "-f", "-l", strconv.Itoa(width), "-s", p.pane, "-t", first, ";")
	if p.active && !take {
		args = append(args, "select-pane", "-t", p.pane, ";")
	}
	if fromMain, ok := mainSaved(from, p.pane); ok {
		args = append(args, forget(from.id)...)
		args = append(args, s.labels(from.id)...)
		args = append(args, "select-layout", "-t", from.id, fromMain.Scale(from.width, from.height).String(), ";")
	}
	if take {
		args = append(args, "switch-client", "-c", c.name, "-t", to.id, ";")
	}
	args = append(args,
		"set-option", "-w", "-t", to.id, OptMain, toMain.String(), ";",
		"set-option", "-w", "-t", to.id, OptSize, size(w, h), ";",
		"set-option", "-w", "-t", to.id, OptLast, to.active, ";",
		"select-layout", "-t", to.id, craft(toMain, w, h, p.pane, width, p.active).String(), ";")
	args = append(args, markNow(to.id)...) // in the list: the hooks run after it
	if _, err := s.Tmux.Run(ctx, args...); err != nil {
		return false, err
	}
	if s.went != nil {
		s.went(p.pane, to.id)
	}
	// Again: a window shown for the first time gets the client's size after
	// the list.
	return false, s.setMark(ctx, to.id)
}

// windowsBeside are the ids and the indexes of the windows of c's session,
// and which of them c is on.
func (s *Sidebar) windowsBeside(ctx context.Context, c client) (ids, indexes []string, at int, err error) {
	out, err := s.Tmux.Output(ctx, "list-windows", "-t", c.window, "-F", "#{window_id}"+sep+"#{window_index}")
	if err != nil {
		return nil, nil, 0, err
	}
	for i, l := range lines(out) {
		f := split(l, 2)
		ids, indexes = append(ids, f[0]), append(indexes, f[1])
		if f[0] == c.window {
			at = i
		}
	}
	return ids, indexes, at, nil
}

// Step goes to the next (+) or previous (-) window of the client's
// session, or to the one with index n, panel and all. went, when not nil,
// gets the panel's pane and the window as soon as the client is there: the
// rest is for the sidebar's own books.
func (s *Sidebar) Step(ctx context.Context, clientName, spec string, went func(pane, window string)) error {
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	c, ok := cs[clientName]
	if !ok {
		return fmt.Errorf("sidebar: no client %q", clientName)
	}
	ids, indexes, at, err := s.windowsBeside(ctx, c)
	if err != nil || len(ids) == 0 {
		return err
	}
	target := ""
	switch spec {
	case "+":
		target = ids[(at+1)%len(ids)]
	case "-":
		target = ids[(at+len(ids)-1)%len(ids)]
	default:
		for i, n := range indexes {
			if n == spec {
				target = ids[i]
			}
		}
	}
	if target == "" {
		_, err := s.Tmux.Run(ctx, "display-message", "-c", clientName, "no window "+spec)
		return err
	}
	step := *s
	step.went = went
	_, err = step.goTo(ctx, clientName, target, false, "step "+spec)
	return err
}

// Wheel takes the client past the windows that the ticks of WheelBinding
// counted, to the one they end on, panel and all. It starts at a burst's
// second tick, and wait returns at its end (the channel WheelEnd): the
// client then waits for no process to start. toward, when not nil, gets the
// panel's pane and the window just before the client goes there, and
// returns what to call once it is there.
func (s *Sidebar) Wheel(ctx context.Context, clientName string, wait func(context.Context) error, toward func(pane, window string) (there func())) error {
	for {
		err := wait(ctx)
		if err == nil {
			err = s.wheelTo(ctx, clientName, toward)
		}
		if err != nil { // the next tick starts afresh
			_, end := s.Tmux.Run(context.WithoutCancel(ctx), "set-environment", "-gu", envWheeling)
			return errors.Join(err, end)
		}
		// Ticks since then are this run's too.
		more, err := s.Tmux.Output(ctx, "if-shell", "-F", "#{==:#{"+envWheel+"},0}", "set-environment -gu "+envWheeling, ";",
			"display-message", "-p", "#{"+envWheeling+"}")
		if err != nil || more == "" {
			return err
		}
	}
}

// wheelTo takes the ticks counted and moves the client by them.
func (s *Sidebar) wheelTo(ctx context.Context, clientName string, toward func(pane, window string) (there func())) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	out, err := s.Tmux.Output(ctx, "display-message", "-p", "#{"+envWheel+"}", ";", "set-environment", "-gh", envWheel, "0")
	if err != nil {
		return err
	}
	n, _ := strconv.Atoi(out)
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	c, ok := cs[clientName]
	if !ok {
		return fmt.Errorf("sidebar: no client %q", clientName)
	}
	ids, _, at, err := s.windowsBeside(ctx, c)
	if err != nil || len(ids) == 0 || n%len(ids) == 0 {
		return err
	}
	to := ids[((at+n)%len(ids)+len(ids))%len(ids)]
	ps, err := s.panels(ctx)
	if err != nil {
		return err
	}
	if at := slices.IndexFunc(ps, func(p panel) bool { return p.client == clientName }); at >= 0 && toward != nil {
		defer toward(ps[at].pane, to)()
	}
	_, err = s.goFrom(ctx, clientName, to, false, ps, cs, fmt.Sprintf("wheel %+d", n))
	return err
}

// What WheelBinding keeps in tmux's global environment, hidden from the
// programs tmux starts: a change of an option draws every client's screen
// again, and these change with each tick.
const (
	envWheel    = "SIDEBAR_WHEEL"    // the ticks counted, down less up
	envWheeling = "SIDEBAR_WHEELING" // set in a burst: 1, or 2 once Wheel was started
	envTick     = "SIDEBAR_TICK"     // counts every tick: it tells which was the last
)

// WheelEnd is the wait-for channel that the end of a burst signals.
const WheelEnd = "sidebar-wheel"

// wheelQuiet is how long after a tick the burst is over, in seconds: fast
// ticks come about 20 ms apart, and a shorter wait shows windows on the way.
const wheelQuiet = "0.025"

// WheelBinding is what a tick of the wheel over the status line does, by
// (1 or -1) windows on: plain, tmux's own command, with no panel open. With
// one, the first tick runs plain too. Those that come within wheelQuiet of
// the one before are only counted, by tmux itself, and once they stop, the
// client goes to the window they end on (Wheel, which the shell command
// wheel runs): a fast turn drew every window on its way, and the panel then
// ran after them.
func WheelBinding(by int, plain, wheel string) string {
	const set, unset = "set-environment -gh ", "set-environment -gu "
	add := func(name string, n int) string {
		return "set-environment -ghF " + name + ` "#{e|+:#{?#{` + name + `},#{` + name + `},0},` + strconv.Itoa(n) + `}"`
	}
	return `if-shell -F "#{` + OptOpen + `}" { ` +
		`if-shell -F "#{` + envWheeling + `}" { ` + add(envWheel, by) + ` ; ` +
		`if-shell -F "#{==:#{` + envWheeling + `},1}" { ` + set + envWheeling + ` 2 ; ` +
		// A run that died took no ticks since: the next one starts afresh.
		`run-shell -b "` + wheel + ` || tmux ` + unset + envWheeling + `" } } ` +
		`{ ` + set + envWheeling + ` 1 ; ` + set + envWheel + ` 0 ; ` + plain + ` } ; ` +
		add(envTick, 1) + ` ; ` +
		// tmux expands the string at once, and what has ## when it runs.
		`run-shell -b -d ` + wheelQuiet + ` -C "if-shell -F '##{==:##{` + envTick + `},#{` + envTick + `}}' { ` +
		`if-shell -F '##{==:##{` + envWheeling + `},2}' { wait-for -S ` + WheelEnd + ` } { ` + unset + envWheeling + ` } }" } { ` + plain + ` }`
}

// Preset applies a preset layout (a name, next or previous) to the main
// panes of the client's window: the panel steps out of the window, the
// preset applies to the rest, and the panel joins again at the left, in
// one command list.
func (s *Sidebar) Preset(ctx context.Context, clientName, what string) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	c, ok := cs[clientName]
	if !ok {
		return fmt.Errorf("sidebar: no client %q", clientName)
	}
	var step []string
	switch what {
	case "next":
		step = []string{"next-layout", "-t", c.window}
	case "previous":
		step = []string{"previous-layout", "-t", c.window}
	default:
		step = []string{"select-layout", "-t", c.window, what}
	}
	ps, err := s.panels(ctx)
	if err != nil {
		return err
	}
	var p *panel
	for i := range ps {
		if ps[i].client == clientName && ps[i].window == c.window {
			p = &ps[i]
		}
	}
	if p == nil {
		_, err := s.Tmux.Run(ctx, step...)
		return err
	}
	out, err := s.Tmux.Output(ctx, "list-panes", "-t", c.window, "-F", "#{pane_id}")
	if err != nil {
		return err
	}
	main1 := ""
	for _, id := range lines(out) {
		if id != p.pane {
			main1 = id
			break
		}
	}
	if main1 == "" {
		return nil
	}
	w, err := s.window(ctx, c.window)
	if err != nil {
		return err
	}
	join := []string{"join-pane"}
	if !p.active {
		join = append(join, "-d")
	}
	join = append(join, "-h", "-b", "-f", "-l", strconv.Itoa(s.widthIn(w.width)), "-s", p.pane, "-t", main1)
	args := append([]string{"break-pane", "-d", "-s", p.pane, ";"}, step...)
	args = append(append(args, ";"), join...)
	_, err = s.Tmux.Run(ctx, args...)
	return err
}

// Follow moves each panel to its client's window, after a switch that
// did not go through Go (a click, choose-tree, a key of tmux's own). A
// panel whose client is gone closes. place names the clients whose panel
// needs its cursor placed. A switch runs Follow twice (two hooks), and so
// does each go, whose panel is where it belongs: fzf moved that cursor
// itself, and a place would make it read the rows once more.
func (s *Sidebar) Follow(ctx context.Context) (place []string, err error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	ps, err := s.panels(ctx)
	if err != nil {
		return nil, err
	}
	cs, err := s.clients(ctx)
	if err != nil {
		return nil, err
	}
	var errs []error
	left := len(ps)
	for _, p := range ps {
		c, ok := cs[p.client]
		// Each switch runs this, whoever made it: the trace's timeline.
		s.trace("follow: client %q on %s, panel %s in %s", p.client, c.window, p.pane, p.window)
		switch {
		case !ok:
			errs = append(errs, s.close(ctx, p, left == 1, ""))
			left--
		case c.window != p.window:
			// The client is there: a switch to a window read before
			// its next switch would take it back.
			closed, err := s.move(ctx, c, p, c.window, false, "follow")
			if err == nil && !closed {
				_, err = s.Tmux.Run(ctx, "set-option", "-p", "-t", p.pane, OptWent, c.window)
				place = append(place, p.client)
			}
			errs = append(errs, err)
		case p.went != c.window:
			place = append(place, p.client)
		}
	}
	return place, errors.Join(errs...)
}

// Keep puts each panel back at the left, full height, at its width,
// after a layout change or a resize:
//
//   - the window's size changed: laid out again from the saved main area,
//     whose proportions tmux's own resize does not keep;
//   - the panel is in place at its width: the main area changed on
//     purpose (a split, a resize of a main pane), and is saved;
//   - in place at another width: back to its width, from the saved main
//     area;
//   - out of place (a preset, a rotation, a swap): the main area is what
//     is there without the panel.
//
// A window that looks as the sidebar left it is not touched, nor one
// zoomed. A panel left alone in its window (its last other pane closed)
// moves to another window, and the client with it.
func (s *Sidebar) Keep(ctx context.Context) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	ps, err := s.panels(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range ps {
		errs = append(errs, s.keep(ctx, p, len(ps)))
	}
	return errors.Join(errs...)
}

func (s *Sidebar) keep(ctx context.Context, p panel, open int) error {
	w, err := s.window(ctx, p.window)
	if err != nil {
		return err
	}
	if w.zoomed {
		return nil
	}
	if _, ok := mainNow(w, p.pane); !ok {
		return s.alone(ctx, p, open)
	}
	adopted, err := s.adopt(ctx, w, p)
	if err != nil {
		return err
	}
	if adopted {
		if w, err = s.window(ctx, p.window); err != nil {
			return err
		}
	}
	m, err := s.mark(ctx, w.id)
	if err != nil || m == w.mark {
		return err
	}
	geo, err := s.Tmux.Output(ctx, "display-message", "-p", "-t", p.pane,
		"#{pane_at_left}#{pane_at_top}#{pane_at_bottom}"+sep+"#{pane_width}")
	if err != nil {
		return err
	}
	f := split(geo, 2)
	inPlace := f[0] == "111"
	width := s.widthIn(w.width)
	var main layout.Layout
	switch {
	case w.size != size(w.width, w.height):
		main, _ = mainSaved(w, p.pane)
	case inPlace && f[1] == strconv.Itoa(width):
		now, _ := mainNow(w, p.pane)
		_, err := s.Tmux.Run(ctx, "set-option", "-w", "-t", w.id, OptMain, now.String(), ";",
			"set-option", "-w", "-t", w.id, OptMark, m)
		return err
	case inPlace:
		main, _ = mainSaved(w, p.pane)
	default:
		main, _ = mainNow(w, p.pane)
	}
	if _, err := s.Tmux.Run(ctx,
		"set-option", "-w", "-t", w.id, OptMain, main.String(), ";",
		"set-option", "-w", "-t", w.id, OptSize, size(w.width, w.height), ";",
		"select-layout", "-t", w.id, craft(main, w.width, w.height, p.pane, width, p.active).String()); err != nil {
		return err
	}
	return s.setMark(ctx, w.id)
}

// adopt moves the panes split off the panel (a split key pressed with the
// focus in it: tmux splits the active pane) to the main pane that had the
// focus last, split the same way, at half its size. A pane started with
// the default shell starts again in that pane's folder when it was just
// split, or when it is at an idle shell prompt with no child processes.
// It reports whether it moved any.
func (s *Sidebar) adopt(ctx context.Context, w window, p panel) (bool, error) {
	saved, err := layout.Parse(w.main)
	if err != nil {
		return false, nil
	}
	known := saved.Panes()
	out, err := s.Tmux.Output(ctx, "list-panes", "-t", w.id, "-F",
		strings.Join([]string{"#{pane_id}", "#{pane_left}", "#{pane_start_command}", "#{pane_current_path}", "#{pane_pid}"}, sep))
	if err != nil {
		return false, err
	}
	type live struct {
		id    string
		left  int
		start string
		cwd   string
		pid   int
	}
	var mains, fresh []live
	for _, l := range lines(out) {
		f := split(l, 5)
		left, _ := strconv.Atoi(f[1])
		pid, _ := strconv.Atoi(f[4])
		pn := live{id: f[0], left: left, start: f[2], cwd: f[3], pid: pid}
		switch {
		case pn.id == p.pane:
		case slices.Contains(known, pn.id):
			mains = append(mains, pn)
		case left < s.widthIn(w.width):
			fresh = append(fresh, pn) // in the panel's column: split off it
		}
	}
	if len(fresh) == 0 || len(mains) == 0 {
		return false, nil
	}
	target := mains[0]
	for _, want := range []string{w.last, saved.ActivePane()} {
		if i := slices.IndexFunc(mains, func(m live) bool { return m.id == want }); want != "" && i >= 0 {
			target = mains[i]
			break
		}
	}
	var args []string
	var defaultShell string
	var shellLoaded bool
	for _, pn := range fresh {
		dir := "-h" // beside the panel: a split side by side
		if pn.left == 0 {
			dir = "-v" // below it, at the same left edge: one above the other
		}
		args = append(args, "move-pane", dir, "-l", "50%", "-s", pn.id, "-t", target.id, ";")
		if pn.start == "" && target.cwd != "" && pn.cwd != target.cwd && pn.pid > 0 {
			respawn := isFreshPane("/proc", pn.pid)
			if !respawn {
				if !shellLoaded {
					defaultShell, _ = s.Tmux.Output(ctx, "show-options", "-gv", "default-shell")
					shellLoaded = true
				}
				respawn = foreground.IsShell("/proc", pn.pid, defaultShell) && !hasChildren("/proc", pn.pid)
			}
			if respawn {
				args = append(args, "respawn-pane", "-k", "-t", pn.id, "-c", target.cwd, ";")
			}
		}
	}
	if _, err := s.Tmux.Run(ctx, args[:len(args)-1]...); err != nil {
		return false, err
	}
	// tmux gave the room the new pane left to its neighbour before the
	// split: lay the window out with each new pane and its target even.
	if w, err = s.window(ctx, w.id); err != nil {
		return false, err
	}
	main, ok := mainNow(w, p.pane)
	if !ok {
		return true, nil
	}
	for _, pn := range fresh {
		main = main.Even(target.id, pn.id)
	}
	_, err = s.Tmux.Run(ctx,
		"set-option", "-w", "-t", w.id, OptMain, main.String(), ";",
		"set-option", "-w", "-t", w.id, OptSize, size(w.width, w.height), ";",
		"select-layout", "-t", w.id, craft(main, w.width, w.height, p.pane, s.widthIn(w.width), w.active == p.pane).String())
	return true, err
}

// adoptFreshAge is how recently a pane's process must have started to be
// treated as a fresh split off the panel (respawned even while its shell's
// startup script runs foreground external commands).
const adoptFreshAge = 2 * time.Second

// clockTicks is USER_HZ, the unit of /proc/<pid>/stat starttime on Linux.
const clockTicks = 100

// isFreshPane reports whether pid started within adoptFreshAge.
func isFreshPane(procRoot string, pid int) bool {
	stat, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return false
	}
	f := strings.Fields(string(stat[i+1:]))
	if len(f) <= 19 {
		return false
	}
	ticks, err := strconv.ParseUint(f[19], 10, 64)
	if err != nil {
		return false
	}
	up, err := os.ReadFile(filepath.Join(procRoot, "uptime"))
	if err != nil {
		return false
	}
	uf := strings.Fields(string(up))
	if len(uf) == 0 {
		return false
	}
	uptime, err := strconv.ParseFloat(uf[0], 64)
	if err != nil {
		return false
	}
	age := uptime - float64(ticks)/clockTicks
	if age < 0 {
		age = 0
	}
	return time.Duration(age*float64(time.Second)) <= adoptFreshAge
}

// hasChildren reports whether pid has any direct child process. It reads
// /proc/<pid>/task/*/children, falling back to scanning /proc for ppid.
func hasChildren(procRoot string, pid int) bool {
	taskDir := filepath.Join(procRoot, strconv.Itoa(pid), "task")
	if tasks, err := os.ReadDir(taskDir); err == nil && len(tasks) > 0 {
		readAny := false
		for _, t := range tasks {
			data, err := os.ReadFile(filepath.Join(taskDir, t.Name(), "children"))
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				readAny = false
				break
			}
			readAny = true
			if len(strings.Fields(string(data))) > 0 {
				return true
			}
		}
		if readAny {
			return false
		}
	}
	des, err := os.ReadDir(procRoot)
	if err != nil {
		return true
	}
	for _, de := range des {
		if !de.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(de.Name()); err != nil {
			continue
		}
		if ppid, ok := readPPID(procRoot, de.Name()); ok && ppid == pid {
			return true
		}
	}
	return false
}

func readPPID(procRoot, name string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(procRoot, name, "stat"))
	if err != nil {
		return 0, false
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(f[1])
	return ppid, err == nil
}

// alone moves a panel that is all its window has left to another window,
// with its client, which tmux would have moved there, and without the
// focus. With nowhere to go, or no client, the panel closes.
func (s *Sidebar) alone(ctx context.Context, p panel, open int) error {
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	c, ok := cs[p.client]
	if !ok {
		return s.close(ctx, p, open == 1, "")
	}
	to, err := s.elsewhere(ctx, p.window, "")
	if err != nil {
		return err
	}
	if to == "" {
		return s.close(ctx, p, open == 1, "")
	}
	// Alone, the panel is its window's active pane whether or not it had
	// the focus: the focus stays with the pane the window it goes to had.
	p.active = false
	_, err = s.move(ctx, c, p, to, true, "the panel alone in its window")
	return err
}

// elsewhere is the window a panel goes to when its window goes: the last
// window of the same session, else another of its windows, else the
// current window of another session. Never the session avoid, nor one
// the sidebar skips. "" when there is none.
func (s *Sidebar) elsewhere(ctx context.Context, from, avoid string) (string, error) {
	out, err := s.Tmux.Output(ctx, "list-windows", "-a", "-F",
		strings.Join([]string{"#{window_id}", "#{session_name}", "#{window_active}", "#{window_last_flag}"}, sep))
	if err != nil {
		return "", err
	}
	type row struct{ id, session, active, last string }
	var rows []row
	session := ""
	for _, l := range lines(out) {
		f := split(l, 4)
		r := row{f[0], f[1], f[2], f[3]}
		rows = append(rows, r)
		if r.id == from && session == "" {
			session = r.session
		}
	}
	ok := func(r row) bool { return r.id != from && r.session != avoid && !s.skip(r.session) }
	if session != avoid {
		for _, want := range []func(row) bool{
			func(r row) bool { return r.last == "1" },
			func(row) bool { return true },
		} {
			for _, r := range rows {
				if r.session == session && ok(r) && want(r) {
					return r.id, nil
				}
			}
		}
	}
	for _, r := range rows {
		if r.session != session && r.active == "1" && ok(r) {
			return r.id, nil
		}
	}
	return "", nil
}

// Evacuate moves each panel out of what killing target (a session, a
// window or a pane, as the panel's rows name them) takes with it: the
// panel would die with the window, or be all that is left of it. The
// client goes along. A panel with nowhere to go closes.
func (s *Sidebar) Evacuate(ctx context.Context, target string) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	session, rest, _ := strings.Cut(strings.TrimPrefix(target, "="), ":")
	out, err := s.Tmux.Output(ctx, "display-message", "-p", "-t", target, "#{window_id}"+sep+"#{window_panes}")
	if err != nil {
		return err
	}
	f := split(out, 2)
	wid, panes := f[0], f[1]
	ps, err := s.panels(ctx)
	if err != nil {
		return err
	}
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	isSession, isPane := rest == "", strings.Contains(rest, ".")
	var errs []error
	left := len(ps)
	for _, p := range ps {
		hit := p.window == wid && (!isPane || panes == "2")
		avoid := ""
		if isSession {
			hit, avoid = p.session == session, session
		}
		if !hit {
			continue
		}
		c, ok := cs[p.client]
		to := ""
		if ok {
			if to, err = s.elsewhere(ctx, p.window, avoid); err != nil {
				return err
			}
		}
		if to == "" {
			errs = append(errs, s.close(ctx, p, left == 1, ""))
			left--
			continue
		}
		_, err := s.move(ctx, c, p, to, true, "evacuate "+target)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Panels runs send for every open panel: send reaches the fzf of client's
// panel on its socket. A panel not listening yet reads the windows, and
// places its cursor, when it starts.
func (s *Sidebar) Panels(ctx context.Context, send func(ctx context.Context, client, socket string) error) error {
	out, err := s.Tmux.Output(ctx, "list-panes", "-a", "-F", "#{"+OptClient+"}"+sep+"#{"+OptListen+"}")
	if err != nil {
		return err
	}
	var errs []error
	seen := map[string]bool{}
	for _, l := range lines(out) {
		f := split(l, 2)
		if f[0] == "" || f[1] == "" || seen[f[1]] { // a linked window lists its panes again
			continue
		}
		seen[f[1]] = true
		errs = append(errs, send(ctx, f[0], f[1]))
	}
	return errors.Join(errs...)
}

// ClientPane is the pane the client shows, and its window as
// "=session:index"; "" for a client that is not there. (display-message
// -c names the client to show a message on, not the pane to read.)
func (s *Sidebar) ClientPane(ctx context.Context, clientName string) (pane, window string, err error) {
	cs, err := s.clients(ctx)
	if err != nil {
		return "", "", err
	}
	c, ok := cs[clientName]
	if !ok {
		return "", "", nil
	}
	return c.pane, "=" + c.session + ":" + c.index, nil
}

// PanelOf is the client's panel pane; "" when it has none.
func (s *Sidebar) PanelOf(ctx context.Context, clientName string) (string, error) {
	ps, err := s.panels(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range ps {
		if p.client == clientName {
			return p.pane, nil
		}
	}
	return "", nil
}
