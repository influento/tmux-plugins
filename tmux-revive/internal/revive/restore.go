package revive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
)

// Report is what a restore did.
type Report struct {
	From     snapshot.Entry
	Sessions []string // the sessions created
	Windows  int      // the windows created, in new sessions or not
	Panes    int
	Typed    int      // commands typed into restored shells
	NotTyped []string // where a command could not be typed: session:window.pane
	// Target is the session a client attached to last before the snapshot,
	// when the server has it; attach lands there.
	Target string
}

// Restore adds back what the running server lacks from snap: every
// session it does not have, and every window (by @revive_id) that is in
// none of its sessions. It starts the server when none runs. Windows the
// server has are left as they are.
//
// It then types each restored pane's command, @revive_cmd or a program,
// into the pane's shell, once the shell is ready, exactly once. Saves wait
// until it is done, so the first snapshot after it sees the programs it
// started.
//
// Attach's restore does not wait for the typing when TypeLater is set: a
// shell can take typeTimeout to start, and the terminal has nothing to
// show until attach returns. The typing then runs in another process,
// which holds the save lock in its place.
func (r *Reviver) Restore(ctx context.Context, snap *snapshot.Snapshot, from snapshot.Entry) (Report, error) {
	return r.restore(ctx, snap, from, false)
}

// errReadyCheck wraps an error from reading @revive_ready under the save lock.
var errReadyCheck = errors.New("check ready")

// restore is Restore; forAttach it restores nothing on a server found
// ready under the save lock, where another restore came first; and it
// leaves the typing to TypeLater, when that takes it.
func (r *Reviver) restore(ctx context.Context, snap *snapshot.Snapshot, from snapshot.Entry, forAttach bool) (Report, error) {
	rep, ran, handed, err := r.restoreUnderLock(ctx, snap, from, forAttach)
	if !ran || handed {
		return rep, err
	}
	r.logRestore(rep, err)
	if len(rep.Sessions) > 0 || rep.Windows > 0 {
		err = errors.Join(err, r.saveRestored(ctx))
	}
	return rep, err
}

// restoreUnderLock runs the save-locked part of restore so the lock is
// released before saveRestored acquires it again. It reports whether it ran
// and whether TypeLater took the typing.
func (r *Reviver) restoreUnderLock(ctx context.Context, snap *snapshot.Snapshot, from snapshot.Entry, forAttach bool) (Report, bool, bool, error) {
	save, err := lockfile.LockFile(ctx, r.lockPath("save"))
	if err != nil {
		if from.Path != "" {
			if perr := r.Store.Protect(from.Path); perr != nil {
				r.logf("protect snapshot %s: %v", filepath.Base(from.Path), perr)
			}
		}
		return Report{From: from}, true, false, err
	}
	// A process that TypeLater started holds the lock on.
	defer func() { _ = save.Close() }()
	if forAttach {
		ok, err := r.ready(ctx)
		if err != nil {
			return Report{From: from}, false, false, fmt.Errorf("%w: %w", errReadyCheck, err)
		}
		if ok {
			return Report{From: from}, false, false, nil
		}
	}
	rep, todo, err := r.restoreLocked(ctx, snap)
	rep.From = from
	later := forAttach && r.TypeLater != nil && len(todo.Tasks) > 0
	if !later {
		rep.Typed, rep.NotTyped = r.typeAll(ctx, todo)
	}
	// What the server now holds is its state, even after a failure.
	if cerr := r.keepClients(ctx, snap); cerr != nil && !errors.Is(cerr, errNoServer) {
		err = errors.Join(err, cerr)
	}
	rerr := r.MarkReady(ctx)
	if errors.Is(rerr, errNoServer) {
		// The server is gone (e.g. a dying server exited during restore);
		// nothing was restored onto a live server. An empty snapshot has
		// nothing to start a server for.
		if snap.Panes() > 0 {
			err = errors.Join(err, rerr)
		}
		return rep, false, false, err
	}
	if rerr != nil {
		err = errors.Join(err, rerr)
	}
	if from.Path != "" {
		if err != nil {
			if perr := r.Store.Protect(from.Path); perr != nil {
				r.logf("protect snapshot %s: %v", filepath.Base(from.Path), perr)
			}
		} else if perr := r.Store.Unprotect(from.Path); perr != nil {
			r.logf("unprotect snapshot %s: %v", filepath.Base(from.Path), perr)
		}
	}
	handed := false
	if later {
		// The server is ready, so the terminals behind this one attach
		// too; the lock goes along, so no save comes before the typing.
		if herr := r.handOff(save, rep, todo, err); herr == nil {
			handed = true
		} else {
			r.logf("restore: typing here, as no other process took it: %v", herr)
			rep.Typed, rep.NotTyped = r.typeAll(ctx, todo)
		}
	}
	return rep, true, handed, err
}

