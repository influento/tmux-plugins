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
package attention

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

// State is a pane's flag.
type State string

// The states, by rank.
const (
	Idle     State = ""
	NeedsYou State = "needs-you"
	Done     State = "done"
	Working  State = "working"
)

// ParseState reads a state as tmux options and the command line spell it.
func ParseState(s string) (State, bool) {
	switch st := State(s); st {
	case NeedsYou, Done, Working:
		return st, true
	}
	return Idle, false
}

// The ranks of what has no flag, after State.Rank's of the flags.
const (
	rankIdleAgent = 3 // an idle agent, or a pane whose flag a sweep dropped
	rankPlainPane = 4 // a pane with no agent
	rankNone      = 9 // no flag to rank by: after every other rank
)

// Rank orders states: lower needs the user sooner.
func (s State) Rank() int {
	switch s {
	case NeedsYou:
		return 0
	case Done:
		return 1
	case Working:
		return 2
	}
	return rankNone
}

// Glyph is the mark the status bar, borders and pickers show.
func (s State) Glyph() string {
	switch s {
	case NeedsYou:
		return "?"
	case Done:
		return "✓"
	case Working:
		return "●"
	}
	return " "
}

// String is the state's name; idle for no flag.
func (s State) String() string {
	if s == Idle {
		return "idle"
	}
	return string(s)
}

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

// FlagChange is a change of a pane's flag, for Core.OnFlag.
type FlagChange struct {
	Pane string
	// From and To are the flag before and after, as Look names them.
	From, To string
	Reason   string
	// Info is what Core.EventFormat gave for the pane before the change.
	Info string
	// Swept tells that the sweep dropped the flag: its owner is gone.
	Swept bool
}

// onFlag tells OnFlag of a change of pane's flag, read as r before it.
func (c *Core) onFlag(pane string, r paneRead, to State, toLook look, reason string, swept bool) {
	if c.OnFlag != nil {
		c.OnFlag(FlagChange{Pane: pane, From: r.lk.name(r.st), To: toLook.name(to), Reason: reason, Info: r.info, Swept: swept})
	}
}

// name is a flag's name with its look: failed for a failed done, else
// the state's.
func (lk look) name(s State) string {
	if s == Done && lk.failed {
		return "failed"
	}
	return s.String()
}

func (c *Core) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Flag is a state as a program sets it.
type Flag struct {
	State  State
	Reason string
	Owner  string // the command the flag lives with; empty for none
	Quiet  bool   // no notification
	// Failed marks a done flag as a run that failed. It is still done: seen
	// clears it and it ranks as done; it only looks different.
	Failed bool
	// GoesOn marks the flag of a turn that background work the agent will
	// wake on holds: it looks as its state does, but a waiter (OptWait)
	// keeps waiting and a window marked to close (OptClosing) stays open,
	// until a flag without it.
	GoesOn bool
	// At is when the flag was set; now when zero.
	At time.Time
	// Unset are pane options that go when the state changes, in the same
	// tmux command: a flag that is not set leaves them.
	Unset []string
}

// FailedGlyph marks a failed done flag where done shows its own glyph.
const FailedGlyph = "✗"

// JobsGlyph leads the label of the background jobs that run in a pane,
// and JobsToken is its token, their count, which the panel colours by.
const (
	JobsGlyph = "⧗"
	JobsToken = "jobs"
)

// FailedPrefix starts the reason of a run that failed: "failed: exit 3".
const FailedPrefix = "failed: "

// sep separates fields in tmux formats. A tab would do, but reasons and
// names are free text.
const sep = "\x1f"

// split cuts a formatted line into n fields; missing ones are empty.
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

// OptAtMs is when the pane's flag was set, unix milliseconds: beside
// @attention_at, whole seconds, which an end in the flag's second before
// it cannot be told from.
const OptAtMs = "@attention_at_ms"

// OptIdleAt is when the pane's last flag was set, unix seconds: an idle
// agent's age counts from it.
const OptIdleAt = "@attention_idle_at"

