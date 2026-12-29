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
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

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
	Trace   func(format string, args ...any)
	isFresh func(pid int) bool // nil uses isFreshPane("/proc", pid)
}

func (s *Sidebar) tracef(format string, args ...any) {
	if s.Trace != nil {
		s.Trace(format, args...)
	}
}

func (s *Sidebar) widthIn(w int) int {
	return panelWidth(s.Width, w)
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

func (s *Sidebar) panels(ctx context.Context) ([]panel, error) {
	out, err := s.Tmux.Output(ctx, "list-panes", "-a", "-F", panelsFormat)
	if err != nil {
		return nil, err
	}
	return parsePanels(out), nil
}

func (s *Sidebar) clients(ctx context.Context) (map[string]client, error) {
	out, err := s.Tmux.Output(ctx, "list-clients", "-F", clientsFormat)
	if err != nil {
		return nil, err
	}
	return parseClients(out), nil
}

func (s *Sidebar) window(ctx context.Context, target string) (window, error) {
	out, err := s.Tmux.Output(ctx, "display-message", "-p", "-t", target, windowFormat)
	if err != nil {
		return window{}, err
	}
	return parseWindow(out), nil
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

// statusLines is how many rows the status line takes from a client of
// session: the session's own status, else the global one (-A).
func (s *Sidebar) statusLines(ctx context.Context, session string) int {
	v, err := s.Tmux.Output(ctx, "show-options", "-Av", "-t", "="+session+":", "status")
	if err != nil {
		return 1
	}
	return parseStatusLines(v)
}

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
			return s.close(ctx, p, "")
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
	return s.open(ctx, clientName, c.pane, len(ps) == 0)
}

func (s *Sidebar) open(ctx context.Context, clientName, origin string, firstPanel bool) error {
	if s.Command == nil {
		return errors.New("sidebar: no panel command")
	}
	w, err := s.window(ctx, origin)
	if err != nil {
		return err
	}
	if other, err := s.panelIn(ctx, w.id, ""); err != nil || other != "" {
		if other != "" {
			s.tracef("open: client %s on %s, which has the panel %s", clientName, w.id, other)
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
	mainLayout := main.String()
	args := []string{
		"select-pane", "-t", pane, "-T", "panel", ";",
		"set-option", "-w", "-t", w.id, OptMain, mainLayout, ";",
		"set-option", "-w", "-t", w.id, OptSize, sizeStr(w.width, w.height), ";",
		"set-option", "-w", "-t", w.id, OptLast, origin, ";",
		"set-option", "-g", OptOpen, "1", ";",
	}
	colours := theme.Read(ctx, s.Tmux)
	args = append(args,
		"set-option", "-p", "-t", pane, "window-style", "bg="+colours.Base+",fg="+colours.Subtext0, ";",
		"set-option", "-p", "-t", pane, "window-active-style", "bg="+colours.Base+",fg="+colours.Text, ";",
		"select-layout", "-t", w.id, craft(main, w.width, w.height, pane, width, true).String())
	if _, err := s.Tmux.Run(ctx, args...); err != nil {
		s.rollbackOpen(ctx, pane, w.id, origin, mainLayout, firstPanel)
		return err
	}
	if err := s.setMark(ctx, w.id); err != nil {
		s.rollbackOpen(ctx, pane, w.id, origin, mainLayout, firstPanel)
		return err
	}
	return nil
}

// rollbackOpen undoes the split and any window or global state left by a
// failed open. kill-pane runs separately so an already-exited pane does not
// stop the window cleanup.
func (s *Sidebar) rollbackOpen(ctx context.Context, pane, wid, origin, mainLayout string, firstPanel bool) {
	rctx := context.WithoutCancel(ctx)
	_, _ = s.Tmux.Run(rctx, "kill-pane", "-t", pane)
	var undo []string
	if firstPanel {
		undo = append(undo, "set-option", "-gu", OptOpen, ";")
	}
	undo = append(undo, forget(wid)...)
	undo = append(undo, s.labels(wid)...)
	undo = append(undo, "select-layout", "-t", wid, mainLayout)
	if origin != "" {
		undo = append(undo, ";", "select-pane", "-t", origin)
	}
	_, _ = s.Tmux.Run(rctx, undo...)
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
	return landingPane(w, pane), nil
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
			return s.close(ctx, p, focus)
		}
	}
	return nil
}

// close kills the panel and lays its window out from the main area, then
// gives focus the focus, unless it is "". The hooks stop with the last
// panel.
func (s *Sidebar) close(ctx context.Context, p panel, focus string) error {
	w, err := s.window(ctx, p.window)
	if err != nil {
		return err
	}
	// Read now: the caller's pass can have closed others since its read.
	// p itself can have exited meanwhile, so only the others count.
	open, err := s.panels(ctx)
	if err != nil {
		return err
	}
	_, err = s.Tmux.Run(ctx, buildCloseArgs(closing{
		w:      w,
		pane:   p.pane,
		last:   !slices.ContainsFunc(open, func(o panel) bool { return o.pane != p.pane }),
		labels: s.labels(w.id),
		focus:  focus,
	})...)
	return err
}

// Go shows target (a window or a pane) on the client. The client's panel
// moves there first, in the same command list, so tmux draws once. With
// a panel the client goes to target's window and the focus stays where
// it was; without one, to target itself.
func (s *Sidebar) Go(ctx context.Context, clientName, target string) error {
	_, err := s.goTo(ctx, clientName, target, false, "go", nil)
	return err
}

// GoFocus is Go for the panel's cursor on target's row: a go to the
// window the panel went to or placed its cursor in last does nothing, and
// moved is false.
func (s *Sidebar) GoFocus(ctx context.Context, clientName, target string) (moved bool, err error) {
	return s.goTo(ctx, clientName, target, true, "go to the cursor's row", nil)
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
	moved, err = s.goLocked(ctx, clientName, at, false, ps, "go to the row in .want", nil)
	return target, moved, err
}

func (s *Sidebar) goTo(ctx context.Context, clientName, target string, once bool, why string, went func(pane, window string)) (moved bool, err error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	return s.goLocked(ctx, clientName, target, once, nil, why, went)
}

// goLocked is goTo under the lock, with the panels read already (nil:
// not yet). why goes to the trace.
func (s *Sidebar) goLocked(ctx context.Context, clientName, target string, once bool, ps []panel, why string, went func(pane, window string)) (moved bool, err error) {
	if ps == nil {
		if ps, err = s.panels(ctx); err != nil {
			return false, err
		}
	}
	cs, err := s.clients(ctx)
	if err != nil {
		return false, err
	}
	return s.goFrom(ctx, clientName, target, once, ps, cs, why, went)
}

// goFrom is goLocked with the panels and the clients read.
func (s *Sidebar) goFrom(ctx context.Context, clientName, target string, once bool, ps []panel, cs map[string]client, why string, went func(pane, window string)) (moved bool, err error) {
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
			closed, err := s.moveTo(ctx, c, p, to, true, why+" "+target, went)
			if err != nil || closed {
				return true, err
			}
			_, err = s.Tmux.Run(ctx, "set-option", "-p", "-t", p.pane, OptWent, to.id)
			return true, err
		}
	}
	s.tracef("%s: client %q to %s, no panel", why, clientName, target)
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
	return s.moveTo(ctx, c, p, to, take, why, nil)
}

