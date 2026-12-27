// Package ui is what tmux-agent shows outside tmux's own status bar: the
// session and window picker through fzf, and desktop notifications.
package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"
	"unsafe"

	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// StripANSI removes colour escapes.
func StripANSI(s string) string { return ansi.ReplaceAllString(s, "") }

// colourOrControl matches a colour escape whole, or one control character
// that is no line break.
var colourOrControl = regexp.MustCompile(ansi.String() + `|[^\n\P{Cc}]`)

// shown is a row's text with a space for each control character but its line
// breaks and colours: a tab shifts fzf's fields, a NUL ends the row.
func shown(s string) string {
	return colourOrControl.ReplaceAllStringFunc(s, func(m string) string {
		if ansi.MatchString(m) {
			return m
		}
		return " "
	})
}

// PickOptions are what the panel needs besides its rows.
type PickOptions struct {
	Self   string // the path of the tmux-agent the keys and the reloads run
	Client string // the client the panel shows rows in; "" for tmux's current one
	Start  int    // the row the cursor starts on, from 1
	State  PanelState
	Width  int // the columns of a row
	// Cursor is the cursor row's background, #rrggbb: it replaces
	// FZF_DEFAULT_OPTS's bg+ in the panel only.
	Cursor string
	// Listen is the unix socket fzf takes actions on, for Reload; "" for
	// none. A key would do for fzf, but one that lands just after the
	// user's Esc turns both into an Alt key, and Esc is lost.
	Listen string
	// Want is the file the keys write the key of the row they moved to in, for
	// `sidebar go` in the background, and Going the folder that is there
	// while a go runs; "" for none: the keys then wait for each go.
	Want, Going string
	// Noted are the files the keys write the key of the row they moved
	// to in after their go, with no Want file: the .want and .gone that
	// place reads, so it keeps the cursor on that row.
	Noted []string
	// Open is the file a move writes the key of the row it opens in,
	// before its reload starts: a reload that fzf kills for a newer one
	// leaves the newer one that key. "" for none.
	Open string
	// Env are variables for fzf and what it runs, over the caller's own.
	Env []string
}

// moveActions are fzf's actions, as $FZF_ACTION names them, of the
// user's moves in the panel, a shell case pattern.
const moveActions = "up|down|click|mouse|page-up|page-down|half-page-up|half-page-down"

// queryChanged is fzf's input label, which shows nowhere (no input
// border), from a change of the query until the result event of the
// rows read for it.
const queryChanged = "changed"

// The fields of a line of PickLines, as fzf puts them, quoted, in the
// commands it runs.
const (
	fieldLabel   = "{1}"
	fieldTarget  = "{2}"
	fieldKill    = "{4}"
	fieldGive    = "{5}"
	fieldUp      = "{6}"
	fieldUpKey   = "{7}"
	fieldDown    = "{8}"
	fieldDownKey = "{9}"
	fieldKey     = "{10}"
	fieldQuery   = "{s11}" // s: fzf keeps the white space around it, as in {q}
)

// PickLines are the rows as fzf reads them, tab separated: a label's text
// ("" on the other rows), the switch-client target, what the row shows,
// what ctrl-x kills, an empty field (a fold's session id, before folds
// went: a panel and a launcher's reload of another release read the
// same fields), then the action of
// up and the key of the row it lands on, and the same of down: past the
// labels next to the row in one step, so fzf never draws the cursor on
// one, and no move at the list's ends. Then the row's key, and last the
// query the rows were read for: fzf filters the rows it shows again for
// each new query, before the rows of that query come.
func PickLines(rows []attention.PickRow, query string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		up, upTo := stepFrom(rows, i, -1, "up")
		down, downTo := stepFrom(rows, i, 1, "down")
		out[i] = strings.Join([]string{r.Label, r.Target, shown(r.Display()), r.Kill, r.Give, up, upTo, down, downTo, r.Key, query}, "\t")
	}
	return out
}

// stepFrom is the action that moves the cursor from row i to the next
// row in direction dir that is no label, and that row's key: "ignore"
// and row i's when there is none. From a label it is one step, and no
// key: the result event moves the cursor off a label.
func stepFrom(rows []attention.PickRow, i, dir int, action string) (string, string) {
	if rows[i].IsLabel() {
		return action, ""
	}
	for j := i + dir; j >= 0 && j < len(rows); j += dir {
		if !rows[j].IsLabel() {
			return strings.TrimSuffix(strings.Repeat(action+"+", (j-i)*dir), "+"), rows[j].Key
		}
	}
	return "ignore", rows[i].Key
}

