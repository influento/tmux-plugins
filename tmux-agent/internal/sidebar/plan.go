package sidebar

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/layout"
)

// This file decides and builds commands from what the caller read: it does
// no I/O, so its tests need no tmux server.

// panelWidth is the panel's width in a window w columns wide: want
// (DefaultWidth when it is not positive), at most half.
func panelWidth(want, w int) int {
	if want <= 0 {
		want = DefaultWidth
	}
	return max(1, min(want, (w-1)/2))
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

// sizeStr is what OptSize holds for a window w×h.
func sizeStr(w, h int) string { return strconv.Itoa(w) + " " + strconv.Itoa(h) }

// landingPane is the pane that gets the focus when the panel in pane goes:
// the main area's active pane, else its first; "" with no main area.
func landingPane(w window, pane string) string {
	main, ok := mainSaved(w, pane)
	if !ok {
		return ""
	}
	if id := main.ActivePane(); id != "" {
		return id
	}
	return main.Panes()[0]
}

// decideKeep is the main area Keep goes on with, by its four cases (see
// Keep). saveOnly is true when the panel is in place at its width: the main
// area is only noted, and nothing is laid out.
func decideKeep(w window, pane string, at place, width int) (main layout.Layout, saveOnly bool) {
	switch {
	case w.size != sizeStr(w.width, w.height):
		main, _ = mainSaved(w, pane)
	case at.inPlace && at.width == width:
		main, _ = mainNow(w, pane)
		return main, true
	case at.inPlace:
		main, _ = mainSaved(w, pane)
	default:
		main, _ = mainNow(w, pane)
	}
	return main, false
}

// adoptPlan moves the panes split off the panel to target.
type adoptPlan struct {
	target livePane
	fresh  []freshPane
}

// freshPane is a pane split off the panel.
type freshPane struct {
	id  string
	pid int
	dir string // move-pane's -h or -v
	// respawn starts the pane again in the target's folder. planAdopt sets
	// it on each candidate; the caller clears it where a program runs.
	respawn bool
}

// planAdopt tells the panes split off the panel, which is width wide, from
// the main ones, those of saved. ok is false when there is none to move, or
// no main pane to move it to.
func planAdopt(w window, saved layout.Layout, pane string, width int, live []livePane) (plan adoptPlan, ok bool) {
	known := saved.Panes()
	var mains, fresh []livePane
	for _, pn := range live {
		switch {
		case pn.id == pane:
		case slices.Contains(known, pn.id):
			mains = append(mains, pn)
		case pn.left < width:
			fresh = append(fresh, pn) // in the panel's column: split off it
		}
	}
	if len(fresh) == 0 || len(mains) == 0 {
		return adoptPlan{}, false
	}
	plan.target = mains[0]
	for _, want := range []string{w.last, saved.ActivePane()} {
		if i := slices.IndexFunc(mains, func(m livePane) bool { return m.id == want }); want != "" && i >= 0 {
			plan.target = mains[i]
			break
		}
	}
	cwd := plan.target.cwd
	for _, pn := range fresh {
		dir := "-h" // beside the panel: a split side by side
		if pn.left == 0 {
			dir = "-v" // below it, at the same left edge: one above the other
		}
		plan.fresh = append(plan.fresh, freshPane{
			id: pn.id, pid: pn.pid, dir: dir,
			respawn: pn.start == "" && cwd != "" && pn.cwd != cwd && pn.pid > 0,
		})
	}
	return plan, true
}

func (a adoptPlan) args() []string {
	var args []string
	for _, pn := range a.fresh {
		args = append(args, "move-pane", pn.dir, "-l", "50%", "-s", pn.id, "-t", a.target.id, ";")
		if pn.respawn {
			args = append(args, "respawn-pane", "-k", "-t", pn.id, "-c", a.target.cwd, ";")
		}
	}
	return args[:len(args)-1]
}

// even is main with each moved pane and the target the same size.
func (a adoptPlan) even(main layout.Layout) layout.Layout {
	for _, pn := range a.fresh {
		main = main.Even(a.target.id, pn.id)
	}
	return main
}

// adoptFreshAge is how recently a pane's process must have started to be
// treated as a fresh split off the panel (respawned even while its shell's
// startup script runs foreground external commands).
const adoptFreshAge = 2 * time.Second

// isFreshAge reports whether a process that started started seconds after
// boot is at most adoptFreshAge old at uptime.
func isFreshAge(uptime, started float64) bool {
	age := max(0, uptime-started)
	return time.Duration(age*float64(time.Second)) <= adoptFreshAge
}

// pickStepTarget is the window Step goes to from ids[at]; "" when no window
// has the index spec.
func pickStepTarget(ids, indexes []string, at int, spec string) string {
	switch spec {
	case "+":
		return ids[(at+1)%len(ids)]
	case "-":
		return ids[(at+len(ids)-1)%len(ids)]
	}
	if i := slices.Index(indexes, spec); i >= 0 {
		return ids[i]
	}
	return ""
}

// pickWheelTarget is the window n ticks on from ids[at], round the ends;
// "" when that is the same one.
func pickWheelTarget(ids []string, at, n int) string {
	if len(ids) == 0 || n%len(ids) == 0 {
		return ""
	}
	return ids[((at+n)%len(ids)+len(ids))%len(ids)]
}

// followAct is what Follow does with a panel.
type followAct int

const (
	followStay  followAct = iota // the panel and its cursor are where the client is
	followClose                  // its client is gone
	followMove                   // the client is on another window
	followPlace                  // only the cursor is on another window's row
)

// planFollow is what Follow does with p, whose client is c; ok is false
// when the client is gone.
func planFollow(p panel, c client, ok bool) followAct {
	switch {
	case !ok:
		return followClose
	case c.window != p.window:
		return followMove
	case p.went != c.window:
		return followPlace
	}
	return followStay
}

// pickElsewhere is the window a panel goes to when its window from goes: the
// last window of the same session, else another of its windows, else the
// current window of another session. Never the session avoid, nor one skip
// reports. "" when there is none.
func pickElsewhere(rows []windowRow, from, avoid string, skip func(session string) bool) string {
	session := ""
	if i := slices.IndexFunc(rows, func(r windowRow) bool { return r.id == from }); i >= 0 {
		session = rows[i].session
	}
	ok := func(r windowRow) bool { return r.id != from && r.session != avoid && !skip(r.session) }
	for _, want := range []func(windowRow) bool{
		func(r windowRow) bool { return r.session == session && r.last },
		func(r windowRow) bool { return r.session == session },
		func(r windowRow) bool { return r.session != session && r.active },
	} {
		if i := slices.IndexFunc(rows, func(r windowRow) bool { return want(r) && ok(r) }); i >= 0 {
			return rows[i].id
		}
	}
	return ""
}

// evacTarget is what a kill takes, as the panel's rows name it: a session,
// a window or a pane.
type evacTarget struct {
	session           string
	isSession, isPane bool
	window, pane      string // the ids it names; "" for none
}

func parseEvacTarget(target string) evacTarget {
	session, rest, ok := strings.Cut(strings.TrimPrefix(target, "="), ":")
	t := evacTarget{session: session, isSession: ok && rest == ""}
	switch {
	case strings.HasPrefix(target, "%"):
		t.isPane, t.pane = true, target
	case strings.HasPrefix(target, "@"):
		t.window = target
	case ok && rest != "":
		win, pane, hasDot := strings.Cut(rest, ".")
		t.isPane = hasDot || strings.HasPrefix(rest, "%")
		if strings.HasPrefix(win, "@") {
			t.window = win
		}
		if hasDot && strings.HasPrefix(pane, "%") {
			t.pane = pane
		} else if !hasDot && strings.HasPrefix(rest, "%") {
			t.pane = rest
		}
	}
	return t
}

// found reports whether at, what tmux answered for t, has the ids t names: a
// kill of an id that is gone takes no panel.
func (t evacTarget) found(at evacPlace) bool {
	return (t.window == "" || at.window == t.window) && (t.pane == "" || at.pane == t.pane)
}

// planEvacuate is the panels that a kill of t, found at at, would take or
// leave alone in their window, and the session they must not go to, ""
// for none.
func planEvacuate(t evacTarget, at evacPlace, ps []panel) (hit []panel, avoid string) {
	if t.isSession {
		avoid = t.session
		if at.session != "" {
			avoid = at.session
		}
	}
	for _, p := range ps {
		takes := p.window == at.window && (!t.isPane || at.panes == "2")
		if t.isSession {
			takes = p.session == avoid
		}
		if takes {
			hit = append(hit, p)
		}
	}
	return hit, avoid
}

// forget is the commands that drop the sidebar's options of a window.
func forget(w string) []string {
	var args []string
	for _, o := range []string{OptMain, OptSize, OptMark, OptLast} {
		args = append(args, "set-option", "-wu", "-t", w, o, ";")
	}
	return args
}

// markNow is the command that notes the window's panes as the sidebar left
// them.
func markNow(w string) []string {
	return []string{"set-option", "-w", "-F", "-t", w, OptMark, markFormat}
}

// presetStepArgs is the command that applies the preset what (a name, next
// or previous) to window w.
func presetStepArgs(w, what string) []string {
	switch what {
	case "next":
		return []string{"next-layout", "-t", w}
	case "previous":
		return []string{"previous-layout", "-t", w}
	}
	return []string{"select-layout", "-t", w, what}
}

// joinArgs is the command that puts the panel in pane at the left edge of
// the window of the pane first.
func joinArgs(pane, first string, width int, detached bool) []string {
	args := []string{"join-pane"}
	if detached {
		args = append(args, "-d")
	}
	return append(args, "-h", "-b", "-f", "-l", strconv.Itoa(width), "-s", pane, "-t", first)
}

// layOutArgs is the commands that save main as w's main area and lay w out
// from it, with the panel in pane.
func layOutArgs(w window, main layout.Layout, pane string, width int, focus bool) []string {
	return []string{
		"set-option", "-w", "-t", w.id, OptMain, main.String(), ";",
		"set-option", "-w", "-t", w.id, OptSize, sizeStr(w.width, w.height), ";",
		"select-layout", "-t", w.id, craft(main, w.width, w.height, pane, width, focus).String(),
	}
}

// movedSize is the size window to has once c shows it, status rows of c
// taken by the status line; the window's own when c's is not known.
func movedSize(c client, to window, status int) (w, h int) {
	w, h = c.width, c.height-status
	if w < 3 || h < 1 {
		return to.width, to.height
	}
	return w, h
}

// moving is a panel's move from one window to another.
type moving struct {
	client    client
	panel     panel
	from, to  window
	toMain    layout.Layout // to's main area
	first     string        // to's first pane
	w, h      int           // the size to is laid out for
	width     int           // the panel's
	take      bool          // the client goes along
	labelsOff []string      // Sidebar.labelsOff of to
	labels    []string      // Sidebar.labels of from
}

func buildMoveArgs(m moving) []string {
	pane, to := m.panel.pane, m.to.id
	// Without -d, join-pane gives the panel its focus and also makes the
	// window its session's current one. With take the client goes there
	// anyway. Without, a follow that read the client's window just before
	// the client's next switch would take it back: select-pane gives the
	// focus, and no window.
	args := slices.Concat(m.labelsOff, joinArgs(pane, m.first, m.width, !m.panel.active || !m.take), []string{";"})
	if m.panel.active && !m.take {
		args = append(args, "select-pane", "-t", pane, ";")
	}
	if fromMain, ok := mainSaved(m.from, pane); ok {
		args = append(args, forget(m.from.id)...)
		args = append(args, m.labels...)
		args = append(args, "select-layout", "-t", m.from.id, fromMain.Scale(m.from.width, m.from.height).String(), ";")
	}
	if m.take {
		args = append(args, "switch-client", "-c", m.client.name, "-t", to, ";")
	}
	args = append(args,
		"set-option", "-w", "-t", to, OptMain, m.toMain.String(), ";",
		"set-option", "-w", "-t", to, OptSize, sizeStr(m.w, m.h), ";",
		"set-option", "-w", "-t", to, OptLast, m.to.active, ";",
		"select-layout", "-t", to, craft(m.toMain, m.w, m.h, pane, m.width, m.panel.active).String(), ";")
	return append(args, markNow(to)...) // in the list: the hooks run after it
}

// closing is the close of the panel in pane.
type closing struct {
	w      window
	pane   string
	last   bool     // no other panel is open: the hooks stop
	labels []string // Sidebar.labels of w
	focus  string   // the pane that gets the focus; "" for none
}

func buildCloseArgs(c closing) []string {
	var args []string
	if c.last {
		args = append(args, "set-option", "-gu", OptOpen, ";")
	}
	args = append(args, forget(c.w.id)...)
	args = append(args, "kill-pane", "-t", c.pane)
	if main, ok := mainSaved(c.w, c.pane); ok {
		args = append(args, ";")
		args = append(args, c.labels...)
		args = append(args, "select-layout", "-t", c.w.id, main.Scale(c.w.width, c.w.height).String())
	}
	if c.focus != "" {
		args = append(args, ";", "select-pane", "-t", c.focus)
	}
	return args
}
