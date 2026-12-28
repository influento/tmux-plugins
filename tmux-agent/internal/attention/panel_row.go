package attention

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/draw"
)

// PickRow is one item of the panel: a label (a session's name, a group's
// title) the cursor steps over, a window, or a pane of a split window.
type PickRow struct {
	Label   string      // a label's text; "" on the other rows
	Session string      // the session the row is in
	Window  string      // the window's name
	Target  string      // what switch-client takes: "=name:", "=name:index" or "=name:index.pane"
	Kill    string      // what ctrl-x kills; "" for nothing
	Give    string      // what ctrl-g gives to another agent (a box name); "" for nothing
	Also    []string    // on an item's row, its other windows ("=name:index")
	Text    string      // line one, with colour escapes
	Labels  []LabelText // line two left: stable labels joined by " · "
	Right   []LabelText // line two right: live indicators right-aligned, joined by " "
	Details []string    // extra lines shown only when Open (model+tokens, cut name, jobs, procs)
	// Key names the row across reloads, as its target does not: the
	// panel's join renumbers its window's panes. tmux's id of the pane
	// the row stands for, of the window for a split window's row; "" for
	// a label. A window in two sessions or
	// more has a row in each: its keys then start with the session's id
	// ("$1:@2", "$1:@2.%3"). tmux takes it as a target.
	Key string
	// Keys also name the row: on a task's row, its other panes' keys,
	// as the pane it stands for changes with the flags; on a window's row
	// that stands for one pane, the window's id.
	Keys []string
	// Open is the cursor's row: it shows details below line two (or for a
	// plain window, its wrapped name).
	Open bool
	// opened is line one as an open plain window shows it; "" for Text.
	opened       string
	cutName      string // full name when line one cut it, shown in open details
	cutNameStyle string // ANSI style of cutName
	indent       int    // the column line two starts at
	endGap       int    // right margin of line two (matches line one's endGap on agent rows)
	width        int    // the columns of a row
	dimText      string // the dim colour escape, for line two
}

// Named reports whether key names the row.
func (r PickRow) Named(key string) bool {
	return key != "" && (r.Key == key || slices.Contains(r.Keys, key))
}

// paneKey is the key of the row that stands for r's pane, windowKey of
// the row of its window (see PickRow.Key).
func (r Row) paneKey() string {
	if r.Linked {
		return r.windowKey() + "." + r.Pane
	}
	return r.Pane
}

func (r Row) windowKey() string {
	if r.Linked {
		return r.SessionID + ":" + r.WindowID
	}
	return r.WindowID
}

// IsLabel reports whether the row is a label, not a place to go.
func (r PickRow) IsLabel() bool { return r.Label != "" }

// Display is the row as the panel shows it: line one, line two (stable
// left, live right-aligned) when either side is non-empty, and when open
// the detail lines below line two. Lines one and two never change when an
// agent row opens.
func (r PickRow) Display() string {
	text := r.Text
	if r.Open {
		text = cmp.Or(r.opened, text)
	}
	left, leftCol := joinLabels(r.Labels, labelSep, r.dimText)
	right, rightCol := joinLabels(r.Right, " ", r.dimText)
	pad := strings.Repeat(" ", r.indent)
	out := text
	leftCut := false
	room := max(r.width-r.endGap-r.indent, 1)
	if left != "" || right != "" {
		switch {
		case right == "":
			leftCut = draw.Width(left) > room
			out += "\n" + pad + coloured(draw.Cut(left, room), leftCol)
		case left == "":
			gap := max(room-draw.Width(right), 0)
			out += "\n" + pad + strings.Repeat(" ", gap) + coloured(right, rightCol)
		default:
			rLen := draw.Width(right)
			leftRoom := room - rLen - 1
			if leftRoom <= 0 {
				leftCut = true
				gap := max(room-rLen, 0)
				out += "\n" + pad + strings.Repeat(" ", gap) + coloured(right, rightCol)
			} else {
				leftCut = draw.Width(left) > leftRoom
				shownLeft := draw.Cut(left, leftRoom)
				lLen := draw.Width(shownLeft)
				gap := max(room-lLen-rLen, 1)
				out += "\n" + pad + coloured(shownLeft, leftCol) + strings.Repeat(" ", gap) + coloured(right, rightCol)
			}
		}
	}
	if r.Open && leftCut {
		lines, at := wrap(left, room, room), 0
		runes := []rune(left)
		var b strings.Builder
		for i, l := range lines {
			for i > 0 && at < len(runes) && runes[at] == ' ' {
				at++
			}
			b.WriteString("\n" + pad + coloured(l, leftCol[min(at, len(leftCol)):]))
			at += utf8.RuneCountInString(l)
		}
		out += b.String()
	}
	if r.Open && len(r.Details) > 0 {
		out += "\n" + pad + strings.Join(r.Details, "\n"+pad)
	}
	return out
}

// LabelText is a segment on line two: Colour is an escape, "" for dim.
type LabelText struct {
	Text, Colour string
}

// labelSep goes between two labels on line two's left side.
const labelSep = " · "

// joinLabels joins labels with sep, returning the plain text and each
// rune's colour escape.
func joinLabels(labels []LabelText, sep, dim string) (text string, colours []string) {
	add := func(s, colour string) {
		text += s
		for range utf8.RuneCountInString(s) {
			colours = append(colours, colour)
		}
	}
	for _, l := range labels {
		if l.Text == "" {
			continue
		}
		if text != "" {
			add(sep, dim)
		}
		add(l.Text, cmp.Or(l.Colour, dim))
	}
	return text, colours
}

// The keys of the rows that stand for no window or pane start with one of
// these; what follows is the box or the schedule.
const (
	boxKey      = "box:"
	ScheduleKey = "schedule:"
)

// NoPlace reports whether a row's key or target names no place a client
// can go to.
func NoPlace(key string) bool {
	return strings.HasPrefix(key, boxKey) || strings.HasPrefix(key, ScheduleKey)
}

// windowTargets maps the ids of the rows' windows to what switch-client
// takes.
func windowTargets(rows []Row) map[string]string {
	out := map[string]string{}
	for _, r := range rows {
		if r.WindowID != "" && out[r.WindowID] == "" {
			win, _, _ := strings.Cut(r.Target, ".")
			out[r.WindowID] = "=" + win
		}
	}
	return out
}