// openRow is the shell command, in a transform, that prints the action
// that reads the rows again with the cursor's row open. Only a move has
// it: with no row under the cursor (a search that matches none) fzf runs
// no command that names a field, and the other reloads keep the row that
// was open, or the one the key in the file open names ("" for none). A
// move's reload and place's are reload-sync: fzf keeps the old rows until
// it has read all the new ones. A plain reload shows the rows as they
// come, and the cursor falls on the first, a session's label, where Enter
// does nothing.
func openRow(self, open string) string {
	note := ""
	if open != "" {
		note = "printf %s " + fieldKey + " >" + shell.Quote(open) + "; "
	}
	return note + `printf "reload-sync(%s'%s')" ` + shell.Quote(self+" pick-rows --fzf --open=") + " " + fieldKey
}

// Pick lets the user choose a session, a window or a pane with fzf and
// returns its switch-client target; "" when the picker was left without a
// choice. The client shows each row as the cursor reaches it, from the
// start row on, through tmux-agent sidebar go: the client's panel comes
// along. Labels (a session's name, a group's title) the cursor
// skips. Search runs in tmux-agent pick-rows, which matches session and
// window names. ctrl-x kills the row and reloads the list; Tab switches
// the view, through tmux-agent pick-key. The view is the header's label,
// which the panel does not show: fzf hands it to every command it runs.
func Pick(ctx context.Context, rows []attention.PickRow, opts PickOptions) (string, error) {
	if _, err := exec.LookPath("fzf"); err != nil {
		return "", errors.New("fzf is not installed")
	}
	var in strings.Builder
	for _, l := range PickLines(rows, "") {
		in.WriteString(l + "\x00")
	}
	cmd := exec.CommandContext(ctx, "fzf", pickArgs(opts)...)
	cmd.Env = append(append(os.Environ(), opts.Env...), selfEnv+"="+opts.Self)
	cmd.Stdin = strings.NewReader(in.String())
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		// 1: no match, 130: left with Esc or Ctrl-C.
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && (exit.ExitCode() == 1 || exit.ExitCode() == 130) {
			return "", nil
		}
		return "", err
	}
	f := strings.SplitN(strings.TrimSuffix(out.String(), "\n"), "\t", 3)
	if len(f) < 2 {
		return "", nil
	}
	return f[1], nil
}

