package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

// panelOf reads the panel's state from the variables fzf sets: the view,
// the query, and the width.
func (a *app) panelOf() attention.Panel {
	st := ui.ParsePanelState(a.getenv("FZF_HEADER_LABEL"))
	p := attention.Panel{View: st.View, Width: ui.PanelWidth - 1}
	p.Words = attention.QueryWords(a.getenv("FZF_QUERY"))
	if cols, err := strconv.Atoi(a.getenv("FZF_COLUMNS")); err == nil && cols > 1 {
		p.Width = cols - 1
	}
	return p
}

// pickRows prints the panel's rows that match the query, for its search,
// its reloads and a look from the shell. With --fzf they are for fzf: the
// query, the view and the width come from the
// variables fzf sets, and each row ends in a NUL, as a row can have two
// lines or more. The row with key KEY of --open=KEY opens, else the row
// open in the rows fzf shows.
func (a *app) pickRows(ctx context.Context, args []string) error {
	p := attention.Panel{View: attention.TreeView, Width: ui.PanelWidth - 1}
	end := "\n"
	var open []string
	query := strings.Join(args, " ")
	if len(args) > 0 && args[0] == "--fzf" {
		// A reload's sender names its command line, and an agent's
		// launcher sends from the release it started with: an argument
		// this release does not know (v0.3.10's --place CLIENT) still
		// prints the rows. fzf shows a reload that prints none as an
		// empty panel until the next one.
		open = a.openNoted()
		p = a.panelOf()
		query = a.getenv("FZF_QUERY")
		end = "\x00"
		for _, arg := range args[1:] {
			if key, ok := strings.CutPrefix(arg, "--open="); ok {
				open = []string{key}
				if query == "" && a.showNoted(p, key) {
					return nil
				}
			}
		}
	} else {
		p.Words = attention.QueryWords(query)
	}
	a.core.Changed = nil // see pickKey
	rows, next, err := a.core.PickRowsNext(ctx, p)
	if err != nil {
		return err
	}
	openKey(rows, open...)
	for _, l := range ui.PickLines(rows, query) {
		fmt.Fprint(a.stdout, l+end)
	}
	if end == "\x00" {
		a.tellTick(next)
		a.notePlace(p, query, rows)
	}
	return nil
}

// openKey opens one row: the first whose own key is the first of keys
// that is one, else the first that one of keys names. A split window's
// row is keyed by the window's id, which also names the row of the
// window's one busy pane.
func openKey(rows []attention.PickRow, keys ...string) {
	at := -1
	for _, k := range keys {
		if at = slices.IndexFunc(rows, func(r attention.PickRow) bool { return k != "" && r.Key == k }); at >= 0 {
			break
		}
	}
	if at < 0 {
		at = slices.IndexFunc(rows, func(r attention.PickRow) bool { return slices.ContainsFunc(keys, r.Named) })
	}
	for i := range rows {
		rows[i].Open = i == at
	}
}

// openNoted are the keys of the row open in the rows notePlace noted
// last, its own and the others that name it: the key it has can change
// while it stays the row (a split window's row with one busy pane left, a
// task's that stands for another pane); none for none. A row a move or
// place asked open (.open) that the open row is not comes first: fzf
// killed the reload that opened it for this one.
func (a *app) openNoted() []string {
	noted := a.noted()
	open := slices.IndexFunc(noted, func(r placeRow) bool { return r.Open })
	keys := func(i int) []string { return append([]string{noted[i].Key}, noted[i].Keys...) }
	if asked := a.askedOpen(); asked != "" && (open < 0 || !slices.Contains(keys(open), asked)) {
		if i := slices.IndexFunc(noted, func(r placeRow) bool { return r.Label == "" && r.Key == asked }); i >= 0 {
			return keys(i)
		}
	}
	if open < 0 {
		return nil
	}
	return keys(open)
}

// askedOpen is the key of the row a move or place asked open last, from
// the panel's .open file; "" for none.
func (a *app) askedOpen() string {
	path := a.panelSocket(a.getenv("TMUX_PANE"), ".open")
	if path == "" {
		return ""
	}
	data, _ := os.ReadFile(path) // none, or a move's write under way: the open row then
	return string(data)
}

