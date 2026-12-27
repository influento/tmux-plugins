package attention

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// SubagentGlyph marks a row's count of running subagents.
const SubagentGlyph = "⑂"

// runsTag is what runs below a row's agent, as the panel shows it after
// the name in the working colour: the count of its subagents, then of the
// agents it started, each kind by its mark (✳6); "" for none.
func runsTag(r Row, p Panel) string {
	var parts []string
	if r.Subagents > 0 {
		parts = append(parts, SubagentGlyph+strconv.Itoa(r.Subagents))
	}
	var kinds []string
	count := map[string]int{}
	for _, name := range r.Nested {
		if count[name] == 0 {
			kinds = append(kinds, name)
		}
		count[name]++
	}
	for _, name := range kinds {
		glyph := defaultGlyph
		if m, ok := p.Marks[name]; ok {
			glyph = m.Glyph
		}
		parts = append(parts, glyph+strconv.Itoa(count[name]))
	}
	return strings.Join(parts, " ")
}

// The context shares from which the panel warns: in the failed colour,
// then in the needs-you colour.
const (
	contextWarn     = 80
	contextCritical = 95
)

// gaugeOf is a row's context share as the panel shows it before the age,
// and its colour: dim, then warning near the limit; "" for unknown.
func gaugeOf(r Row, col Colours) (text, colour string) {
	if r.Context <= 0 {
		return "", ""
	}
	return strconv.Itoa(r.Context) + "%", col.OfShare(r.Context)
}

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

// maxModel is the longest name the model column shows; a longer one stays
// in the open row's details, as does that of a row with a role, whose role
// column takes the room: beside both, few names fit. A panel too narrow
// for a name of minName characters beside the column has no column.
const maxModel = 6

// modelCell is what the model column shows of a row; "" for nothing.
func modelCell(r Row, p Panel) string {
	if p.modelW == 0 || r.Role != "" || utf8.RuneCountInString(r.ModelName) > maxModel {
		return ""
	}
	return r.ModelName
}

// modelWidth is the width of the model column: the longest name it shows.
func modelWidth(rows []Row, p Panel) int {
	w := 0
	for _, r := range rows {
		if n := utf8.RuneCountInString(r.ModelName); r.Role == "" && n <= maxModel {
			w = max(w, n)
		}
	}
	if p.Width-endGap-ageW-1-shareW-leadLen-1-w-1 < minName {
		return 0
	}
	return w
}

// cellOf is a row of the table for an agent pane, named name: its flag,
// its agent's mark, its runs after the name, its role, model, context share
// and age.
func cellOf(r Row, name string, p Panel) cell {
	share, fg := gaugeOf(r, p.Col)
	return cell{
		move: r.Move, window: r.Window, dimName: r.Move != "", lead: " " + glyphOf(r, p.Col) + " " + markOf(r, p) + " ", leadLen: leadLen,
		name: name, tag: runsTag(r, p), role: r.Role, model: modelCell(r, p), modelFg: p.Col.OfEffort(r.Effort), share: share, shareFg: fg, age: ageOf(r),
		tokens: tokenCount(r.ContextTokens),
	}
}

// ownedMark leads the mark of an agent shown under its owner.
const ownedMark = "└"

// nestStep is how far each level of owners moves a row right.
const nestStep = 2

// nest is the cell with its mark moved in under its owner's, depth levels
// down: a └ before it, two more columns in for each level past the first.
func (c cell) nest(depth int, glyph, mark string) cell {
	if depth == 0 {
		return c
	}
	// └ under the owner's mark, the agent's mark under the owner's name.
	c.lead = " " + glyph + " " + strings.Repeat(" ", nestStep*(depth-1)) + ownedMark + " " + mark + " "
	c.leadLen = leadLen + nestStep*depth
	return c
}

// ageOf is a row's age as the table shows it: its flag's, or for an idle
// agent the time since its last flag.
func ageOf(r Row) string {
	switch st := State(r.State); {
	case st == Idle:
		return r.IdleAge
	case r.Age != "-":
		return r.Age
	}
	return ""
}