// OptGoesOn marks a pane's flag as one whose turn goes on (Flag.GoesOn).
const OptGoesOn = "@attention_goes_on"

// OptWait holds, on a pane, the tmux wait-for channel of a program that
// waits for the pane's turn to end (tmux-agent send --wait). The flag's
// next change to anything but working signals it, once.
const OptWait = "@attention_wait"

// OptAfterTurn holds, on a busy pane (working, or waiting on the user),
// the reason of a needs-you flag that waits for the turn's end: the flag
// set to done, or cleared. OptAfterTurnOwner holds its owner. It is set
// after that end's own flag, which signals a waiting program first.
const (
	OptAfterTurn      = "@attention_after_turn"
	OptAfterTurnOwner = "@attention_after_turn_owner"
)

// OptClosing marks a pane whose window closes at the end of its turn: its
// agent asked to close its own window, and closing it at once would kill
// the agent mid-turn. It holds the ask's time, unix ms, then the start of
// each later turn: a turn the user starts long after the ask (an answer to
// what the last turn asked) is no turn that never ends. The flag's change
// to done, or from busy to cleared, closes the window, and so does a sweep
// that drops its flag; a needs-you keeps it open for the user.
const OptClosing = "@attention_closing"

// CloseDeadline is how long after the ask, or the start of a later turn,
// a sweep closes a marked window whose turn never ended, unless it waits
// on the user.
const CloseDeadline = 10 * time.Minute

// OptUnread holds, on a pane, the flag it had before a turn that is not
// the user's, when the user still has to look: a done flag nobody saw yet,
// or a needs-you nobody answered yet. Its time in unix milliseconds, then
// unreadNeedsYou, "1" for a failed done, else "0", then its reason. Seen
// drops a done.
const OptUnread = "@attention_unread"

// unreadNeedsYou marks a needs-you flag in OptUnread.
const unreadNeedsYou = "n"

