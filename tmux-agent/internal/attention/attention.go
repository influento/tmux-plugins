// Package attention is the core of tmux-agent: a pane says what it needs, and
// tmux shows, counts and finds it. It knows no agent: anything may flag the
// pane it runs in.
//
// States, by rank: needs-you (waiting on a decision), done (finished, not
// looked at yet), working (busy), and idle (no flag).
//
// The state lives in tmux options and goes with the server:
//
//	pane    @attention, @attention_reason, @attention_at, @attention_idle_at
//	        @attention_owner   the command the flag belongs to, when one was named
//	        @attention_gone    what a sweep dropped: "<state> · <owner> exited"
//	        @labels            what sources report about the pane (see Label)
//	window  @attention_win     the highest-ranked state among its panes
//	global  @attention_status  the rendered counts, read as #{E:@attention_status}
//
// A flag set with an owner lives only while that command is the pane's
// foreground command. Sweep drops the others, and runs before every count,
// list and focus, so a flag whose process died never shows. There is no
// timer: an agent can be quiet for a long time.
//
// Colours come from the theme's palette (package theme); what each colour
// means is decided here (Core.colours).
//
// What is decided is apart from what runs tmux: state.go, transition.go,
// label_core.go, rows.go, jump_plan.go and the panel's files but
// panel_read.go only compute, with no I/O. Core's methods, in the other
// files, read, ask them, and write.
package attention

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

// Tmux is the part of the tmux client the core uses.
type Tmux interface {
	Run(ctx context.Context, args ...string) (string, error)
	Output(ctx context.Context, args ...string) (string, error)
	Option(ctx context.Context, scope, target, name string) (value string, ok bool, err error)
	LoadBuffer(ctx context.Context, name string, data []byte) error
}