// leadLen is the width of a window row's lead: its flag, then its
// agent's mark and a space, as a terminal may draw a mark wider than its
// cell.
const leadLen = 5

// glyphOf is a row's flag in its colour; a space for none.
func glyphOf(r Row, col Colours) string {
	switch {
	case r.Failed:
		return ansiFg(col.Failed) + FailedGlyph + "\x1b[0m"
	case State(r.State) == NeedsYou:
		return ansiFg(col.NeedsYou) + "?\x1b[0m"
	case State(r.State) == Done:
		return ansiFg(col.Done) + "✓\x1b[0m"
	case State(r.State) == Working:
		return ansiFg(col.Working) + "●\x1b[0m"
	}
	return " "
}

// mark returns the mark of the agent a row runs, and whether it runs one.
func mark(r Row, p Panel) (AgentMark, bool) {
	for _, name := range []string{r.Agent, r.Command} {
		if m, ok := p.Marks[name]; ok && name != "" {
			return m, true
		}
	}
	if r.IsAgent || r.Agent != "" {
		return AgentMark{Glyph: defaultGlyph, Colour: p.Col.Agent}, true
	}
	return AgentMark{}, false
}

// markOf is a pane's agent mark in its colour; a space for none.
func markOf(r Row, p Panel) string {
	if m, ok := mark(r, p); ok {
		return ansiFg(m.Colour) + m.Glyph + "\x1b[0m"
	}
	return " "
}

// The table's columns at a row's right edge: the context share, a space
// and the age, endGap columns before the edge. The model column ends where
// they start; a row with a role has its role column there instead.
const (
	shareW = 4
	ageW   = 3
	roleW  = 11
	endGap = 2
)

// cell is one row of the table before layout.
type cell struct {
	lead           string // the flag and the mark, with colour escapes
	leadLen        int
	name           string
	bold, dimName  bool
	tag            string // after the name, in the working colour
	role           string
	model, modelFg string // the model's short name and its effort's colour; "" for none
	share, shareFg string // the context share and its colour; "" for none
	tokens         string // the tokens in context, which the open row shows for the model; "" for none
	age            string
	// move is the step of the move that takes the agent to a new session,
	// which shows below as window, the name it takes along; "" for none.
	move, window string
}

// moveMark marks the new session of a move.
const moveMark = "↻"

// moveLine is the line of the new session of the cell's move, under the
// old one's: its mark under the agent's, its name, and the step at the
// right edge.
func (c cell) moveLine(p Panel) string {
	in := c.leadLen - 2 // under the agent's mark
	room := max(p.Width-endGap-in-nestStep-2-utf8.RuneCountInString(c.move)-1, 1)
	return "\n" + strings.Repeat(" ", in) + ansiFg(p.Col.Move) + ownedMark + " " + moveMark + " " +
		padRight(truncEllipsis(c.window, room), room) + " " + c.move + "\x1b[0m"
}

// render lays the cell out. Line one stays identical when the row opens;
// model details, tokens and a cut name appear below line two.
func (c cell) render(p Panel) PickRow {
	return c.layout(p)
}