// noteOpen notes key as the row place asks open, before its reload.
func (a *app) noteOpen(key string) { a.noteOpenIn(a.getenv("TMUX_PANE"), key) }

func (a *app) noteOpenIn(pane, key string) {
	path := a.panelSocket(pane, ".open")
	if path == "" {
		return
	}
	if err := writeFileAtomic(path, []byte(key)); err != nil {
		a.logf("pick-key place: %v", err)
	}
}

// showNoted prints the rows notePlace noted last with the row of key open, and
// reports whether it did: they must be the panel p's, and one be key's own.
// A move opens another row of those fzf shows, and a read then waits for
// tmux, which is busy with the move's switch. The place at their result reads
// the rows again: a reload for a change can have been killed for this one.
func (a *app) showNoted(p attention.Panel, key string) bool {
	n := a.notedRows()
	at := slices.IndexFunc(n.Rows, func(r placeRow) bool { return r.Label == "" && r.Key == key })
	if at < 0 || n.View != p.View || n.Width != p.Width || n.Query != "" {
		return false
	}
	var out strings.Builder
	for i := range n.Rows {
		r := &n.Rows[i]
		r.Open = i == at
		line := r.Line
		if r.Open {
			line = r.OpenLine
		}
		out.WriteString(line + "\x00")
	}
	n.Again = true
	a.writeNoted(n) // first: place reads them once fzf has the rows
	fmt.Fprint(a.stdout, out.String())
	return true
}

// noted are the rows notePlace noted last; none when it noted none.
func (a *app) noted() []placeRow { return a.notedRows().Rows }

func (a *app) notedRows() placeRows { return a.notedRowsIn(a.getenv("TMUX_PANE")) }

func (a *app) notedRowsIn(pane string) placeRows {
	path := a.panelSocket(pane, ".place")
	if path == "" {
		return placeRows{}
	}
	data, err := os.ReadFile(path)
	var n placeRows
	if err != nil || json.Unmarshal(data, &n) != nil {
		return placeRows{}
	}
	return n
}

// placeRow is what pick-key place needs of a row fzf shows.
type placeRow struct {
	Target, Session, Label, Key string
	Also, Keys                  []string `json:",omitempty"`
	Open                        bool     `json:",omitempty"`
	Line, OpenLine              string   // for fzf, closed and open
}

// placeRows are the rows of the panel's .place file, and what they were
// read for.
type placeRows struct {
	View  attention.View
	Width int
	Query string `json:",omitempty"`
	Again bool   // showNoted printed them: place reads them again
	Rows  []placeRow
}

// notePlace keeps the rows fzf is about to show, for pick-key place: rows
// read again later can differ, and a cursor put on another row takes the
// client there. The client's window place reads itself: one read now can
// be from before a move's switch.
func (a *app) notePlace(p attention.Panel, query string, rows []attention.PickRow) {
	n := placeRows{View: p.View, Width: p.Width, Query: query, Rows: make([]placeRow, len(rows))}
	closed, open := slices.Clone(rows), slices.Clone(rows)
	for i, r := range rows {
		closed[i].Open, open[i].Open = false, true
		n.Rows[i] = placeRow{Target: r.Target, Session: r.Session, Label: r.Label, Key: r.Key, Also: r.Also, Keys: r.Keys, Open: r.Open}
	}
	closedLines, openLines := ui.PickLines(closed, ""), ui.PickLines(open, "")
	for i := range n.Rows {
		n.Rows[i].Line, n.Rows[i].OpenLine = closedLines[i], openLines[i]
	}
	a.writeNoted(n)
}

func (a *app) writeNoted(n placeRows) {
	path := a.panelSocket(a.getenv("TMUX_PANE"), ".place")
	if path == "" {
		return
	}
	data, err := json.Marshal(n)
	if err == nil {
		err = writeFileAtomic(path, data)
	}
	if err != nil {
		_ = os.Remove(path) // none is better than an old one
		a.logf("pick-rows: %v", err)
	}
}

// giveUpTimeout bounds a go's wait for the lock once its own time is over:
// the lock is held for a few file calls only.
const giveUpTimeout = time.Second