// pickArgs are fzf's arguments for Pick.
func pickArgs(opts PickOptions) []string {
	self := shell.Quote(opts.Self)
	list := self + " pick-rows --fzf"
	place := self + " pick-key place " + shell.Quote(opts.Client)
	open := openRow(self, opts.Open)
	nav := newNavigation(opts)
	w := wheelCommands{up: nav.up, down: nav.down, moved: open, offLabel: "echo down"}
	if opts.Want != "" {
		w = newWheel(nav.goRow, open, place)
	}
	args := []string{"--ansi", "--height=100%", "--layout=reverse", "--no-sort",
		// Rows show the name and the detail. fzf only displays: pick-rows
		// filters on each change of the query.
		"--read0", "--delimiter=\t", "--with-nth=3", "--disabled", "--no-hscroll",
		// A row is its target: after a reload the cursor on the same row
		// is no new focus.
		"--id-nth=2",
		"--header=" + Header(opts.State.View, opts.Width), "--header-first", "--header-label=" + opts.State.String(),
		// The views in the text's colour, not the theme's header colour. The
		// text and the background are the pane's, not a theme's from
		// FZF_DEFAULT_OPTS: tmux's styles colour the panel, focused or not.
		// The cursor's row has the colours and the weight it has without.
		"--color=header:-1,fg:-1,bg:-1,fg+:-1:regular,bg+:" + opts.Cursor,
		// Plain: no borders, labels or footer; one column before the rows.
		"--margin=0", "--padding=0", "--border=none", "--list-border=none", "--input-border=none",
		"--info=hidden", "--no-scrollbar", "--no-separator", "--highlight-line",
		"--pointer=▌", "--marker=", "--gutter= ", "--ellipsis=…",
		"--prompt= ", "--ghost=search",
		// A plain reload: the killed row goes at once. With reload-sync
		// it stays until the new rows are read, and Enter could choose it.
		fmt.Sprintf("--bind=ctrl-x:execute-silent([ -z %[1]s ] || %[2]s kill %[1]s)+reload(%[3]s)", fieldKill, self, list),
		fmt.Sprintf("--bind=ctrl-g:execute([ -z %[1]s ] || %[2]s box pick-give %[1]s)+reload(%[3]s)", fieldGive, self, list),
		"--bind=tab:transform:" + self + " pick-key tab",
		"--bind=btab:transform:" + self + " pick-key tab",
		"--bind=resize:transform:" + self + " pick-key resize",
		"--bind=down:" + nav.down, "--bind=ctrl-j:" + nav.down, "--bind=ctrl-n:" + nav.down, "--bind=scroll-down:" + w.down,
		"--bind=up:" + nav.up, "--bind=ctrl-k:" + nav.up, "--bind=ctrl-p:" + nav.up, "--bind=scroll-up:" + w.up,
		resultBind(w, place),
		"--bind=enter:transform:[ -n " + fieldLabel + " ] || echo accept",
		focusBind(w.moved, nav.goRow, open),
		// The client stays where it is until the cursor is on its row: the
		// first row fires a focus event before the cursor moves.
		"--bind=start:unbind(focus)",
		fmt.Sprintf("--bind=load:pos(%d)+rebind(focus)+unbind(load)", max(opts.Start, 1)),
		"--bind=change:change-input-label(" + queryChanged + ")+reload-sync(" + list + ")",
		// vim-tmux-navigator sends C-l to fzf as to vim: fzf passes it on,
		// so focus leaves the panel for the pane on its right.
		`--bind=ctrl-l:execute-silent(tmux select-pane -R -t "$TMUX_PANE")`,
	}
	if w.look != "" {
		args = append(args, "--bind="+wheelLook+":transform:"+w.look)
	}
	if opts.Listen != "" {
		args = append(args, searchArgs(opts.Listen)...)
	}
	return args
}

// navigation is how the user's moves take the client along.
type navigation struct {
	up, down string // fzf's actions of the keys
	goRow    string // the shell command that takes the client to the cursor's row
}

// newNavigation makes it. A row knows how far up and down go from it, past
// the labels, in one step, and the key of the row each lands on: a target
// names a pane by its index, which the panel's join changes. The key takes
// the client there itself: fzf fires focus only when it draws, and a
// reload's result can come before that, whose place put the cursor back on
// the client's row and lost the move. With a Want file the key, in the same
// shell, only notes the row and starts the go in the background: fzf takes
// the next key at once, and a go takes the client to the row noted last (see
// sidebar go), so a held key leaves no queue of moves behind.
func newNavigation(opts PickOptions) navigation {
	goCmd := shell.Quote(opts.Self) + " sidebar go " + shell.Quote(opts.Client)
	if opts.Want == "" {
		goRow := goCmd + " " + fieldTarget
		for _, f := range opts.Noted {
			goRow += "; printf %s " + fieldKey + " >" + shell.Quote(f)
		}
		goRow = "[ -n " + fieldLabel + " ] || { " + goRow + "; }"
		return navigation{
			up:    "transform(echo " + fieldUp + ")+execute-silent(" + goRow + ")",
			down:  "transform(echo " + fieldDown + ")+execute-silent(" + goRow + ")",
			goRow: goRow,
		}
	}
	goTo := func(key string) string { return noteAndGo(opts.Want, opts.Going, goCmd, key) }
	return navigation{
		up:    "transform(" + goTo(fieldUpKey) + "; echo " + fieldUp + ")",
		down:  "transform(" + goTo(fieldDownKey) + "; echo " + fieldDown + ")",
		goRow: "[ -n " + fieldLabel + " ] || " + goTo(fieldKey),
	}
}

