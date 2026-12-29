package attention

import (
	"fmt"
	"strconv"
	"strings"
	"time"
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

// look is what a flag is besides its state: failed (done), and whether
// its turn goes on.
type look struct{ failed, goesOn bool }

// name is a flag's name with its look: failed for a failed done, else
// the state's.
func (lk look) name(s State) string {
	if s == Done && lk.failed {
		return "failed"
	}
	return s.String()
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

// PastDeadline reports whether the OptClosing mark at (unix ms) is
// CloseDeadline old at now.
func PastDeadline(at string, now time.Time) bool {
	ms, err := strconv.ParseInt(at, 10, 64)
	return err == nil && now.Sub(time.UnixMilli(ms)) >= CloseDeadline
}

// goneNote is the note the list shows for a flag the sweep dropped.
func goneNote(st, owner string) string { return st + " · " + owner + " exited" }

// OptUnread holds, on a pane, the flag it had before a turn that is not
// the user's, when the user still has to look: a done flag nobody saw yet,
// or a needs-you nobody answered yet. Its time in unix milliseconds, then
// unreadNeedsYou, "1" for a failed done, else "0", then its reason. Seen
// drops a done.
const OptUnread = "@attention_unread"

// unreadNeedsYou marks a needs-you flag in OptUnread.
const unreadNeedsYou = "n"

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

// The context shares from which the panel warns: in the failed colour,
// then in the needs-you colour.
const (
	contextWarn     = 80
	contextCritical = 95
)

// OfShare is the colour of a context share, in percent.
func (c Colours) OfShare(percent int) string {
	switch {
	case percent >= contextCritical:
		return c.NeedsYou
	case percent >= contextWarn:
		return c.Failed
	}
	return c.Dim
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