// saveRestored is the save after a restore. Typing may have used up ctx;
// the save still runs.
func (r *Reviver) saveRestored(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), afterRestore)
	defer cancel()
	_, err := r.Save(ctx, 0)
	return err
}

// keepClients keeps snap's clients on the server, for the terminals that
// attach after the restore: the save right after it has no clients yet.
func (r *Reviver) keepClients(ctx context.Context, snap *snapshot.Snapshot) error {
	b, err := json.Marshal(snap.Clients)
	if err != nil {
		return err
	}
	_, err = r.Tmux.Run(context.WithoutCancel(ctx), "set-option", "-g", OptClients, string(b))
	return noServer(err)
}

// keptSession is the session that the client on tty had in the snapshot
// the server was restored from; "" when none.
func (r *Reviver) keptSession(ctx context.Context, tty string) string {
	v, err := r.option(ctx, OptClients, "")
	if err != nil || v == "" {
		return ""
	}
	var clients []snapshot.Client
	if err := json.Unmarshal([]byte(v), &clients); err != nil {
		return ""
	}
	for _, c := range clients {
		if c.TTY == tty {
			return c.Session
		}
	}
	return ""
}

func (r *Reviver) logRestore(rep Report, err error) {
	from := "-"
	if rep.From.Path != "" {
		from = rep.From.Time.Format(time.RFC3339)
	}
	msg := fmt.Sprintf("restore from=%s sessions=%d windows=%d panes=%d typed=%d not_typed=%d",
		from, len(rep.Sessions), rep.Windows, rep.Panes, rep.Typed, len(rep.NotTyped))
	if len(rep.NotTyped) > 0 {
		msg += " at=" + strings.Join(rep.NotTyped, ",")
	}
	if err != nil {
		msg += fmt.Sprintf(" error=%q", err.Error())
	}
	r.logf("%s", msg)
}

// Summary describes the report in a few lines.
func (rep Report) Summary() string {
	var b strings.Builder
	if len(rep.Sessions) == 0 && rep.Windows == 0 {
		b.WriteString("nothing to restore: the server has every saved window\n")
		return b.String()
	}
	when := ""
	if rep.From.Path != "" {
		when = " of " + rep.From.Time.Local().Format("2006-01-02 15:04:05")
	}
	fmt.Fprintf(&b, "restored the snapshot%s: %d windows, %d panes\n", when, rep.Windows, rep.Panes)
	if len(rep.Sessions) > 0 {
		fmt.Fprintf(&b, "new sessions: %s\n", strings.Join(rep.Sessions, ", "))
	}
	if rep.Typed > 0 {
		fmt.Fprintf(&b, "commands typed: %d\n", rep.Typed)
	}
	if len(rep.NotTyped) > 0 {
		fmt.Fprintf(&b, "not typed (the log says why): %s\n", strings.Join(rep.NotTyped, ", "))
	}
	return b.String()
}

// liveState is what the running server has, by session name and window
// and pane id.
type liveState struct {
	sessions map[string]map[int]bool // window indexes in use, per session
	ids      map[string]bool         // @revive_id of every window
	panes    map[string]bool         // @revive_pane of every pane
}

