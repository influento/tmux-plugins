package sidebar

import (
	"strconv"
	"strings"
)

// This file reads what tmux prints. Each format stands beside the parser
// that takes its fields in the same order.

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

// markFormat is where the window's panes are now, to tell the sidebar's own
// layout from a change. No comma: in a loop over panes it would start the
// format of the active one.
const markFormat = "#{P:#{pane_id}:#{pane_left}.#{pane_top}.#{pane_width}.#{pane_height} }"

// KeepNeeded is the tmux condition of the hooks that run Keep: a panel is in
// the window, whose panes are not as the sidebar left them. Each move changes
// the layouts of two windows several times, and a process for each change
// held up the panel's own reads.
const KeepNeeded = "#{&&:#{" + OptOpen + "},#{&&:#{P:#{" + OptClient + "}},#{!=:#{" + OptMark + "}," + markFormat + "}}}"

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

// windowRow is a window in the list of every session's.
type windowRow struct {
	id, session  string
	active, last bool
}

// livePane is a pane as adopt sees it.
type livePane struct {
	id    string
	left  int
	start string // the command it was started with; "" for the default shell
	cwd   string
	pid   int
}

// place is where the panel is in its window.
type place struct {
	inPlace bool // at the left edge, full height
	width   int
}

// evacPlace is where tmux finds the target of a kill.
type evacPlace struct {
	session, window, pane string
	panes                 string // how many the window has
}

// panelSocket is a panel's OptListen.
type panelSocket struct{ client, socket string }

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

const panelsFormat = "#{pane_id}" + sep + "#{" + OptClient + "}" + sep + "#{window_id}" + sep +
	"#{session_name}" + sep + "#{pane_active}" + sep + "#{" + OptWent + "}"

func parsePanels(out string) []panel {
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
	return ps
}

const clientsFormat = "#{client_name}" + sep + "#{window_id}" + sep + "#{session_name}" + sep +
	"#{client_width}" + sep + "#{client_height}" + sep + "#{pane_id}" + sep + "#{window_index}"

func parseClients(out string) map[string]client {
	cs := map[string]client{}
	for _, l := range lines(out) {
		f := split(l, 7)
		w, _ := strconv.Atoi(f[3])
		h, _ := strconv.Atoi(f[4])
		cs[f[0]] = client{name: f[0], window: f[1], session: f[2], width: w, height: h, pane: f[5], index: f[6]}
	}
	return cs
}

const windowFormat = "#{window_id}" + sep + "#{session_name}" + sep + "#{window_layout}" + sep +
	"#{window_width}" + sep + "#{window_height}" + sep + "#{window_zoomed_flag}" + sep +
	"#{" + OptMain + "}" + sep + "#{" + OptSize + "}" + sep + "#{" + OptMark + "}" + sep +
	"#{pane_id}" + sep + "#{" + OptLast + "}"

func parseWindow(out string) window {
	f := split(out, 11)
	w, _ := strconv.Atoi(f[3])
	h, _ := strconv.Atoi(f[4])
	return window{
		id: f[0], session: f[1], layout: f[2], width: w, height: h, zoomed: f[5] == "1",
		main: f[6], size: f[7], mark: f[8], active: f[9], last: f[10],
	}
}

const windowsBesideFormat = "#{window_id}" + sep + "#{window_index}"

// parseWindowsBeside is the ids and the indexes of a session's windows, and
// which of them is current (0 when none is).
func parseWindowsBeside(out, current string) (ids, indexes []string, at int) {
	for i, l := range lines(out) {
		f := split(l, 2)
		ids, indexes = append(ids, f[0]), append(indexes, f[1])
		if f[0] == current {
			at = i
		}
	}
	return ids, indexes, at
}

const windowRowsFormat = "#{window_id}" + sep + "#{session_name}" + sep + "#{window_active}" + sep + "#{window_last_flag}"

func parseWindowRows(out string) []windowRow {
	var rows []windowRow
	for _, l := range lines(out) {
		f := split(l, 4)
		rows = append(rows, windowRow{id: f[0], session: f[1], active: f[2] == "1", last: f[3] == "1"})
	}
	return rows
}

const livePanesFormat = "#{pane_id}" + sep + "#{pane_left}" + sep + "#{pane_start_command}" + sep +
	"#{pane_current_path}" + sep + "#{pane_pid}"

func parseLivePanes(out string) []livePane {
	var ps []livePane
	for _, l := range lines(out) {
		f := split(l, 5)
		left, _ := strconv.Atoi(f[1])
		pid, _ := strconv.Atoi(f[4])
		ps = append(ps, livePane{id: f[0], left: left, start: f[2], cwd: f[3], pid: pid})
	}
	return ps
}

const placeFormat = "#{pane_at_left}#{pane_at_top}#{pane_at_bottom}" + sep + "#{pane_width}"

func parsePlace(out string) place {
	f := split(out, 2)
	width, _ := strconv.Atoi(f[1])
	return place{inPlace: f[0] == "111", width: width}
}

const evacPlaceFormat = "#{session_name}" + sep + "#{window_id}" + sep + "#{pane_id}" + sep + "#{window_panes}"

func parseEvacPlace(out string) evacPlace {
	f := split(out, 4)
	return evacPlace{session: f[0], window: f[1], pane: f[2], panes: f[3]}
}

const panelSocketsFormat = "#{" + OptClient + "}" + sep + "#{" + OptListen + "}"

// parsePanelSockets is the panels that listen, each once.
func parsePanelSockets(out string) []panelSocket {
	var ps []panelSocket
	seen := map[string]bool{}
	for _, l := range lines(out) {
		f := split(l, 2)
		if f[0] == "" || f[1] == "" || seen[f[1]] { // a linked window lists its panes again
			continue
		}
		seen[f[1]] = true
		ps = append(ps, panelSocket{client: f[0], socket: f[1]})
	}
	return ps
}

// parseStatusLines is how many rows the status option's value v gives the
// status line.
func parseStatusLines(v string) int {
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
