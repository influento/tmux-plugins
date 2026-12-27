package sidebar

import (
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
)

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
	if err != nil {
		// tmux stops a command list at the first error; if break-pane already
		// moved the panel out before step failed, rejoin it and restore the
		// window's previous layout.
		rctx := context.WithoutCancel(ctx)
		if cur, perr := s.Tmux.Output(rctx, "display-message", "-p", "-t", p.pane, "#{window_id}"); perr == nil && cur != "" && cur != c.window {
			rejoin := slices.Clone(join)
			if w.layout != "" {
				rejoin = append(rejoin, ";", "select-layout", "-t", c.window, w.layout)
			}
			_, _ = s.Tmux.Run(rctx, rejoin...)
		}
	}
	return err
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
		errs = append(errs, s.keep(ctx, p))
	}
	return errors.Join(errs...)
}

func (s *Sidebar) keep(ctx context.Context, p panel) error {
	w, err := s.window(ctx, p.window)
	if err != nil {
		return err
	}
	if w.zoomed {
		return nil
	}
	if _, ok := mainNow(w, p.pane); !ok {
		return s.alone(ctx, p)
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
	freshCheck := s.isFresh
	if freshCheck == nil {
		freshCheck = func(pid int) bool { return isFreshPane("/proc", pid) }
	}
	for _, pn := range fresh {
		dir := "-h" // beside the panel: a split side by side
		if pn.left == 0 {
			dir = "-v" // below it, at the same left edge: one above the other
		}
		args = append(args, "move-pane", dir, "-l", "50%", "-s", pn.id, "-t", target.id, ";")
		if pn.start == "" && target.cwd != "" && pn.cwd != target.cwd && pn.pid > 0 {
			respawn := freshCheck(pn.pid)
			if !respawn {
				if !shellLoaded {
					defaultShell, _ = s.Tmux.Output(ctx, "show-options", "-gv", "default-shell")
					shellLoaded = true
				}
				respawn = foreground.IsShell("/proc", pn.pid, defaultShell) && !foreground.HasChildren("/proc", pn.pid)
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

// isFreshPane reports whether pid started within adoptFreshAge.
func isFreshPane(procRoot string, pid int) bool {
	st, err := foreground.ReadStat(procRoot, pid)
	if err != nil || st.Start == "" {
		return false
	}
	ticks, err := strconv.ParseUint(st.Start, 10, 64)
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
	age := uptime - float64(ticks)/foreground.ClockTicks
	if age < 0 {
		age = 0
	}
	return time.Duration(age*float64(time.Second)) <= adoptFreshAge
}

// alone moves a panel that is all its window has left to another window,
// with its client, which tmux would have moved there, and without the
// focus. With nowhere to go, or no client, the panel closes.
func (s *Sidebar) alone(ctx context.Context, p panel) error {
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	c, ok := cs[p.client]
	if !ok {
		return s.close(ctx, p, "")
	}
	to, err := s.elsewhere(ctx, p.window, "")
	if err != nil {
		return err
	}
	if to == "" {
		return s.close(ctx, p, "")
	}
	// Alone, the panel is its window's active pane whether or not it had
	// the focus: the focus stays with the pane the window it goes to had.
	p.active = false
	_, err = s.move(ctx, c, p, to, true, "the panel alone in its window")
	return err
}