// moveTo is move, to the window read already. why goes to the trace. A
// panel whose way is barred by another panel closes: closed is true.
func (s *Sidebar) moveTo(ctx context.Context, c client, p panel, to window, take bool, why string, went func(pane, window string)) (closed bool, err error) {
	if to.id != p.window {
		other, err := s.panelIn(ctx, to.id, p.pane)
		if err != nil {
			return false, err
		}
		if other != "" {
			s.tracef("%s: panel %s closes, %s has the panel %s; client %s → %s", why, p.pane, to.id, other, c.name, to.id)
			if err := s.close(ctx, p, ""); err != nil {
				return false, err
			}
			if take {
				_, err = s.Tmux.Run(ctx, "switch-client", "-c", c.name, "-t", to.id)
			}
			return true, err
		}
	}
	if take {
		s.tracef("%s: client %s %s → %s, panel %s %s → %s", why, c.name, c.window, to.id, p.pane, p.window, to.id)
	} else if to.id != p.window {
		s.tracef("%s: panel %s %s → %s, client %s stays on %s", why, p.pane, p.window, to.id, c.name, c.window)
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
	session := c.session // a follow: the client is there
	if take {
		session = to.session
	}
	w, h := movedSize(c, to, s.statusLines(ctx, session))
	args := buildMoveArgs(moving{
		client:    c,
		panel:     p,
		from:      from,
		to:        to,
		toMain:    toMain,
		first:     first,
		w:         w,
		h:         h,
		width:     s.widthIn(w),
		take:      take,
		labelsOff: s.labelsOff(to.id),
		labels:    s.labels(from.id),
	})
	if _, err := s.Tmux.Run(ctx, args...); err != nil {
		return false, err
	}
	if went != nil {
		went(p.pane, to.id)
	}
	// Again: a window shown for the first time gets the client's size after
	// the list.
	return false, s.setMark(ctx, to.id)
}

// windowsBeside are the ids and the indexes of the windows of c's session,
// and which of them c is on.
func (s *Sidebar) windowsBeside(ctx context.Context, c client) (ids, indexes []string, at int, err error) {
	out, err := s.Tmux.Output(ctx, "list-windows", "-t", c.window, "-F", windowsBesideFormat)
	if err != nil {
		return nil, nil, 0, err
	}
	ids, indexes, at = parseWindowsBeside(out, c.window)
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
	target := pickStepTarget(ids, indexes, at, spec)
	if target == "" {
		_, err := s.Tmux.Run(ctx, "display-message", "-c", clientName, "no window "+spec)
		return err
	}
	_, err = s.goTo(ctx, clientName, target, false, "step "+spec, went)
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
	for _, p := range ps {
		c, ok := cs[p.client]
		// Each switch runs this, whoever made it: the trace's timeline.
		s.tracef("follow: client %q on %s, panel %s in %s", p.client, c.window, p.pane, p.window)
		switch planFollow(p, c, ok) {
		case followStay:
		case followClose:
			errs = append(errs, s.close(ctx, p, ""))
		case followMove:
			// The client is there: a switch to a window read before
			// its next switch would take it back.
			closed, err := s.move(ctx, c, p, c.window, false, "follow")
			if err == nil && !closed {
				_, err = s.Tmux.Run(ctx, "set-option", "-p", "-t", p.pane, OptWent, c.window)
				place = append(place, p.client)
			}
			errs = append(errs, err)
		case followPlace:
			place = append(place, p.client)
		}
	}
	return place, errors.Join(errs...)
}

func (s *Sidebar) elsewhere(ctx context.Context, from, avoid string) (string, error) {
	out, err := s.Tmux.Output(ctx, "list-windows", "-a", "-F", windowRowsFormat)
	if err != nil {
		return "", err
	}
	return pickElsewhere(parseWindowRows(out), from, avoid, s.skip), nil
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
	out, err := s.Tmux.Output(ctx, "display-message", "-p", "-t", target, evacPlaceFormat)
	if err != nil {
		return err
	}
	t, at := parseEvacTarget(target), parseEvacPlace(out)
	if !t.found(at) {
		return nil
	}
	ps, err := s.panels(ctx)
	if err != nil {
		return err
	}
	cs, err := s.clients(ctx)
	if err != nil {
		return err
	}
	var errs []error
	hit, avoid := planEvacuate(t, at, ps)
	for _, p := range hit {
		c, ok := cs[p.client]
		to := ""
		if ok {
			if to, err = s.elsewhere(ctx, p.window, avoid); err != nil {
				return err
			}
		}
		if to == "" {
			errs = append(errs, s.close(ctx, p, ""))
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
	out, err := s.Tmux.Output(ctx, "list-panes", "-a", "-F", panelSocketsFormat)
	if err != nil {
		return err
	}
	var errs []error
	for _, ps := range parsePanelSockets(out) {
		errs = append(errs, send(ctx, ps.client, ps.socket))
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