// resultBind places the cursor in a new list. The first rows of a changed
// query start on its first window, unless the user moved meanwhile; rows
// read before the change wait for them. A cursor that a wheel's tick put on
// a label steps off it, as a move of the user's; one that new rows put there
// must not, as the client follows that step (a /clear takes the row out of
// its group). Otherwise the cursor goes to the client's window, as place
// reads it then: the cursor's row may be gone, or the client moved some
// other way. Every other reload during a search (a tick, the panel's join, a
// move's open row) put the cursor back on the first window, and the client
// followed it.
func resultBind(w wheelCommands, place string) string {
	return `--bind=result:transform:` +
		`if [ -n {q} ] && [ -n "$FZF_INPUT_LABEL" ]; then case "$FZF_ACTION" in ` + moveActions + `) echo 'change-input-label()' ;; ` +
		`*) [ ` + fieldQuery + ` != {q} ] || echo 'change-input-label()+pos(2)' ;; esac; ` +
		`elif [ -n "$FZF_LIST_LABEL" ]; then :; ` +
		`elif [ -n ` + fieldLabel + ` ]; then case "$FZF_ACTION" in up|down) ` + w.offLabel + ` ;; *) ` + place + ` ;; esac; ` +
		`else ` + w.result + place + `; fi`
}

// focusBind takes the client along with the user's moves that no key made (a
// click, a page). A move of a reload (rows gone or in another order) or of
// place fires focus with $FZF_ACTION rebind or reload: a go then, from rows
// read before a window switch, took the client back. A resize between
// place's move and its focus event names change-header. After up or down,
// moved runs: the key went itself. Each move of the user's reads the rows
// again: fzf shows a row as it read it, and the cursor's row opens.
func focusBind(moved, goRow, open string) string {
	return `--bind=focus:transform:case "$FZF_ACTION" in rebind|reload|reload-sync|change-header) ;; ` +
		`up|down) ` + moved + ` ;; ` +
		`*) { ` + goRow + `; } >/dev/null 2>&1; ` + open + ` ;; esac`
}

// searchArgs are the arguments of the panel, whose fzf listens on the
// socket listen: the search is hidden until / shows it; / or Esc hides it
// again and clears the query, and Esc with it hidden leaves.
func searchArgs(listen string) []string {
	return []string{"--no-input",
		"--bind=/:clear-query+transform:" + toggleSearch("show-input"),
		"--bind=esc:clear-query+transform:" + toggleSearch("abort"),
		"--listen=" + listen}
}

// A hard spin of the wheel sends hundreds of ticks. With a shell for each,
// as a key has, fzf and the client went on for seconds after the last one.
// In the panel a tick is therefore a plain up or down. The first one's focus
// event takes the client along as a key does, and the spin has begun: fzf's
// list label, which shows nowhere, holds the way it turns and the row it
// went to, and no focus event comes. A look each wheelPause moves the client
// again only once the wheel is quiet.
const (
	wheelLook  = "ctrl-alt-w" // the event of a look; no key of the panel's
	wheelPause = "0.06"       // between looks, in seconds
	wheelQuiet = "50"         // since the last tick, in ms
	wheelArm   = "bg-transform:sleep " + wheelPause + "; echo trigger\\(" + wheelLook + "\\)"
)

// wheelCommands are what the wheel does: the actions of a tick, and shell
// commands in transforms.
type wheelCommands struct {
	up, down string
	moved    string // the focus event of a move by one row, a key's too
	look     string // "" for none: a tick is as an arrow
	offLabel string // leaves a label the way the cursor came
	result   string // before a place: a reload's result can come before the tick's focus event
}

// newWheel makes the panel's of the command that takes the client to the
// cursor's row, the one that opens that row, and place.
func newWheel(goRow, open, place string) wheelCommands {
	off := func(way string) string {
		return `if [ {n} = 0 ]; then printf down; else case ` + way + ` in up*) printf up ;; *) printf down ;; esac; fi`
	}
	quiet := func(cmd string) string { return `{ ` + cmd + `; } >/dev/null 2>&1; ` }
	arm := `echo ` + shell.Quote(wheelArm)
	return wheelCommands{
		up: "up", down: "down",
		// A key took the client along itself.
		moved: `case "$FZF_KEY" in up|down|ctrl-[jknp]) ` + open + ` ;; *) ` +
			`if [ -n "$FZF_LIST_LABEL" ]; then echo 'unbind(focus)'; ` + // a reload some other process sent bound it
			`elif [ -n ` + fieldLabel + ` ]; then ` + off(`"$FZF_ACTION"`) + `; ` +
			`else ` + quiet(goRow) + open + `; printf '+unbind(focus)+change-list-label(%s %s)+' "$FZF_ACTION" ` + fieldKey + `; ` + arm + `; fi ;; esac`,
		look: `if [ "$FZF_IDLE_TIME_MS" -lt ` + wheelQuiet + ` ]; then ` + arm + `; ` +
			`elif [ -n ` + fieldLabel + ` ]; then ` + off(`"$FZF_LIST_LABEL"`) + `; printf +; ` + arm + `; ` +
			`else printf 'change-list-label()+rebind(focus)+'; ` +
			`if [ "${FZF_LIST_LABEL#* }" = ` + fieldKey + ` ]; then FZF_LIST_LABEL= ` + place + `; else ` + quiet(goRow) + open + `; fi; fi`,
		offLabel: off(`"$FZF_ACTION"`),
		result:   `case "$FZF_ACTION" in up|down) ` + quiet(goRow) + `;; esac; `,
	}
}