func (r *Reviver) readLive(ctx context.Context) (liveState, error) {
	l := liveState{sessions: map[string]map[int]bool{}, ids: map[string]bool{}, panes: map[string]bool{}}
	out, err := r.Tmux.Output(ctx, "list-panes", "-a", "-F",
		"#{session_name}"+sep+"#{window_index}"+sep+"#{"+OptWindowID+"}"+sep+"#{"+OptPaneID+"}")
	if err := noServer(err); errors.Is(err, errNoServer) {
		return l, nil
	} else if err != nil {
		return l, err
	}
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Split(line, sep)
		if len(f) != 4 {
			continue
		}
		if l.sessions[f[0]] == nil {
			l.sessions[f[0]] = map[int]bool{}
		}
		l.sessions[f[0]][atoi(f[1])] = true
		if f[2] != "" {
			l.ids[f[2]] = true
		}
		if f[3] != "" {
			l.panes[f[3]] = true
		}
	}
	return l, nil
}

// restoreWindow is one window restore creates.
type restoreWindow struct {
	session string
	first   bool // the first window of a new session: new-session makes it
	w       snapshot.Window
	// panes are the tmux pane ids, one per saved pane in its order; "" for
	// a pane that could not be made. The window exists when panes[0] does.
	panes []string
	// painting[i] is true when pane i was started with tmux-revive paint.
	painting []bool
}

// creation is a command that makes one pane, the first of a new session
// or window or a split, and the pane's place.
type creation struct {
	cmd  []string
	rw   *restoreWindow
	pane int    // the pane's place in rw.panes
	rest string // what tmux printed after the pane's id
}

// typeTask is a command to type into a restored pane. Its fields are
// exported for the hand-over to the process that types (unfinished).
type typeTask struct {
	Pane  string // the tmux pane id
	Label string // session:window.pane, for the report
	Text  string
}

// typing is what a restore types once its layout exists.
type typing struct {
	Tasks []typeTask
	Shell string // the default-shell
}

// missing are the windows of snap that the server lacks, in saved order:
// those with panes whose id no live window has. It notes their panes' ids
// in l.panes.
func (l liveState) missing(snap *snapshot.Snapshot) []*restoreWindow {
	var wins []*restoreWindow
	for _, sess := range snap.Sessions {
		_, exists := l.sessions[sess.Name]
		first := !exists
		for _, w := range sess.Windows {
			if len(w.Panes) == 0 || (w.ID != "" && l.ids[w.ID]) {
				continue
			}
			// A live pane may hold a saved pane's id: it moved to another
			// window since. The restored copy gets a new id at the next save,
			// and no scrollback, so that no two panes write one file.
			w.Panes = slices.Clone(w.Panes)
			for i := range w.Panes {
				if id := w.Panes[i].ID; l.panes[id] {
					w.Panes[i].ID = ""
				} else if id != "" {
					l.panes[id] = true
				}
			}
			wins = append(wins, &restoreWindow{
				session:  sess.Name,
				first:    first,
				w:        w,
				panes:    make([]string, len(w.Panes)),
				painting: make([]bool, len(w.Panes)),
			})
			first = false
		}
	}
	return wins
}

// restoreLocked makes the layout, and returns what is left to type; the
// caller holds the save lock.
func (r *Reviver) restoreLocked(ctx context.Context, snap *snapshot.Snapshot) (Report, typing, error) {
	var rep Report
	live, err := r.readLive(ctx)
	if err != nil {
		return rep, typing{}, err
	}
	wins := live.missing(snap)
	if len(wins) == 0 {
		rep.Target = r.target(ctx, snap)
		return rep, typing{}, nil
	}
	// Each step makes what the next one needs: the sessions hold the other
	// windows, and a window's first pane is the one its other panes split.
	sessions, sessErr := r.createSessions(ctx, wins, live)
	rep.Sessions = sessions
	winErr := r.createWindows(ctx, wins, live)
	paneErr := r.splitPanes(ctx, wins)
	return r.finish(ctx, snap, wins, rep, errors.Join(sessErr, winErr, paneErr))
}