// Core reads and writes flags on one tmux server.
type Core struct {
	Tmux Tmux
	// Notify, when set, is called after a flag changes to needs-you or done
	// without Quiet. It must return at once; the notification waits on its
	// own (see Notification).
	Notify func(pane string, s State)
	// Changed, when set, is called after a pane's flag, reason or labels
	// change, so the open panels read their rows again.
	Changed func(ctx context.Context)
	// Agents are the commands whose idle panes List shows as agents.
	Agents []string
	// OwnerRuns, when set, reports whether a process named owner runs at
	// or below the pane's first process pid, not stopped. Sweep keeps a
	// flag whose owner runs although it is not the pane's command: tmux
	// names the pane after its foreground process group's leader, which
	// can be a shell that runs the owner (a window start opens).
	OwnerRuns func(pid int, owner string) bool
	// Marks are the panel's agent marks, by agent name and by command.
	Marks map[string]AgentMark
	// MoveStep, when set, is the step of the move whose record OptMove
	// names, in a word; "" for a move that no longer goes on.
	MoveStep func(record string) string
	// ModelParts, when set, splits what OptModel holds for a pane of the
	// named agent: the model's short name, and its effort on the panel's
	// scale (1 to EffortLevels, 0 for unknown). "" for an agent it does not
	// know.
	ModelParts func(agent, model string) (name string, level int)
	// ChangedGuard, when set, is a tmux format that is empty while nothing
	// needs Changed (no panel is open): a change reads it with the pane,
	// and calls Changed only when it is not.
	ChangedGuard string
	// Close, when set, closes the window of a pane marked OptClosing, once
	// its turn ended. It must return at once: the caller can run in that
	// window.
	Close func(pane string)
	// OnFlag, when set, is called after a pane's flag changes its state or
	// its look (failed, the turn goes on), not its reason alone. It must return at
	// once.
	OnFlag func(FlagChange)
	// OnLabel, when set, is called after Report changed what a pane's
	// label from a source says: its text or tokens, not its time alone.
	// It must return at once.
	OnLabel func(LabelChange)
	// EventFormat is a tmux format read with a pane's flag, before a
	// change, for OnFlag, and with its labels for OnLabel: it costs no
	// tmux call of its own.
	EventFormat string
	// Boxes, when set, returns the non-agent processes per live box (keyed
	// by box name) and the detached boxes whose agent is gone.
	Boxes func(ctx context.Context, now int64) (live map[string][]BoxProc, detached []DetachedBox)
	// Schedules, when set, returns the schedules, the one due first first.
	Schedules func(ctx context.Context, now int64) []PanelSchedule
	// Jobs, when set, returns active background jobs per pane (keyed by pane ID).
	Jobs func(ctx context.Context, now int64) map[string][]PaneJob
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// PaneJob is one active background job of a pane (native or tmux-agent managed),
// shown on an open row in the panel.
type PaneJob struct {
	Summary string `json:"summary,omitempty"`
	Age     string `json:"age,omitempty"`
	Started int64  `json:"started,omitempty"`
}

// PanelSchedule is a schedule (a prompt for an agent at a set time) as the
// panel shows it.
type PanelSchedule struct {
	ID       string
	Agent    string
	Window   string // its agent's window, now or last
	WindowID string // "" for an agent that is closed, or not started yet
	Dir      string // the folder of an agent it starts; "" for a conversation
	Due      int64  // its time, unix seconds
	At       string // its time, as written
	Repeats  string // how it repeats; "" for once
	State    string // what holds it past its time; "" before it
	Failed   string // why it did not run
	By       string // who set it
	Text     string
}

// BoxProc is one non-agent process running in an agent's systemd scope.
type BoxProc struct {
	PID     int    `json:"pid"`
	Command string `json:"command"`
	Cwd     string `json:"cwd,omitempty"`
	Age     string `json:"age,omitempty"`
	Started int64  `json:"started,omitempty"`
}

// DetachedBox is a box whose agent has exited while processes remain running.
type DetachedBox struct {
	Box      string    `json:"box"`
	Commands []string  `json:"commands"`
	Window   string    `json:"window,omitempty"`
	WindowID string    `json:"window_id,omitempty"`
	Cwd      string    `json:"cwd,omitempty"`
	Age      string    `json:"age,omitempty"`
	Started  int64     `json:"started,omitempty"`
	Procs    []BoxProc `json:"procs"`
}

// onFlag tells OnFlag of a change of pane's flag, read as r before it.
func (c *Core) onFlag(pane string, r paneRead, to State, toLook look, reason string, swept bool) {
	if c.OnFlag != nil {
		c.OnFlag(FlagChange{Pane: pane, From: r.lk.name(r.st), To: toLook.name(to), Reason: reason, Info: r.info, Swept: swept})
	}
}

func (c *Core) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// RestoreUnread gives an idle pane the flag kept in OptUnread, with its time
// and no notification, and drops what was kept. A needs-you also replaces a
// done: the end of the turn that was not the user's. ok is false when it
// set no flag.
func (c *Core) RestoreUnread(ctx context.Context, pane, owner string) (state State, reason string, ok bool, err error) {
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{@attention}"+sep+"#{"+OptUnread+"}")
	if err != nil {
		return "", "", false, err
	}
	f := split(out, 2)
	if f[1] == "" {
		return "", "", false, nil
	}
	flag, ok := parseUnread(State(f[0]), f[1], owner)
	if !ok {
		_, err := c.Tmux.Run(ctx, "set-option", "-pu", "-t", pane, OptUnread)
		return "", "", false, err
	}
	_, changed, err := c.Set(ctx, pane, flag)
	if err == nil && !changed {
		_, err = c.Tmux.Run(ctx, "set-option", "-pu", "-t", pane, OptUnread)
	}
	return flag.State, flag.Reason, err == nil, err
}

// afterTurn sets the needs-you flag that waited for the pane's turn to
// end, if read r found one.
func (c *Core) afterTurn(ctx context.Context, pane string, r paneRead) error {
	if r.afterTurn == "" {
		return nil
	}
	_, changed, err := c.Set(ctx, pane, Flag{
		State:  NeedsYou,
		Reason: r.afterTurn,
		Owner:  r.afterTurnOwner,
		Unset:  []string{OptAfterTurn, OptAfterTurnOwner},
	})
	if err == nil && !changed {
		_, err = c.Tmux.Run(ctx, "set-option", "-pu", "-t", pane, OptAfterTurn, ";", "set-option", "-pu", "-t", pane, OptAfterTurnOwner)
	}
	return err
}

// FlagOf returns the pane's state and reason.
func (c *Core) FlagOf(ctx context.Context, pane string) (State, string, error) {
	r, err := c.read(ctx, pane)
	return r.st, r.reason, err
}

// read returns the pane's flag, and the theme's colours.
func (c *Core) read(ctx context.Context, pane string) (paneRead, error) {
	cols := [readFields]string{
		readState:          "#{@attention}",
		readReason:         "#{@attention_reason}",
		readFailed:         "#{@attention_failed}",
		readWait:           "#{" + OptWait + "}",
		readGoesOn:         "#{" + OptGoesOn + "}",
		readClosing:        "#{" + OptClosing + "}",
		readAfterTurn:      "#{" + OptAfterTurn + "}",
		readAfterTurnOwner: "#{" + OptAfterTurnOwner + "}",
		readChangedGuard:   c.ChangedGuard,
		readTheme:          theme.Format,
		readInfo:           c.EventFormat,
	}
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", pane, strings.Join(cols[:], sep))
	if err != nil {
		return paneRead{}, err
	}
	r, palette := parsePaneRead(out, c.ChangedGuard != "")
	r.col = ColoursOf(theme.Parse(palette))
	return r, nil
}

// closeMarked closes the window of a pane marked OptClosing.
func (c *Core) closeMarked(pane string, closing bool) {
	if closing && c.Close != nil {
		c.Close(pane)
	}
}

// CloseMarked closes the window of pane if it is marked OptClosing: its
// agent's run ended. A pane that is gone is none.
func (c *Core) CloseMarked(ctx context.Context, pane string) error {
	_, ok, err := c.Tmux.Option(ctx, "-p", pane, OptClosing)
	if err != nil {
		if IsGone(err) {
			return nil
		}
		return err
	}
	c.closeMarked(pane, ok)
	return nil
}

// runAll runs commands built by the *Args helpers, as few tmux calls as
// tmux accepts (see tmux.Batches). It stops at the first call that fails.
func (c *Core) runAll(ctx context.Context, args []string) error {
	for _, b := range tmux.Batches(args) {
		if _, err := c.Tmux.Run(ctx, b...); err != nil {
			return err
		}
	}
	return nil
}

// Set flags the pane. It returns the state before, and whether the state
// changed: setting the same state again only updates the reason and the
// failed mark, and sends nothing.
func (c *Core) Set(ctx context.Context, pane string, f Flag) (prev State, changed bool, err error) {
	if _, ok := ParseState(string(f.State)); !ok {
		return Idle, false, fmt.Errorf("set: invalid state %q", f.State)
	}
	if f.Failed && f.State != Done {
		return Idle, false, fmt.Errorf("set: only a done flag can be failed, not %s", f.State)
	}
	r, err := c.read(ctx, pane)
	if err != nil {
		return Idle, false, err
	}
	now := f.At
	if now.IsZero() {
		now = c.now()
	}
	p := planSet(pane, r, f, now)
	if p.args == nil {
		return r.st, false, nil
	}
	if !p.settles {
		if _, err := c.Tmux.Run(ctx, p.args...); err != nil {
			return r.st, false, err
		}
		c.changedIf(ctx, r)
		return r.st, false, nil
	}
	wrote, err := c.settle(ctx, pane, p.args, r)
	if !wrote {
		return r.st, false, err
	}
	c.onFlag(pane, r, f.State, look{failed: f.Failed, goesOn: f.GoesOn}, f.Reason, false)
	c.changedIf(ctx, r)
	if p.notifies && c.Notify != nil {
		c.Notify(pane, f.State)
	}
	c.closeMarked(pane, p.closes)
	if p.changed && f.State == Done {
		err = errors.Join(err, c.afterTurn(ctx, pane, r))
	}
	return r.st, p.changed, err
}

// Clear sets the pane back to idle, and ends its turn for good: a turn cut
// short, the session's end. A turn that goes on ends here too, also one
// whose flag a look cleared: the work it waited for ends with it. A pane
// without a flag, or a turn going on, is left alone.
func (c *Core) Clear(ctx context.Context, pane string) error {
	return c.clear(ctx, pane, true)
}

// clear sets the pane back to idle. ends tells whether the turn ends;
// Seen's look does not end a turn that goes on: the pane keeps its
// goes-on mark, and its waiter waits on.
func (c *Core) clear(ctx context.Context, pane string, ends bool) error {
	r, err := c.read(ctx, pane)
	if err != nil {
		return err
	}
	p := planClear(pane, r, ends)
	if p.args == nil {
		return nil
	}
	wrote, err := c.settle(ctx, pane, p.args, r)
	if !wrote {
		return err
	}
	if r.st != Idle {
		c.onFlag(pane, r, Idle, look{}, "", false)
		c.changedIf(ctx, r)
	}
	c.closeMarked(pane, p.closes) // after the flag went: the close reads it
	return errors.Join(err, c.afterTurn(ctx, pane, r))
}

// Seen marks a done pane as looked at; other states stay. Run on focus,
// which reaches every pane, so it sweeps first.
func (c *Core) Seen(ctx context.Context, pane string) error {
	dropped, err := c.Sweep(ctx)
	if err != nil {
		return err
	}
	if dropped {
		if err := c.Status(ctx); err != nil {
			return err
		}
	}
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{@attention}"+sep+"#{"+OptUnread+"}")
	if err != nil {
		return err
	}
	f := split(out, 2)
	if _, rest, _ := strings.Cut(f[1], " "); f[1] != "" && !strings.HasPrefix(rest, unreadNeedsYou+" ") {
		// Seen answers no needs-you.
		if _, err := c.Tmux.Run(ctx, "set-option", "-pu", "-t", pane, OptUnread); err != nil {
			return err
		}
	}
	if State(f[0]) != Done {
		return nil
	}
	return c.clear(ctx, pane, false)
}

// rollUp sets the flag of the window that holds pane from its panes' flags.
func (c *Core) rollUp(ctx context.Context, pane string, col Colours) error {
	out, err := c.Tmux.Output(ctx, "list-panes", "-t", pane, "-F", paneFlags)
	if err != nil {
		return err
	}
	return c.runAll(ctx, rollUpArgs(pane, lines(out), col))
}

// Redraw draws every pane's and window's mark again, in the theme's
// colours now. A mark keeps the colours it was drawn in, so tmux-init runs
// this when the config is loaded.
func (c *Core) Redraw(ctx context.Context) error {
	col := c.colours(ctx)
	out, err := c.Tmux.Output(ctx, "list-panes", "-a", "-F", "#{window_id}"+sep+"#{pane_id}"+sep+paneFlags)
	if err != nil {
		return err
	}
	var args, windows []string
	panes := map[string][]string{}
	for _, l := range lines(out) {
		f := split(l, 4)
		win, pane, st := f[0], f[1], State(f[2])
		args = append(args, optArgs("-p", pane, "@attention_mark", Mark(st, st == Done && f[3] == "1", col))...)
		if _, ok := panes[win]; !ok {
			windows = append(windows, win)
		}
		panes[win] = append(panes[win], f[2]+sep+f[3])
	}
	for _, w := range windows {
		args = append(args, rollUpArgs(w, panes[w], col)...)
	}
	if err := c.runAll(ctx, args); err != nil && !IsGone(err) {
		return err
	}
	return c.Status(ctx)
}

// Sweep drops every flag whose owner is no longer the pane's command, nor
// runs in the pane (OwnerRuns), and leaves a note the list shows. It
// reports whether it dropped any.
func (c *Core) Sweep(ctx context.Context) (bool, error) {
	out, err := c.Tmux.Output(ctx, c.paneScanArgs()...)
	if err != nil {
		return false, err
	}
	rows, _ := parseScan(out)
	return c.sweep(ctx, rows)
}

// scanFormats is the tmux format of each fixed field of a scan's line;
// paneScanArgs fills scanInfo with Core.EventFormat.
var scanFormats = [scanFields]string{
	scanPaneID:   "#{pane_id}",
	scanState:    "#{@attention}",
	scanOwner:    "#{@attention_owner}",
	scanCommand:  "#{pane_current_command}",
	scanWait:     "#{" + OptWait + "}",
	scanPID:      "#{pane_pid}",
	scanClosing:  "#{" + OptClosing + "}",
	scanWindowID: "#{window_id}",
	scanFailed:   "#{@attention_failed}",
	scanGoesOn:   "#{" + OptGoesOn + "}",
}

// paneScanArgs read every pane's scanFormats line, with EventFormat in
// scanInfo, and scanArgs then every client's name.
func (c *Core) paneScanArgs() []string {
	cols := scanFormats
	cols[scanInfo] = c.EventFormat
	return []string{"list-panes", "-a", "-F", scanPane + sep + strings.Join(cols[:], sep)}
}

func (c *Core) scanArgs() []string {
	return slices.Concat(c.paneScanArgs(), []string{";", "list-clients", "-F", scanClient + sep + "#{client_name}"})
}

// sweep drops the flags of the scan's rows whose owner is gone, as Sweep
// says.
func (c *Core) sweep(ctx context.Context, rows [][]string) (bool, error) {
	dropped := false
	var col *Colours
	for _, s := range planSweep(rows, c.now()) {
		if s.overdue {
			c.closeMarked(s.pane, true)
			continue
		}
		if s.pidKnown && c.OwnerRuns != nil && c.OwnerRuns(s.pid, s.owner) {
			continue
		}
		if _, err := c.Tmux.Run(ctx, s.args...); err != nil {
			if IsGone(err) {
				continue
			}
			return dropped, err
		}
		c.onFlag(s.pane, s.was, Idle, look{}, s.note, true)
		c.closeMarked(s.pane, s.was.closing) // after the flag went: the close reads it
		if col == nil {
			cc := c.colours(ctx)
			col = &cc
		}
		if err := c.rollUp(ctx, s.pane, *col); err != nil && !IsGone(err) {
			return true, err
		}
		dropped = true
	}
	if dropped {
		c.changed(ctx)
	}
	return dropped, nil
}

// changed tells the open panels, through Changed, that rows changed.
func (c *Core) changed(ctx context.Context) {
	if c.Changed != nil {
		c.Changed(ctx)
	}
}

// changedIf calls changed when read r found someone to tell.
func (c *Core) changedIf(ctx context.Context, r paneRead) {
	if r.panels {
		c.changed(ctx)
	}
}

// IsGone reports whether a tmux error says only that the target no longer
// exists: panes and windows close between two calls.
func IsGone(err error) bool {
	te, ok := errors.AsType[*tmux.Error](err)
	return ok && (strings.Contains(te.Stderr, "can't find") || strings.Contains(te.Stderr, "no such"))
}

// colours gives each thing the panel and the status show its colour of the
// theme's palette.
func (c *Core) colours(ctx context.Context) Colours { return ColoursOf(theme.Read(ctx, c.Tmux)) }

// ColoursOf gives each thing its colour of palette p.
func ColoursOf(p theme.Palette) Colours {
	return Colours{
		NeedsYou: p.Red, Done: p.Green, Failed: p.Peach, Working: p.Blue, Jobs: p.Yellow, Dim: p.Overlay1,
		Role: p.Mauve, Repo: p.Teal, Agent: p.Mauve,
		Move: p.Pink, Branch: p.Teal, Session: p.Lavender, Warm: p.Peach, Cold: p.Red,
		Effort: [EffortLevels]string{p.Overlay0, p.Overlay2, p.Yellow, p.Peach, p.Red},
	}
}

// Status sweeps, then renders the counts into @attention_status and
// redraws every client's status bar.
func (c *Core) Status(ctx context.Context) error {
	return c.status(ctx, c.colours(ctx))
}

func (c *Core) status(ctx context.Context, col Colours) error {
	out, err := c.Tmux.Output(ctx, c.scanArgs()...)
	if err != nil {
		return err
	}
	rows, clients := parseScan(out)
	dropped, err := c.sweep(ctx, rows)
	if err != nil {
		return err
	}
	if dropped {
		// The counts are of the flags the sweep left.
		if out, err = c.Tmux.Output(ctx, c.scanArgs()...); err != nil {
			return err
		}
		rows, clients = parseScan(out)
	}
	return c.render(ctx, rows, clients, col, nil)
}

// settle follows a change of pane's flag: write, the change, runs with a
// scan after it, and the scan gives the pane's window its flag (rollUp)
// and the counts (Status), in one more call. wrote is false when write
// failed. When it is true, the caller does what follows the change also
// beside an error: a retry finds the flag set, and does none of it.
func (c *Core) settle(ctx context.Context, pane string, write []string, r paneRead) (wrote bool, err error) {
	out, err := c.Tmux.Output(ctx, slices.Concat(write, []string{";"}, c.scanArgs())...)
	if err != nil {
		return false, err
	}
	rows, clients := parseScan(out)
	dropped, err := c.sweep(ctx, rows)
	if err != nil {
		return true, err
	}
	if dropped {
		// The roll-up and the counts are of the flags the sweep left.
		if err := c.rollUp(ctx, pane, r.col); err != nil && !IsGone(err) {
			return true, err
		}
		return true, c.status(ctx, r.col)
	}
	return true, c.render(ctx, rows, clients, r.col, windowRollUp(rows, pane, r.col))
}

// render writes the counts of the scan's rows into @attention_status,
// with the commands after it, and redraws every client's status bar.
func (c *Core) render(ctx context.Context, rows [][]string, clients []string, col Colours, after []string) error {
	// Status goes before any window roll-up so a window that closed between
	// the scan and this call cannot abort the global status update.
	args := append([]string{"set-option", "-g", "@attention_status", RenderStatus(countRows(rows), col), ";"}, after...)
	for _, name := range clients {
		args = append(args, ";", "refresh-client", "-S", "-t", name)
	}
	err := c.runAll(ctx, args)
	if !IsGone(err) {
		return err
	}
	// tmux stops at the first target that is gone, a window or a client that
	// detached since the scan: the clients after it still redraw.
	for _, name := range clients {
		_, _ = c.Tmux.Run(ctx, "refresh-client", "-S", "-t", name)
	}
	return nil
}