// toggleSearch is the shell command, in a transform, of a key that runs
// the action hidden while the search is hidden, and else hides the
// search. The key clears the query before its transform: fzf 0.75 puts
// back the query an action started with when the input ends it hidden,
// a transform that hides it included. The cleared query's change event
// reads the rows again.
func toggleSearch(hidden string) string {
	return `if [ "$FZF_INPUT_STATE" = hidden ]; then echo ` + shell.Quote(hidden) + `; else echo hide-input; fi`
}

// noteAndGo is the shell command that notes the row's key (an fzf
// field) in the file want, and runs goCmd in the background unless one
// runs (the folder going is there): that go takes the row too. Nothing
// for an empty key (a label's) or one noted already.
func noteAndGo(want, going, goCmd, key string) string {
	w := shell.Quote(want)
	return `{ t=` + key + `; r=; read -r r 2>/dev/null <` + w + `; [ -z "$t" ] || [ "$r" = "$t" ] || { printf %s "$t" >` + w +
		`; mkdir ` + shell.Quote(going) + ` 2>/dev/null && { ` + goCmd + ` </dev/null >/dev/null 2>&1 & }; }; }`
}

// selfEnv names, in the panel's fzf, the path of the tmux-agent the panel
// runs. A reload or a place that another process sends runs that one: the
// sender can run a build that an upgrade replaced (a watcher lives as long
// as its agent), which draws the rows its own way.
const selfEnv = "TMUX_AGENT_PANEL_SELF"

// panelSelf is the shell word that runs the panel's tmux-agent, and the
// sender's, self, in a panel that an older build opened without selfEnv.
func panelSelf(self string) string {
	return `"${` + selfEnv + `:-$(printf %s ` + shell.Quote(self) + `)}"`
}

// placeAction puts the cursor on the row of client's window, without a
// move of the client: the window is where the client is.
func placeAction(self, client string) string {
	return fmt.Sprintf("transform(%s pick-key place %s sent)", self, shell.Quote(client))
}

// Reload tells the panel's fzf listening on socket to read its rows again:
// windows came, went or were renamed, a flag or an age changed. The
// result event then puts the cursor on the client's window. self is the
// path of the sender's tmux-agent.
func Reload(ctx context.Context, socket, self string) error {
	// rebind(focus) changes nothing but $FZF_ACTION: the focus event of
	// a cursor the new rows moved is no move of the user's. No tracking
	// of the cursor's row: fzf would undo a key pressed during the reload.
	return send(ctx, socket, "rebind(focus)+reload-sync("+panelSelf(self)+" pick-rows --fzf)")
}

// Open tells the panel's fzf listening on socket to open the row of key,
// where its client went some other way than the panel: the result event then
// puts the cursor there. self is the path of the sender's tmux-agent.
func Open(ctx context.Context, socket, self, key string) error {
	return send(ctx, socket, "rebind(focus)+reload-sync("+panelSelf(self)+" pick-rows --fzf --open="+shell.Quote(key)+")")
}

// Place tells the panel's fzf listening on socket that its client moved
// some other way than the panel: the cursor goes to the client's window.
// self is the path of the sender's tmux-agent, client Pick's.
func Place(ctx context.Context, socket, self, client string) error {
	return send(ctx, socket, placeAction(panelSelf(self), client))
}

// send posts actions to the fzf listening on socket.
func send(ctx context.Context, socket, actions string) error {
	hc := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fzf/", strings.NewReader(actions))
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("ui: send to the panel: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("ui: send to the panel: %s: %s", resp.Status, bytes.TrimSpace(body))
	}
	return nil
}

var (
	notifyActionMu    sync.Mutex
	notifyActionCache = map[string]bool{}
)