// layout lays the cell out: the lead, the name and its tag, then in their
// columns the role or the model (blank for neither), the share and the age.
// A name too long for its column is cut with an ellipsis in place so the
// columns never move to a line of their own.
func (c cell) layout(p Panel) PickRow {
	start := max(p.Width-endGap-ageW-1-shareW, c.leadLen+4) // where the share starts
	modelArea := 0
	if p.modelW > 0 && c.role == "" {
		modelArea = p.modelW + 1
	}
	area := max(start-c.leadLen-1-modelArea, 0) // the name's, and the role's, after a space
	nameArea := area
	if c.role != "" {
		nameArea = max(area-roleW-1, 0)
	}
	tagLen, tag := 0, ""
	if c.tag != "" {
		tagLen = utf8.RuneCountInString(c.tag) + 1
		tag = " " + ansiFg(p.Col.Working) + c.tag + "\x1b[0m"
	}
	style := ""
	switch {
	case c.bold:
		style = "\x1b[1m"
	case c.dimName:
		style = ansiFg(p.Col.Dim)
	}
	right := ""
	if c.share != "" || c.age != "" {
		right = ansiFg(c.shareFg) + padLeft(c.share, shareW) + "\x1b[0m " + ansiFg(p.Col.Dim) + padLeft(c.age, ageW) + "\x1b[0m"
	}
	role := ""
	if c.role != "" {
		role = " " + ansiFg(p.Col.Role) + padRight(truncEllipsis(c.role, roleW), roleW) + "\x1b[0m"
	}
	model := ""
	if c.model != "" {
		model = ansiFg(c.modelFg) + padRight(c.model, p.modelW) + "\x1b[0m"
	}
	row := PickRow{indent: c.leadLen + 1, endGap: endGap, width: p.Width, dimText: ansiFg(p.Col.Dim)}
	cols := role
	if model != "" || right != "" {
		if model == "" {
			cols += strings.Repeat(" ", modelArea)
		} else {
			cols += " " + model
		}
		cols += right
	}
	colour := func(s string) string { return style + s + "\x1b[0m" }
	shown := func(name string) string { return colour(highlight(name, p.Words)) }
	nameLen := utf8.RuneCountInString(c.name)
	name := c.name
	if nameLen+tagLen > nameArea {
		avail := max(nameArea-tagLen, 1)
		name = truncEllipsis(c.name, avail)
		if name != c.name {
			row.cutName = c.name
			row.cutNameStyle = style
		}
	}
	shownLen := utf8.RuneCountInString(name)
	row.Text = c.lead + " " + shown(name) + tag
	if cols != "" {
		row.Text += strings.Repeat(" ", max(nameArea-shownLen-tagLen, 0)) + cols
	}
	if c.move != "" {
		row.Text += c.moveLine(p)
	}
	return row
}

// minName is how much of a name a row keeps before its right part is cut.
const minName = 14

// line lays out line one of a window without an agent: the lead, the name
// (in colour nameFg, "" for the default) and, at the row's right edge, the
// right part dim. The right part gives way first, down to minName
// characters of the name; then the name.
func line(lead string, leadLen int, name, nameFg, right string, p Panel) PickRow {
	nameLen, rightLen := utf8.RuneCountInString(name), utf8.RuneCountInString(right)
	wholeRight := right
	room := p.Width - leadLen - 1 // after the lead and a space
	nameRoom := max(room, 1)      // the name's on a line of its own
	if right != "" {
		if maxRight := room - min(nameLen, minName) - 1; rightLen > maxRight {
			right = truncEllipsis(right, max(maxRight, 0))
			rightLen = utf8.RuneCountInString(right)
		}
		if right != "" {
			room -= rightLen + 1
		}
	}
	shown := truncEllipsis(name, max(room, 1))
	shownLen := utf8.RuneCountInString(shown)
	colour := func(s string) string {
		s = nameFg + s
		if nameFg != "" {
			s += "\x1b[0m"
		}
		return s
	}
	tail := func(right string) string {
		if right == "" {
			return ""
		}
		return ansiFg(p.Col.Dim) + right + "\x1b[0m"
	}
	row := PickRow{indent: leadLen + 1, width: p.Width, dimText: ansiFg(p.Col.Dim)}
	row.Text = lead + " " + colour(highlight(shown, p.Words))
	if right != "" {
		row.Text += strings.Repeat(" ", max(room-shownLen, 0)+1) + tail(right)
	}
	if shown == name {
		return row
	}
	// Open, the right part goes on a line below the name, at the row's
	// right edge.
	row.opened = lead + " " + wrapped(name, nameRoom, row.indent, p.Words, colour)
	if wholeRight != "" {
		right := truncEllipsis(wholeRight, max(p.Width-row.indent, 0))
		row.opened += "\n" + strings.Repeat(" ", max(p.Width-utf8.RuneCountInString(right), row.indent)) + tail(right)
	}
	return row
}