// KeepUnreadArgs is the tmux command that keeps pane's done or needs-you
// flag in OptUnread; it keeps none for a pane with another flag or none.
func KeepUnreadArgs(pane string) []string {
	return []string{
		"set-option", "-pF", "-t", pane, OptUnread,
		"#{?#{==:#{@attention}," + string(Done) + "},#{" + OptAtMs + "} #{?@attention_failed,1,0} #{@attention_reason}," +
			"#{?#{==:#{@attention}," + string(NeedsYou) + "},#{" + OptAtMs + "} " + unreadNeedsYou + " #{@attention_reason},}}",
	}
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
	at, rest, _ := strings.Cut(f[1], " ")
	mark, reason, _ := strings.Cut(rest, " ")
	ms, err := strconv.ParseInt(at, 10, 64)
	cur := State(f[0])
	if err != nil || cur != Idle && (mark != unreadNeedsYou || cur != Done) {
		_, err := c.Tmux.Run(ctx, "set-option", "-pu", "-t", pane, OptUnread)
		return "", "", false, err
	}
	flag := Flag{
		State:  Done,
		Reason: reason,
		Owner:  owner,
		Quiet:  true,
		Failed: mark == "1",
		At:     time.UnixMilli(ms),
		Unset:  []string{OptUnread},
	}
	if mark == unreadNeedsYou {
		flag.State = NeedsYou
	}
	_, changed, err := c.Set(ctx, pane, flag)
	if err == nil && !changed {
		_, err = c.Tmux.Run(ctx, "set-option", "-pu", "-t", pane, OptUnread)
	}
	return flag.State, reason, err == nil, err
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

// look is what a flag is besides its state: failed (done), and whether
// its turn goes on.
type look struct{ failed, goesOn bool }

// paneRead is a pane's flag as read reads it, with what a change of it
// needs besides.
type paneRead struct {
	st      State
	reason  string
	lk      look
	wait    string // its waiter
	closing bool   // OptClosing
	// The needs-you flag that waits for the turn's end (OptAfterTurn), and
	// its owner.
	afterTurn, afterTurnOwner string
	panels                    bool // Changed has someone to tell (ChangedGuard)
	col                       Colours
	info                      string // what EventFormat gave
}

// The fields of read's line of a pane, by their place in it.
// readInfo stays last: Core.EventFormat can hold sep.
const (
	readState = iota
	readReason
	readFailed
	readWait
	readGoesOn
	readClosing
	readAfterTurn
	readAfterTurnOwner
	readChangedGuard
	readTheme
	readInfo
	readFields // how many there are
)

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
	f := split(out, readFields)
	return paneRead{
		st:             State(f[readState]),
		reason:         f[readReason],
		lk:             look{failed: f[readFailed] == "1", goesOn: f[readGoesOn] == "1"},
		wait:           f[readWait],
		closing:        f[readClosing] != "",
		afterTurn:      f[readAfterTurn],
		afterTurnOwner: f[readAfterTurnOwner],
		panels:         c.ChangedGuard == "" || f[readChangedGuard] != "",
		col:            ColoursOf(theme.Parse(f[readTheme])),
		info:           f[readInfo],
	}, nil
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

// signalArgs wake the waiter of a pane whose flag changed to s, unless
// the turn goes on.
func signalArgs(pane, wait string, s State, goesOn bool) []string {
	if wait == "" || s == Working || goesOn {
		return nil
	}
	return []string{"set-option", "-pu", "-t", pane, OptWait, ";", "wait-for", "-S", wait, ";"}
}

// Mark is what a tmux format draws for a flag: its glyph in its colour and
// a space, or nothing for idle. Every pane keeps its own in @attention_mark
// and every window its roll-up's in @attention_win_mark, so tmux.conf draws
// the flags without knowing them.
func Mark(s State, failed bool, col Colours) string {
	glyph := s.Glyph()
	var colour string
	switch {
	case s == Done && failed:
		glyph, colour = FailedGlyph, col.Failed
	case s == Done:
		colour = col.Done
	case s == NeedsYou:
		colour = col.NeedsYou
	case s == Working:
		colour = col.Working
	default:
		return ""
	}
	return "#[fg=" + colour + "]" + glyph + " "
}

// optArgs sets an option at scope (-p or -w), or unsets it when value is
// empty. Like every *Args helper it ends with a separator; runAll drops the
// last one.
func optArgs(scope, target, name, value string) []string {
	if value == "" {
		return []string{"set-option", scope + "u", "-t", target, name, ";"}
	}
	return []string{"set-option", scope, "-t", target, name, value, ";"}
}

func one(b bool) string {
	if b {
		return "1"
	}
	return ""
}

// markArgs sets a pane's failed and goes-on marks and its drawn mark for
// a flag.
func markArgs(pane string, s State, lk look, col Colours) []string {
	return slices.Concat(optArgs("-p", pane, "@attention_failed", one(lk.failed)),
		optArgs("-p", pane, OptGoesOn, one(lk.goesOn)),
		optArgs("-p", pane, "@attention_mark", Mark(s, lk.failed, col)))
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
	cur, reason, lk, wait := r.st, r.reason, r.lk, r.wait
	want := look{failed: f.Failed, goesOn: f.GoesOn}
	if cur == f.State {
		if reason == f.Reason && lk == want {
			return cur, false, nil
		}
		args := []string{"set-option", "-p", "-t", pane, "@attention_reason", f.Reason}
		if lk == want {
			if _, err := c.Tmux.Run(ctx, args...); err != nil {
				return cur, false, err
			}
			c.changedIf(ctx, r)
			return cur, false, nil
		}
		ends := lk.goesOn && !want.goesOn // the turn the flag stood for ends here
		if sig := signalArgs(pane, wait, f.State, !ends); sig != nil {
			args = append(append(args, ";"), sig[:len(sig)-1]...)
		}
		// The look changed, and with it the window's and the counts.
		wrote, err := c.settle(ctx, pane, append(markArgs(pane, f.State, want, r.col), args...), r)
		if !wrote {
			return cur, false, err
		}
		c.onFlag(pane, r, f.State, want, f.Reason, false)
		c.changedIf(ctx, r)
		if ends && f.State == Done {
			c.closeMarked(pane, r.closing)
		}
		return cur, false, err
	}
	now := f.At
	if now.IsZero() {
		now = c.now()
	}
	args := []string{
		"set-option", "-p", "-t", pane, "@attention", string(f.State), ";",
		"set-option", "-p", "-t", pane, "@attention_reason", f.Reason, ";",
		"set-option", "-p", "-t", pane, "@attention_at", strconv.FormatInt(now.Unix(), 10), ";",
		"set-option", "-p", "-t", pane, OptAtMs, strconv.FormatInt(now.UnixMilli(), 10), ";",
		"set-option", "-pu", "-t", pane, "@attention_gone", ";",
	}
	args = append(args, markArgs(pane, f.State, want, r.col)...)
	if f.State == Working && r.closing {
		// Before the sweep that Status runs below.
		args = append(args, "set-option", "-p", "-t", pane, OptClosing, strconv.FormatInt(now.UnixMilli(), 10), ";")
	}
	for _, o := range f.Unset {
		args = append(args, "set-option", "-pu", "-t", pane, o, ";")
	}
	if f.Owner != "" {
		args = append(args, "set-option", "-p", "-t", pane, "@attention_owner", f.Owner)
	} else {
		args = append(args, "set-option", "-pu", "-t", pane, "@attention_owner")
	}
	if sig := signalArgs(pane, wait, f.State, f.GoesOn); sig != nil {
		args = append(append(args, ";"), sig[:len(sig)-1]...)
	}
	wrote, err := c.settle(ctx, pane, args, r)
	if !wrote {
		return cur, false, err
	}
	c.onFlag(pane, r, f.State, want, f.Reason, false)
	c.changedIf(ctx, r)
	if !f.Quiet && (f.State == NeedsYou || f.State == Done) && c.Notify != nil {
		c.Notify(pane, f.State)
	}
	if f.State == Done {
		c.closeMarked(pane, r.closing && !f.GoesOn)
		return cur, true, errors.Join(err, c.afterTurn(ctx, pane, r))
	}
	return cur, true, err
}

// unflagArgs unsets a pane's flag options. The time the flag was set
// stays in @attention_idle_at: for a done flag, when the turn ended.
func unflagArgs(pane string) []string {
	args := []string{"set-option", "-pF", "-t", pane, OptIdleAt, "#{@attention_at}", ";"}
	for _, o := range []string{"@attention", "@attention_reason", "@attention_at", OptAtMs, "@attention_owner", "@attention_failed", OptGoesOn, "@attention_mark"} {
		args = append(args, "set-option", "-pu", "-t", pane, o, ";")
	}
	return args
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
	if err != nil || (r.st == Idle && !r.lk.goesOn) {
		return err
	}
	goesOn := r.lk.goesOn && !ends
	args := append(unflagArgs(pane), signalArgs(pane, r.wait, Idle, goesOn)...)
	if goesOn {
		args = append(args, "set-option", "-p", "-t", pane, OptGoesOn, "1", ";")
	}
	args = append(args, "set-option", "-pu", "-t", pane, "@attention_gone")
	wrote, err := c.settle(ctx, pane, args, r)
	if !wrote {
		return err
	}
	if r.st != Idle {
		c.onFlag(pane, r, Idle, look{}, "", false)
		c.changedIf(ctx, r)
	}
	if (r.st != Done || r.lk.goesOn) && !goesOn {
		// After the flag went: the close reads it.
		c.closeMarked(pane, r.closing)
	}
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

// paneFlags is the format rollUpArgs reads, one line per pane.
const paneFlags = "#{@attention}" + sep + "#{@attention_failed}"

// rollUp sets the flag of the window that holds pane from its panes' flags.
func (c *Core) rollUp(ctx context.Context, pane string, col Colours) error {
	out, err := c.Tmux.Output(ctx, "list-panes", "-t", pane, "-F", paneFlags)
	if err != nil {
		return err
	}
	return c.runAll(ctx, rollUpArgs(pane, lines(out), col))
}

// rollUpArgs sets a window's flag to the highest-ranked flag of its panes
// (paneFlags lines), marks it failed when that flag is done and one of its
// done panes failed, and sets its drawn mark.
func rollUpArgs(window string, panes []string, col Colours) []string {
	best, failed := Idle, false
	for _, l := range panes {
		f := split(l, 2)
		st := State(f[0])
		if st != Idle && st.Rank() < best.Rank() {
			best = st
		}
		failed = failed || (st == Done && f[1] == "1")
	}
	failed = failed && best == Done
	return slices.Concat(
		optArgs("-w", window, "@attention_win", string(best)),
		optArgs("-w", window, "@attention_win_failed", one(failed)),
		optArgs("-w", window, "@attention_win_mark", Mark(best, failed, col)),
	)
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

// The fields of a scan's line of a pane, by their place in it: what the
// sweep needs, then its window and its flag's look, for a roll-up, the
// counts and the event log. scanInfo stays last: Core.EventFormat can
// hold sep.
const (
	scanPaneID = iota
	scanState
	scanOwner
	scanCommand
	scanWait
	scanPID
	scanClosing
	scanWindowID
	scanFailed
	scanGoesOn
	scanInfo
	scanFields // how many there are
)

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

// The kinds of a scan's lines, its first field.
const (
	scanPane   = "P"
	scanClient = "C"
)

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

// parseScan splits a scan's output into its panes' fields and its
// clients' names.
func parseScan(out string) (rows [][]string, clients []string) {
	for _, l := range lines(out) {
		kind, rest, _ := strings.Cut(l, sep)
		switch kind {
		case scanPane:
			rows = append(rows, split(rest, scanFields))
		case scanClient:
			clients = append(clients, rest)
		}
	}
	return rows, clients
}

// sweep drops the flags of the scan's rows whose owner is gone, as Sweep
// says.
func (c *Core) sweep(ctx context.Context, rows [][]string) (bool, error) {
	dropped := false
	var col *Colours
	// A window in two sessions, grouped or linked, is listed once in each.
	swept := map[string]bool{}
	for _, f := range rows {
		id, st, owner, cmd := f[scanPaneID], f[scanState], f[scanOwner], f[scanCommand]
		closing := f[scanClosing] != ""
		if closing && !swept[id] && State(st) != NeedsYou && c.pastDeadline(f[scanClosing]) {
			swept[id] = true
			c.closeMarked(id, true)
			continue
		}
		if st == "" || owner == "" || owner == cmd || swept[id] {
			continue
		}
		swept[id] = true
		if pid, err := strconv.Atoi(f[scanPID]); err == nil && c.OwnerRuns != nil && c.OwnerRuns(pid, owner) {
			continue
		}
		args := append(unflagArgs(id), signalArgs(id, f[scanWait], Idle, false)...)
		args = append(args, "set-option", "-p", "-t", id, "@attention_gone", goneNote(st, owner))
		if _, err := c.Tmux.Run(ctx, args...); err != nil {
			if IsGone(err) {
				continue
			}
			return dropped, err
		}
		was := paneRead{st: State(st), lk: look{failed: f[scanFailed] == "1", goesOn: f[scanGoesOn] == "1"}, info: f[scanInfo]}
		c.onFlag(id, was, Idle, look{}, goneNote(st, owner), true)
		c.closeMarked(id, closing) // after the flag went: the close reads it
		if col == nil {
			cc := c.colours(ctx)
			col = &cc
		}
		if err := c.rollUp(ctx, id, *col); err != nil && !IsGone(err) {
			return true, err
		}
		dropped = true
	}
	if dropped {
		c.changed(ctx)
	}
	return dropped, nil
}

// goneNote is the note the list shows for a flag the sweep dropped.
func goneNote(st, owner string) string { return st + " · " + owner + " exited" }

// pastDeadline reports whether the OptClosing mark at is CloseDeadline old.
func (c *Core) pastDeadline(at string) bool { return PastDeadline(at, c.now()) }

// PastDeadline reports whether the OptClosing mark at (unix ms) is
// CloseDeadline old at now.
func PastDeadline(at string, now time.Time) bool {
	ms, err := strconv.ParseInt(at, 10, 64)
	return err == nil && now.Sub(time.UnixMilli(ms)) >= CloseDeadline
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

// Colours are the theme colours of the counts and glyphs.
type Colours struct {
	NeedsYou, Done, Failed, Working, Dim string
	Jobs                                 string // the label of a pane's background jobs
	Role, Repo                           string // the panel's role column, its repository rules
	Agent                                string // the mark of an agent that has none of its own
	// The panel's line and labels of a move, a label's branch, and its
	// sessions' names.
	Move, Branch, Session string
	// A session kept warm for long, and one kept warm too long or no more.
	Warm, Cold string
	// Effort colours an agent's model by its effort, level 1 first.
	Effort [EffortLevels]string
}

// EffortLevels is how many levels of effort the panel tells apart. Each
// agent's adapter puts its own on that scale (Core.ModelParts).
const EffortLevels = 5

// OfEffort is the colour of an effort level; dim for one that is unknown.
func (c Colours) OfEffort(level int) string {
	if level < 1 || level > EffortLevels {
		return c.Dim
	}
	return c.Effort[level-1]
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

// Counts are the number of panes in each state. Done leaves out the
// failed ones, which Failed counts.
type Counts struct {
	NeedsYou, Done, Failed, Working int
}

// RenderStatus is the status-bar text for the counts: needs you, working,
// failed, done, then a separator; empty when nothing is flagged.
func RenderStatus(n Counts, col Colours) string {
	var b strings.Builder
	part := func(count int, colour, glyph string) {
		if count > 0 {
			fmt.Fprintf(&b, "#[fg=%s]%s %d  ", colour, glyph, count)
		}
	}
	part(n.NeedsYou, col.NeedsYou, NeedsYou.Glyph())
	part(n.Working, col.Working, Working.Glyph())
	part(n.Failed, col.Failed, FailedGlyph)
	part(n.Done, col.Done, Done.Glyph())
	if b.Len() > 0 {
		fmt.Fprintf(&b, "#[fg=%s]│", col.Dim)
	}
	return b.String()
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
	win := ""
	for _, f := range rows {
		if f[scanPaneID] == pane {
			win = f[scanWindowID]
		}
	}
	var roll []string
	if win != "" {
		var panes []string
		for _, f := range rows {
			if f[scanWindowID] == win {
				panes = append(panes, f[scanState]+sep+f[scanFailed])
			}
		}
		roll = rollUpArgs(win, panes, r.col)
	}
	return true, c.render(ctx, rows, clients, r.col, roll)
}

// render writes the counts of the scan's rows into @attention_status,
// with the commands after it, and redraws every client's status bar.
func (c *Core) render(ctx context.Context, rows [][]string, clients []string, col Colours, after []string) error {
	var n Counts
	// A window in two sessions, grouped or linked, is listed once in each.
	counted := map[string]bool{}
	for _, f := range rows {
		if counted[f[scanPaneID]] {
			continue
		}
		counted[f[scanPaneID]] = true
		switch State(f[scanState]) {
		case NeedsYou:
			n.NeedsYou++
		case Done:
			if f[scanFailed] == "1" {
				n.Failed++
			} else {
				n.Done++
			}
		case Working:
			n.Working++
		}
	}
	// Status goes before any window roll-up so a window that closed between
	// the scan and this call cannot abort the global status update.
	args := append([]string{"set-option", "-g", "@attention_status", RenderStatus(n, col), ";"}, after...)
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