// notifySupportsAction reports whether the notify-send binary at bin supports
// --action, caching the probe per binary path.
func notifySupportsAction(ctx context.Context, bin string) (bool, error) {
	notifyActionMu.Lock()
	ok, cached := notifyActionCache[bin]
	notifyActionMu.Unlock()
	if cached {
		return ok, nil
	}
	help, _ := exec.CommandContext(ctx, bin, "--help").Output() // an old notify-send has no help: no actions
	if err := ctx.Err(); err != nil {
		return false, err
	}
	ok = bytes.Contains(help, []byte("--action"))
	notifyActionMu.Lock()
	notifyActionCache[bin] = ok
	notifyActionMu.Unlock()
	return ok, nil
}

// Notify sends a desktop notification and, where notify-send supports
// actions, waits for it to close: clicked is true when the user clicked
// it. Without notify-send it does nothing.
func Notify(ctx context.Context, title, body string) (clicked bool, err error) {
	bin, err := exec.LookPath("notify-send")
	if err != nil {
		return false, nil
	}
	hasAction, err := notifySupportsAction(ctx, bin)
	if err != nil {
		return false, err
	}
	if !hasAction {
		return false, exec.CommandContext(ctx, bin, "-a", "tmux", "--", title, body).Run()
	}
	out, err := exec.CommandContext(ctx, bin, "-a", "tmux", "-A", "default=Open", "--", title, body).Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "default", nil
}

// terminalAppID is the sway app id of the terminal that holds tmux.
const terminalAppID = "com.mitchellh.ghostty"

// RaiseTerminal focuses the terminal window under sway, after a click on
// a notification brought tmux to a pane. Without sway it does nothing.
// title is the one tmux gives its terminal ("" when it sets none): the
// terminal program's other windows share its app id, and sway focuses
// every match, the last one last.
func RaiseTerminal(ctx context.Context, getenv func(string) string, title string) error {
	if getenv("SWAYSOCK") == "" {
		return nil
	}
	if _, err := exec.LookPath("swaymsg"); err != nil {
		return nil
	}
	criteria := fmt.Sprintf("app_id=%q", terminalAppID)
	if title != "" && !strings.ContainsAny(title, `"\`) {
		criteria += ` title="^` + regexp.QuoteMeta(title) + `$"`
	}
	return exec.CommandContext(ctx, "swaymsg", "["+criteria+"] focus").Run()
}

// PanelState is what the panel shows: its view. Its text is the header's
// label.
type PanelState struct {
	View attention.View
}

// ParsePanelState reads a state from its text; the tree for none.
func ParsePanelState(s string) PanelState {
	f := strings.Fields(s)
	st := PanelState{View: attention.TreeView}
	if len(f) == 0 {
		return st
	}
	if v := attention.View(f[0]); slices.Contains(attention.Views, v) {
		st.View = v
	}
	return st
}

// String is the state's text: the view.
func (s PanelState) String() string { return string(s.View) }

// Next is the state with the next view.
func (s PanelState) Next() PanelState {
	i := slices.Index(attention.Views, s.View)
	s.View = attention.Views[(i+1)%len(attention.Views)]
	return s
}

// Header is the panel's top line: the views, the current one bold in
// brackets, and the key that switches them at the right edge.
func Header(current attention.View, width int) string {
	var b strings.Builder
	n := 0
	for _, v := range attention.Views {
		b.WriteString(" ")
		if v == current {
			b.WriteString("\x1b[1m[" + string(v) + "]\x1b[0m")
			n += len(v) + 3
		} else {
			b.WriteString("\x1b[2m" + string(v) + "\x1b[0m")
			n += len(v) + 1
		}
	}
	const hint = "tab ⇄ "
	gap := width - n - utf8.RuneCountInString(hint)
	if gap < 1 {
		return b.String()
	}
	return b.String() + strings.Repeat(" ", gap) + "\x1b[2m" + hint + "\x1b[0m"
}

// RowWidth is how many columns a panel row has in the terminal in: fzf
// takes one for its pointer. sidebar.DefaultWidth's when in is no terminal.
func RowWidth(in io.Reader) int {
	f, ok := in.(*os.File)
	if !ok {
		return sidebar.DefaultWidth - 1
	}
	var ws struct{ Row, Col, X, Y uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws)))
	if errno != 0 || ws.Col < 2 {
		return sidebar.DefaultWidth - 1
	}
	return int(ws.Col) - 1
}