// goWanted is the panel's go in the background, which its keys start
// when none runs (the .going folder is there while one runs): it takes
// the client to the row the keys noted last in .want, and again while
// they note another. It notes in .gone each row it is done with, taken
// or given up on an error: a row in .want that is not in .gone is on its
// way. Before it ends it removes .going, then looks once more: a key
// that found the folder there noted its row before, and started no go.
func (a *app) goWanted(ctx context.Context, client string) error {
	pane := a.getenv("TMUX_PANE")
	want, gone, going := a.panelSocket(pane, ".want"), a.panelSocket(pane, ".gone"), a.panelSocket(pane, ".going")
	if want == "" {
		return nil
	}
	read := func() string {
		data, _ := os.ReadFile(want) // none, or a key's write under way: the next look sees it
		return string(data)
	}
	// A row in .gone is done: place notes the client's own row in both
	// files, and a client moved on since must stay where it went. A go
	// that takes a row first removes .gone: a key back to the row in it,
	// pressed during the go, is a move on its way, not one done.
	saw := "" // what pending read in .want
	var lockErr error
	pending := func() string {
		unlock, err := lockfile.Lock(ctx, want+".lock") // see notePlaced
		if err != nil {
			lockErr = err
			return ""
		}
		defer unlock()
		g, _ := os.ReadFile(gone) // none: no go took a row yet
		if saw = read(); saw == "" || saw == string(g) {
			return ""
		}
		if attention.NoPlace(saw) {
			// A detached box or a schedule has no live pane to switch to on
			// cursor move; mark it done so place keeps the cursor on it.
			_ = writeFileAtomic(gone, []byte(saw))
			return ""
		}
		_ = os.Remove(gone)
		saw = read()
		if saw == "" || saw == string(g) { // a key meanwhile, back to the row done
			if err := writeFileAtomic(gone, g); err != nil {
				a.logf("sidebar go: %v", err)
			}
			return ""
		}
		return saw
	}
	// giveUp notes the row in .want as done, also once ctx has ended.
	giveUp := func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), giveUpTimeout)
		defer cancel()
		unlock, err := lockfile.Lock(ctx, want+".lock")
		if err != nil {
			return err
		}
		defer unlock()
		return writeFileAtomic(gone, []byte(read()))
	}
	owned := going // .going while this go holds it
	defer func() {
		if owned != "" {
			_ = os.Remove(owned)
		}
	}()
	for ctx.Err() == nil {
		target, moved, err := a.side.GoWant(ctx, client, pending)
		if err == nil {
			err = lockErr
		}
		noted := true
		switch {
		case err != nil:
			if gerr := giveUp(); gerr != nil {
				a.logf("sidebar go: %v", gerr)
			}
		case target == "":
			// Nothing on its way: .gone has it already, or a key's write
			// is under way, whose row the next read sees.
			target = saw
		default:
			noted, err = noteArrived(ctx, want, gone, target)
		}
		a.debugf("sidebar go %s to %q, moved %v, FZF_ACTION %q", client, target, moved, a.getenv("FZF_ACTION"))
		if err == nil && moved {
			err = a.seenOn(ctx, client)
		}
		if err != nil {
			return err
		}
		if !noted || read() != target { // not noted: also when a key is back on target since
			continue
		}
		if err := os.Remove(going); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		owned = ""
		if read() == target {
			return nil
		}
		if os.Mkdir(going, 0o700) != nil {
			return nil // a key started another go, which takes the row
		}
		owned = going
	}
	_ = giveUp() // ctx's error tells
	return ctx.Err()
}