// createSessions makes the new sessions, each with its first window, and
// returns the names of those tmux made. They come first: the first one
// starts the server when none runs, and tmux.conf is loaded before the
// rest. It notes in live the index tmux gave each first window.
func (r *Reviver) createSessions(ctx context.Context, wins []*restoreWindow, live liveState) ([]string, error) {
	var cs []creation
	for _, rw := range wins {
		if !rw.first {
			continue
		}
		p := rw.w.Panes[0]
		cmd := []string{
			"new-session", "-d", "-s", escapeFormat(rw.session),
			"-x", strconv.Itoa(max(rw.w.Width, 10)), "-y", strconv.Itoa(max(rw.w.Height, 5)),
		}
		cmd = append(cmd, r.paneArgs(rw.w, p, true)...)
		cmd = append(cmd, "-P", "-F", "#{pane_id} #{window_index}")
		pcmd := r.paneCommand(p)
		rw.painting[0] = pcmd != ""
		cs = append(cs, creation{cmd: appendCommand(cmd, pcmd), rw: rw})
	}
	err := r.createPanes(ctx, "create sessions", cs)
	var made []string
	for _, c := range cs {
		if c.rw.panes[0] == "" {
			continue
		}
		made = append(made, c.rw.session)
		if live.sessions[c.rw.session] == nil {
			live.sessions[c.rw.session] = map[int]bool{}
		}
		live.sessions[c.rw.session][atoi(c.rest)] = true
	}
	return made, err
}

// createWindows makes the other windows, each at its saved index when that
// is free, in the sessions that exist. Windows whose saved index is taken
// run last, without an index, so tmux does not place one at a later
// window's free saved index.
func (r *Reviver) createWindows(ctx context.Context, wins []*restoreWindow, live liveState) error {
	var indexed, unindexed []creation
	for _, rw := range wins {
		used, ok := live.sessions[rw.session]
		if rw.first || !ok {
			continue
		}
		target := "=" + rw.session + ":"
		free := !used[rw.w.Index]
		if free {
			target += strconv.Itoa(rw.w.Index)
			used[rw.w.Index] = true
		}
		p := rw.w.Panes[0]
		cmd := []string{"new-window", "-d", "-t", target}
		cmd = append(cmd, r.paneArgs(rw.w, p, true)...)
		cmd = append(cmd, "-P", "-F", "#{pane_id}")
		pcmd := r.paneCommand(p)
		rw.painting[0] = pcmd != ""
		c := creation{cmd: appendCommand(cmd, pcmd), rw: rw}
		if free {
			indexed = append(indexed, c)
		} else {
			unindexed = append(unindexed, c)
		}
	}
	return r.createPanes(ctx, "create windows", append(indexed, unindexed...))
}

// splitPanes makes the other panes of the windows that exist. Each split
// goes right after the window's first pane, so splitting in reverse order
// leaves the panes in saved order, which is the order select-layout gives
// them their cells. A tiled layout after each split keeps every pane big
// enough to split.
func (r *Reviver) splitPanes(ctx context.Context, wins []*restoreWindow) error {
	var cs []creation
	for _, rw := range wins {
		first := rw.panes[0]
		if first == "" {
			continue
		}
		for k := len(rw.w.Panes) - 1; k >= 1; k-- {
			p := rw.w.Panes[k]
			cmd := []string{"split-window", "-d", "-t", first}
			cmd = append(cmd, r.paneArgs(rw.w, p, false)...)
			cmd = append(cmd, "-P", "-F", "#{pane_id}")
			pcmd := r.paneCommand(p)
			rw.painting[k] = pcmd != ""
			cmd = appendCommand(cmd, pcmd)
			cmd = append(cmd, ";", "select-layout", "-t", first, "tiled")
			cs = append(cs, creation{cmd: cmd, rw: rw, pane: k})
		}
	}
	return r.createPanes(ctx, "split panes", cs)
}