// placeRow is the row, from 1, place puts the panel's cursor on: the row
// the keys noted last while a go to it is on its way (.gone is not that
// row) or the client shows its window; else the row of
// the client's window, which the client went to some other way.
// The keys then note that row.
//
// It reads .want, then .gone, then the window: fzf runs no key during
// place, but a go can end. One noted in .gone has switched the client.
func (a *app) placeRow(ctx context.Context, rows []attention.PickRow, client string) (int, error) {
	pane := a.getenv("TMUX_PANE")
	path, gonePath := a.panelSocket(pane, ".want"), a.panelSocket(pane, ".gone")
	want, gone, going := "", "", false
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		want = string(data)
		data, _ := os.ReadFile(gonePath) // none: no go took a row yet
		gone = string(data)
	}
	_, here, err := a.where(ctx, client)
	if err != nil {
		return 0, err
	}
	// A place that moves the cursor goes to the trace, with what it read.
	trace := func(pos int, why string) {
		if strconv.Itoa(pos) != a.getenv("FZF_POS") || rows[pos-1].Key != want {
			a.tracef("place: client on %s, cursor row %s → %d %s: %s (.want %q, .gone %q, a go running %v)",
				here, a.getenv("FZF_POS"), pos, rows[pos-1].Target, why, want, gone, going)
		}
	}
	if want != "" {
		if i := slices.IndexFunc(rows, func(r attention.PickRow) bool { return !r.IsLabel() && r.Named(want) }); i >= 0 {
			_, err := os.Stat(a.panelSocket(pane, ".going"))
			going = err == nil
			// Not .going, which a go removes a moment before it looks
			// at .want once more and takes it again.
			if gone != want {
				trace(i+1, "the row in .want, a go on its way")
				return i + 1, nil
			}
			if attention.NoPlace(want) {
				trace(i+1, "the detached box or schedule row in .want")
				return i + 1, nil
			}
			win, err := a.tmux.Output(ctx, "display-message", "-p", "-t", want, "=#{session_name}:#{window_index}")
			if err == nil && win == here {
				trace(i+1, "the row in .want, where the client is")
				return i + 1, nil
			}
		}
	}
	pos := startRow(rows, here)
	if err := a.side.Placed(ctx, pane, here); err != nil {
		return 0, err
	}
	if pos <= len(rows) {
		why := "the client's window, noted in .want"
		if r := rows[pos-1]; r.Target != here && !strings.HasPrefix(r.Target, here+".") && !slices.Contains(r.Also, here) {
			why = "no row of the client's window: the first row, noted in .want"
		}
		trace(pos, why)
	}
	if path != "" && pos <= len(rows) {
		now, err := a.notePlaced(ctx, path, gonePath, want, rows[pos-1].Key)
		if err != nil {
			a.logf("pick-key place: %v", err)
		}
		if i := slices.IndexFunc(rows, func(r attention.PickRow) bool { return !r.IsLabel() && r.Named(now) }); i >= 0 {
			return i + 1, nil
		}
	}
	return pos, nil
}

// notePlaced notes key in the files want and gone as the row place put the
// cursor on, unless openToward noted another in want since place read was
// there: that one stays, and is returned.
//
// The lock keeps the two files a pair for all but the keys, which write want
// from fzf's shell without it.
func (a *app) notePlaced(ctx context.Context, want, gone, was, key string) (now string, err error) {
	unlock, err := lockfile.Lock(ctx, want+".lock")
	if err != nil {
		return key, err
	}
	defer unlock()
	if data, _ := os.ReadFile(want); len(data) > 0 && string(data) != was {
		return string(data), nil
	}
	return key, errors.Join(writeFileAtomic(want, []byte(key)), writeFileAtomic(gone, []byte(key)))
}

// noteArrived notes in the file gone that the client is at the row key,
// unless want names another row by now: a key's is still on its way, and one
// place noted is in gone already.
func noteArrived(ctx context.Context, want, gone, key string) (noted bool, err error) {
	unlock, err := lockfile.Lock(ctx, want+".lock")
	if err != nil {
		return false, err
	}
	defer unlock()
	if data, _ := os.ReadFile(want); string(data) != key {
		return false, nil
	}
	return true, writeFileAtomic(gone, []byte(key))
}