// createPanes runs the creations' commands, as create does, and gives each
// pane tmux made its place in its window. An error says what failed.
func (r *Reviver) createPanes(ctx context.Context, what string, cs []creation) error {
	cmds := make([][]string, len(cs))
	for i, c := range cs {
		cmds[i] = c.cmd
	}
	lines, err := r.create(ctx, cmds)
	for i, line := range lines {
		c := &cs[i]
		c.rw.panes[c.pane], c.rest, _ = strings.Cut(line, " ")
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// create runs commands that each make one window or pane and print one
// line, and returns each command's line: "" for one that failed. tmux
// stops a command line at its first failing command, so after a failure
// the next command runs on its own, which tells whether it fails, and the
// rest go on in a new batch: one command tmux refuses costs only itself.
// A command may bring others after it (a layout); its line still counts.
func (r *Reviver) create(ctx context.Context, cmds [][]string) ([]string, error) {
	lines := make([]string, 0, len(cmds))
	var errs []error
	for len(lines) < len(cmds) {
		rest := cmds[len(lines):]
		var args []string
		for _, c := range rest {
			args = append(append(args, c...), ";")
		}
		out, batchErr := r.Tmux.RunAll(ctx, args...)
		got := outLines(out)
		lines = append(lines, got[:min(len(got), len(rest))]...)
		if batchErr == nil || len(lines) == len(cmds) {
			if batchErr != nil {
				errs = append(errs, batchErr)
			}
			break
		}
		if !refused(batchErr) {
			// A timeout, or a server gone: tmux may still be running the
			// batch, so nothing in it runs again.
			errs = append(errs, batchErr)
			break
		}
		out, err := r.Tmux.Run(ctx, cmds[len(lines)]...)
		line := ""
		if single := outLines(out); len(single) > 0 {
			line = single[0]
		}
		if err != nil {
			if len(got) > 0 && !sameRefusal(batchErr, err) {
				errs = append(errs, batchErr)
			}
			errs = append(errs, err)
			if !refused(err) {
				lines = append(lines, line)
				break
			}
		} else if len(got) > 0 {
			// The next command succeeded on its own, so batchErr came from
			// a trailing command (such as select-layout) after the last
			// printed pane id.
			errs = append(errs, batchErr)
		}
		lines = append(lines, line)
	}
	for len(lines) < len(cmds) {
		lines = append(lines, "")
	}
	return lines, errors.Join(errs...)
}

// sameRefusal reports whether two tmux errors carry the same refusal message.
func sameRefusal(a, b error) bool {
	ta, oka := errors.AsType[*tmux.Error](a)
	tb, okb := errors.AsType[*tmux.Error](b)
	if !oka || !okb {
		return false
	}
	sa, sb := strings.TrimSpace(ta.Stderr), strings.TrimSpace(tb.Stderr)
	return sa != "" && sa == sb
}

// refused reports whether tmux ran and refused a command; not a timeout,
// and not a server that is gone.
func refused(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(noServer(err), errNoServer) {
		return false
	}
	var exit interface{ ExitCode() int }
	return errors.As(err, &exit)
}

// finish lays out, marks and selects what was created, and fills in the
// report but for the typing, which it returns. createErr is a failure
// while creating, which still leaves what exists to finish.
func (r *Reviver) finish(ctx context.Context, snap *snapshot.Snapshot, wins []*restoreWindow, rep Report, createErr error) (Report, typing, error) {
	var args, zoom []string
	var tasks []typeTask
	newSession := map[string]bool{}
	for _, name := range rep.Sessions {
		newSession[name] = true
	}
	for _, rw := range wins {
		first := rw.panes[0]
		if first == "" {
			continue
		}
		made := 0
		for _, id := range rw.panes {
			if id != "" {
				made++
			}
		}
		rep.Windows++
		rep.Panes += made
		if made == len(rw.w.Panes) && rw.w.Layout != "" {
			args = append(args, "select-layout", "-t", first, rw.w.Layout, ";")
		}
		auto := "off"
		if rw.w.AutoRename {
			auto = "on"
		}
		args = append(args,
			"set-option", "-w", "-t", first, OptWindowID, rw.w.ID, ";",
			"set-option", "-w", "-t", first, "automatic-rename", auto, ";")
		active := first
		for i, id := range rw.panes {
			if id == "" {
				continue
			}
			p := rw.w.Panes[i]
			if rw.painting[i] {
				// Set before @revive_pane (which wakes paint) and with -qo so
				// a paint that already timed out and set 0 is not overwritten.
				args = append(args, "set-option", "-pqo", "-t", id, OptPainting, "1", ";")
			}
			if p.ID != "" {
				args = append(args, "set-option", "-p", "-t", id, OptPaneID, p.ID, ";")
			}
			if p.Command != "" {
				// Kept until the command runs and its program replaces it, so
				// a restore cut short tries again next time.
				args = append(args, "set-option", "-p", "-t", id, OptCommand, p.Command, ";")
			}
			if p.Active {
				active = id
			}
			text := p.Command
			if text == "" && len(p.Program) > 0 {
				text = shell.Join(p.Program)
			}
			if text != "" {
				label := fmt.Sprintf("%s:%d.%d", rw.session, rw.w.Index, p.Index)
				tasks = append(tasks, typeTask{Pane: id, Label: label, Text: text})
			}
		}
		args = append(args, "select-pane", "-t", active, ";")
		if rw.w.Zoomed && made > 1 {
			zoom = append(zoom, active)
		}
		if rw.w.Active && newSession[rw.session] {
			args = append(args, "select-window", "-t", first, ";")
		}
	}
	errs := []error{createErr}
	errs = append(errs, r.runEach(ctx, args))
	errs = append(errs, r.zoomPanes(ctx, zoom))
	shellPath, _ := r.option(ctx, "default-shell", "")
	rep.Target = r.target(ctx, snap)
	return rep, typing{Tasks: tasks, Shell: shellPath}, errors.Join(errs...)
}

// zoomPanes zooms each pane on its own, so one failure costs only that
// window. resize-pane -Z toggles zoom and cannot be retried via runEach.
func (r *Reviver) zoomPanes(ctx context.Context, panes []string) error {
	var errs []error
	for _, pane := range panes {
		if _, err := r.Tmux.Run(ctx, "resize-pane", "-Z", "-t", pane); err != nil {
			errs = append(errs, err)
			if !refused(err) {
				break
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("zoom: %w", err)
	}
	return nil
}

// target is the session a client used last in snap, when the server has
// it and attach may land there.
func (r *Reviver) target(ctx context.Context, snap *snapshot.Snapshot) string {
	skip := r.skipper(ctx)
	name := snap.LastUsed(func(s string) bool { return !skip(s) })
	if name == "" {
		return ""
	}
	if _, err := r.Tmux.Run(ctx, "has-session", "-t", "="+name); err != nil {
		return ""
	}
	return name
}

// runEach runs commands that are safe to run twice, in batches; when a
// batch fails, it runs that batch's commands one by one, so that one bad
// command (a layout tmux refuses) costs only itself.
func (r *Reviver) runEach(ctx context.Context, args []string) error {
	var errs []error
	for _, batch := range tmux.Batches(args) {
		if _, err := r.Tmux.Run(ctx, batch...); err == nil {
			continue
		}
		for _, cmd := range tmux.Commands(batch) {
			if _, err := r.Tmux.Run(ctx, cmd...); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// paneArgs are a new window's or pane's name and folder. tmux expands
// formats in both, so a # in them is doubled.
func (r *Reviver) paneArgs(w snapshot.Window, p snapshot.Pane, window bool) []string {
	var args []string
	if window && !w.AutoRename && w.Name != "" {
		args = append(args, "-n", escapeFormat(w.Name))
	}
	if p.Cwd != "" {
		args = append(args, "-c", escapeFormat(p.Cwd))
	}
	return args
}

// paneCommand is what a restored pane runs instead of the default shell:
// tmux-revive paint, which prints the pane's saved scrollback and then
// becomes the shell. "" when the pane has no scrollback saved.
func (r *Reviver) paneCommand(p snapshot.Pane) string {
	if r.Self == "" || p.ID == "" {
		return ""
	}
	path, err := r.Store.ScrollbackPath(p.ID)
	if err != nil {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return "exec " + shell.Quote(r.Self) + " paint " + shell.Quote(path)
}

func appendCommand(args []string, cmd string) []string {
	if cmd == "" {
		return args
	}
	return append(args, cmd)
}

// escapeFormat doubles each #, which tmux would read as the start of a
// format.
func escapeFormat(s string) string { return strings.ReplaceAll(s, "#", "##") }

func outLines(out string) []string {
	out = strings.TrimSuffix(out, "\n")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}