// pickKey prints the fzf actions of a key in the panel. tab switches the
// view; place puts the cursor on the row pick-rows
// --place noted, after a reload. The state is the header's label (see
// ui.Pick).
func (a *app) pickKey(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	// fzf waits on pick-rows and pick-key: a flag the sweep drops on the
	// way must not send it a reload it cannot take until they return.
	a.core.Changed = nil
	st := ui.ParsePanelState(a.getenv("FZF_HEADER_LABEL"))
	list := "reload-sync(" + shell.Quote(a.self) + " pick-rows --fzf)"
	width := ui.PanelWidth - 1
	if cols, err := strconv.Atoi(a.getenv("FZF_COLUMNS")); err == nil && cols > 1 {
		width = cols - 1
	}
	switch args[0] {
	case "tab":
		st = st.Next()
		fmt.Fprintln(a.stdout, "change-header-label("+st.String()+")+change-header("+ui.Header(st.View, width)+")+"+list)
	case "resize":
		// Rows and the header have the width fzf had when they were read:
		// a panel alone in its window (a closed window leaves it there for
		// a moment) or zoomed is as wide as the window. A resize that keeps
		// the width reads no rows: a window shown for the first time can
		// give the panel a line more for a moment, and the reload would stop
		// the move's. Rows a reload under way reads at an older width,
		// place reads again.
		header := "change-header(" + ui.Header(st.View, width) + ")"
		if a.notedRows().Width == width && a.getenv("FZF_QUERY") == "" {
			fmt.Fprintln(a.stdout, header)
			return nil
		}
		fmt.Fprintln(a.stdout, header+"+"+list)
	case "enter":
		// A panel of the release before folds went binds Enter here.
		fmt.Fprintln(a.stdout, "accept")
	case "place":
		// The row of CLIENT's window in the rows pick-rows noted last,
		// which fzf shows. Without them the cursor stays. placeRow
		// reads the window. The move to the row is no move of the user's:
		// the client is there, or a go takes it there.
		// A third argument says that a process outside fzf asked.
		if len(args) != 2 && len(args) != 3 {
			return errUsage
		}
		if a.getenv("FZF_LIST_LABEL") != "" {
			return nil // the wheel turns: its last look places
		}
		n := a.notedRows()
		noted := n.Rows
		if noted == nil {
			return nil
		}
		rows := make([]attention.PickRow, len(noted))
		for i, r := range noted {
			rows[i] = attention.PickRow{Target: r.Target, Session: r.Session, Label: r.Label, Key: r.Key, Also: r.Also, Keys: r.Keys}
		}
		pos, err := a.placeRow(ctx, rows, args[1])
		if err != nil {
			return err
		}
		actions := fmt.Sprintf("unbind(focus)+pos(%d)+rebind(focus)", pos)
		// The rows opened the row the cursor was on: the row it goes to
		// opens in rows read again.
		// A reload that opens that row can be under way, as the row noted in
		// .open says: a second one would stop it and start again. The place
		// at its result looks at the rows it read.
		underWay := len(args) == 3 && pos <= len(rows) && a.askedOpen() == rows[pos-1].Key
		if pos <= len(rows) && !noted[pos-1].Open && !underWay {
			a.noteOpen(rows[pos-1].Key)
			actions += "+reload-sync(" + shell.Quote(a.self) + " pick-rows --fzf --open=" + shell.Quote(rows[pos-1].Key) + ")"
		} else if (n.Again || n.Width != width) && len(args) == 2 {
			actions += "+" + list // see showNoted, and resize above
		}
		fmt.Fprintln(a.stdout, actions)
	default:
		return errUsage
	}
	return nil
}

// where is the pane the client shows and its window, "=session:index":
// tmux's current client's when client is "".
func (a *app) where(ctx context.Context, client string) (pane, window string, err error) {
	if client != "" {
		return a.side.ClientPane(ctx, client)
	}
	out, err := a.tmux.Output(ctx, "display-message", "-p", "#{pane_id} =#{session_name}:#{window_index}")
	if err != nil {
		return "", "", err
	}
	pane, window, _ = strings.Cut(out, " ")
	return pane, window, nil
}

// clientArgs is -c client for a tmux command, or nothing for tmux's own
// choice.
func clientArgs(client string) []string {
	if client == "" {
		return nil
	}
	return []string{"-c", client}
}

// wantIf is want for a panel, "" for a picker in a popup: its keys wait
// for each go.
func wantIf(panel bool, want string) string {
	if panel {
		return want
	}
	return ""
}

// panelSocket is the path of the panel's socket of kind (".sock" for
// fzf's, ".tick" and ".ask" for its reloader's) in pane, fixed per server and pane: a
// panel that was killed leaves its sockets for the next one to take. ""
// outside tmux.
func (a *app) panelSocket(pane, kind string) string {
	server := strings.Split(a.getenv("TMUX"), ",")
	if len(server) < 2 || server[1] == "" || pane == "" {
		return ""
	}
	return filepath.Join(store.RuntimeDir(a.getenv), "panel-"+server[1]+"-"+strings.TrimPrefix(pane, "%")+kind)
}

// listen names the socket the panel's fzf in pane takes reloads on, and
// records it on the pane.
func (a *app) listen(ctx context.Context, pane string) (string, error) {
	socket := a.panelSocket(pane, ".sock")
	if socket == "" {
		return "", nil
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return "", err
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if _, err := a.tmux.Run(ctx, "set-option", "-p", "-t", pane, sidebar.OptListen, socket); err != nil {
		return "", err
	}
	return socket, nil
}

// pick runs the panel's list. In the client's sidebar pane, Enter closes
// the panel on the chosen pane, Esc goes back to origin first. Run on its
// own, it switches the client to the choice, or back on Esc.
func (a *app) pick(ctx context.Context, client, origin string) error {
	if err := a.sweepAgents(ctx); err != nil {
		return err
	}
	state := ui.PanelState{View: attention.TreeView}
	width := ui.RowWidth(os.Stdin)
	rows, next, err := a.core.PickRowsNext(ctx, attention.Panel{View: state.View, Width: width})
	if err != nil {
		return err
	}
	// The keys' files of an older panel in this pane go.
	want, going, open := "", "", ""
	if p := a.panelSocket(a.getenv("TMUX_PANE"), ".want"); p != "" {
		want, going, open = p, a.panelSocket(a.getenv("TMUX_PANE"), ".going"), a.panelSocket(a.getenv("TMUX_PANE"), ".open")
		for _, f := range []string{want, going, open, a.panelSocket(a.getenv("TMUX_PANE"), ".gone")} {
			if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	startPane, startWindow, err := a.where(ctx, client)
	if err != nil {
		return err
	}
	if origin != "" { // the panel has the focus now
		startPane = origin
	}
	start := startRow(rows, startWindow)
	if start <= len(rows) {
		openKey(rows, rows[start-1].Key)
	}
	a.notePlace(attention.Panel{View: state.View, Width: width}, "", rows) // not an older panel's in this pane
	self := a.getenv("TMUX_PANE")
	inPanel := false
	if client != "" && self != "" {
		p, err := a.side.PanelOf(ctx, client)
		if err != nil {
			return err
		}
		inPanel = p == self
	}
	listen := ""
	if inPanel {
		if listen, err = a.listen(ctx, self); err != nil {
			return err
		}
	}
	var noted []string // outside a panel: the keys go themselves, and note the row
	if listen == "" && want != "" {
		noted = []string{want, a.panelSocket(self, ".gone")}
	}
	stopTick := func() {}
	if listen != "" {
		if stopTick, err = a.reloader(context.WithoutCancel(ctx), self, listen, next); err != nil {
			return err
		}
	}
	// The picker waits on the user; only the tmux calls are bounded.
	target, err := ui.Pick(context.WithoutCancel(ctx), rows, ui.PickOptions{
		Self: a.self, Client: client, Start: start, State: state, Width: width,
		Cursor: theme.Read(ctx, a.tmux).Surface0, Listen: listen, Want: wantIf(listen != "", want), Going: going, Noted: noted, Open: open, Env: serverVarsFor(a.getenv),
	})
	stopTick()
	if listen != "" {
		_ = os.Remove(listen) // fzf is gone; the panel may be too, so no tmux call
	}
	if err != nil {
		return err
	}
	// The user can take longer than the command's deadline: the calls after
	// the choice get their own.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commandTimeout)
	defer cancel()
	if inPanel {
		return a.leavePanel(ctx, client, self, startPane, target)
	}
	if target == "" || attention.NoPlace(target) { // Esc, or a row with no live window
		if startPane == "" {
			return nil
		}
		a.tracef("pick: Esc, client %q back to %s", client, startPane)
		_, err := a.tmux.Run(ctx, append(append([]string{"switch-client"}, clientArgs(client)...), "-t", startPane)...)
		return err
	}
	a.tracef("pick: client %q to %s", client, target)
	if _, err := a.tmux.Run(ctx, append(append([]string{"switch-client"}, clientArgs(client)...), "-t", target)...); err != nil {
		return err
	}
	// switch-client fires no select hook, so mark the pane it lands on.
	pane, err := a.tmux.Display(ctx, target, "#{pane_id}")
	if err != nil || pane == "" {
		return err
	}
	return a.core.Seen(ctx, pane)
}

// leavePanel closes the panel in pane self after the list ended: on
// target, a window or a pane, or for "" (Esc) back on origin. The pane it
// lands on is marked seen first: closing the panel ends this process.
func (a *app) leavePanel(ctx context.Context, client, self, origin, target string) error {
	if target == "" || attention.NoPlace(target) {
		target = origin
	}
	if target == "" {
		return a.side.ClosePane(ctx, self, "")
	}
	if err := a.side.Go(ctx, client, target); err != nil {
		return err
	}
	var land string
	if _, rest, _ := strings.Cut(target, ":"); strings.Contains(rest, ".") || strings.HasPrefix(target, "%") {
		p, err := a.tmux.Display(ctx, target, "#{pane_id}")
		if err != nil {
			return err
		}
		land = p
	} else {
		p, err := a.side.Landing(ctx, self)
		if err != nil {
			return err
		}
		land = p
	}
	if land != "" {
		if err := a.core.Seen(ctx, land); err != nil {
			return err
		}
	}
	return a.side.ClosePane(ctx, self, land)
}

// startRow is the row, from 1, the panel's cursor starts on for the
// window ("=session:index"): the window's row (which may go to its agent's
// pane, or be its task's item), else the first row past the labels (a
// search that leaves the window out).
func startRow(rows []attention.PickRow, window string) int {
	start := 2
	if i := slices.IndexFunc(rows, func(r attention.PickRow) bool { return !r.IsLabel() }); i >= 0 {
		start = i + 1 // the first row past the labels (a session's name, a rule line)
	}
	for i, r := range rows {
		if r.IsLabel() {
			continue
		}
		if r.Target == window || strings.HasPrefix(r.Target, window+".") || slices.Contains(r.Also, window) {
			return i + 1
		}
	}
	return start
}

// popup opens the client's panel, or closes it.
func (a *app) popup(ctx context.Context, client string) error {
	if client == "" {
		c, err := a.tmux.Output(ctx, "display-message", "-p", "#{client_name}")
		if err != nil {
			return err
		}
		client = c
	}
	return a.side.Toggle(ctx, client)
}

// sidebar runs one of the panel's moves.
func (a *app) sidebar(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	skip, err := a.core.Skipper(ctx)
	if err != nil {
		return err
	}
	a.side.Skip = skip
	action, rest := args[0], args[1:]
	switch {
	case action == "go" && len(rest) == 1:
		return a.goWanted(ctx, rest[0])
	case action == "go" && len(rest) == 2:
		// Which of fzf's events ran it: a go from a reload's or a place's
		// move takes the client back.
		a.debugf("sidebar go %s %s, FZF_ACTION %q", rest[0], rest[1], a.getenv("FZF_ACTION"))
		moved, err := a.side.GoFocus(ctx, rest[0], rest[1])
		if err != nil {
			return err
		}
		if !moved {
			a.debugf("sidebar go %s %s: the panel's last row, skipped", rest[0], rest[1])
			return nil
		}
		return a.seenOn(ctx, rest[0])
	case action == "step" && len(rest) == 2:
		if err := a.side.Step(ctx, rest[0], rest[1], func(pane, window string) { a.openAt(ctx, pane, window) }); err != nil {
			return err
		}
		if err := a.placePanels(ctx, []string{rest[0]}); err != nil {
			return err
		}
		return a.seenOn(ctx, rest[0])
	case action == "wheel" && len(rest) == 1:
		end := func(ctx context.Context) error { return a.tmux.WaitFor(ctx, sidebar.WheelEnd) }
		if err := a.side.Wheel(ctx, rest[0], end, func(pane, window string) func() { return a.openToward(ctx, pane, window) }); err != nil {
			return err
		}
		if err := a.placePanels(ctx, []string{rest[0]}); err != nil {
			return err
		}
		return a.seenOn(ctx, rest[0])
	case action == "layout" && len(rest) == 2:
		return a.side.Preset(ctx, rest[0], rest[1])
	case action == "close" && len(rest) == 1:
		return a.side.Close(ctx, rest[0])
	case action == "follow" && len(rest) == 0:
		moved, err := a.side.Follow(ctx)
		return errors.Join(err, a.placePanels(ctx, moved))
	case action == "keep" && len(rest) == 0:
		return a.side.Keep(ctx)
	case action == "reload" && len(rest) == 0:
		return a.reloadPanels(ctx)
	}
	return errUsage
}

// openAt has the panel in pane open the row of window, its client's now. With
// no such row in the rows it shows, or an error, the place that comes once
// the move is over does it.
func (a *app) openAt(ctx context.Context, pane, window string) {
	key := a.rowOf(pane, window)
	if key == "" {
		return
	}
	a.noteOpenIn(pane, key) // first: a place then leaves this reload alone
	if err := ui.Open(ctx, a.panelSocket(pane, ".sock"), a.self, key); err != nil {
		a.logf("open the row of %s: %v", window, err)
	}
}

// openToward is openAt while the client is still on its way: as after a key
// in the panel, .want keeps the cursor on the row until the function it
// returns notes the client there in .gone.
func (a *app) openToward(ctx context.Context, pane, window string) (arrived func()) {
	key := a.rowOf(pane, window)
	want, gone := a.panelSocket(pane, ".want"), a.panelSocket(pane, ".gone")
	if key == "" || want == "" {
		return func() {}
	}
	unlock, err := lockfile.Lock(ctx, want+".lock") // see notePlaced
	if err == nil {
		err = writeFileAtomic(want, []byte(key))
		_ = os.Remove(gone)
		unlock()
	}
	if err != nil {
		a.logf("open the row of %s: %v", window, err)
		return func() {}
	}
	opened := make(chan struct{})
	go func() {
		defer close(opened)
		a.openAt(ctx, pane, window)
	}()
	return func() {
		if _, err := noteArrived(ctx, want, gone, key); err != nil {
			a.logf("the row of %s: %v", window, err)
		}
		<-opened
	}
}

// rowOf is the key of window's row in the rows the panel in pane shows; ""
// for none.
func (a *app) rowOf(pane, window string) string {
	rows := a.notedRowsIn(pane).Rows
	at := slices.IndexFunc(rows, func(r placeRow) bool { return r.Label == "" && r.Key == window })
	if at < 0 {
		at = slices.IndexFunc(rows, func(r placeRow) bool { return r.Label == "" && slices.Contains(r.Keys, window) })
	}
	if at < 0 {
		return ""
	}
	return rows[at].Key
}

// placePanels puts the cursor of the panel of each of clients on its
// client's window.
func (a *app) placePanels(ctx context.Context, clients []string) error {
	if len(clients) == 0 {
		return nil
	}
	return a.side.Panels(ctx, func(ctx context.Context, client, socket string) error {
		if !slices.Contains(clients, client) {
			return nil
		}
		return ui.Place(ctx, socket, a.self, client)
	})
}

// reloadPanels tells every open panel to read its rows again.
func (a *app) reloadPanels(ctx context.Context) error {
	return a.side.Panels(ctx, func(ctx context.Context, client, socket string) error {
		return a.askReload(ctx, socket)
	})
}

// seenOn marks the pane the client shows seen, as a select hook would,
// unless it is the client's panel: the cursor moving in the panel only
// shows a window.
func (a *app) seenOn(ctx context.Context, client string) error {
	if client == "" {
		return nil
	}
	pane, _, err := a.side.ClientPane(ctx, client)
	if err != nil || pane == "" {
		return err
	}
	if p, err := a.side.PanelOf(ctx, client); err != nil || p == pane {
		return err
	}
	return a.core.Seen(ctx, pane)
}

// evacuate moves the panels out of what killing target takes with it.
func (a *app) evacuate(ctx context.Context, target string) error {
	skip, err := a.core.Skipper(ctx)
	if err != nil {
		return err
	}
	a.side.Skip = skip
	return a.side.Evacuate(ctx, target)
}
