package attention

import (
	"cmp"
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// View is a layout of the panel's rows.
type View string

const (
	// TreeView lists each session's windows: agent windows first, then
	// the others, dim. The panel opens in it.
	TreeView View = "tree"
	// StateView lists only agents, grouped by their flag.
	StateView View = "state"
)

// Views are the panel's views in the order Tab steps through them.
var Views = []View{TreeView, StateView}

// AgentMark is how the panel shows which agent runs in a window: a glyph in
// the agent's colour.
type AgentMark struct {
	Glyph  string
	Colour string // #rrggbb
}

// defaultGlyph marks an agent that has no mark of its own.
const defaultGlyph = "◆"

// Panel is what the panel's rows depend on besides the panes.
type Panel struct {
	View      View
	Words     []string // the search query's words
	Current   string   // the client's session: its line marked ▾, the others ▸
	Width     int      // the columns of a row
	Col       Colours
	Marks     map[string]AgentMark // by agent name or command
	Detached  []DetachedBox        // boxes whose agent has exited, with processes left
	Schedules []PanelSchedule      // prompts that wait for their time
	Now       int64                // when the schedules were read, unix seconds
	modelW    int                  // the model column's width, 0 for no column
}

// SubagentGlyph marks a row's count of running subagents.
const SubagentGlyph = "⑂"

// ProcGlyph marks a row's count of non-agent processes running in its box.
const ProcGlyph = "▣"

// procMark leads the count: terminals draw ▣ wide over the next cell.
const procMark = ProcGlyph + " "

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
		text = or(r.opened, text)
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
			leftCut = len(leftCol) > room
			out += "\n" + pad + coloured(truncEllipsis(left, room), leftCol)
		case left == "":
			gap := max(room-len(rightCol), 0)
			out += "\n" + pad + strings.Repeat(" ", gap) + coloured(right, rightCol)
		default:
			rLen := len(rightCol)
			leftRoom := room - rLen - 1
			if leftRoom <= 0 {
				leftCut = true
				gap := max(room-rLen, 0)
				out += "\n" + pad + strings.Repeat(" ", gap) + coloured(right, rightCol)
			} else {
				leftCut = len(leftCol) > leftRoom
				shownLeft := truncEllipsis(left, leftRoom)
				lLen := utf8.RuneCountInString(shownLeft)
				gap := max(room-lLen-rLen, 1)
				out += "\n" + pad + coloured(shownLeft, leftCol) + strings.Repeat(" ", gap) + coloured(right, rightCol)
			}
		}
	}
	if r.Open && leftCut {
		lines, at := wrap(left, room, room), 0
		runes := []rune(left)
		for i, l := range lines {
			for i > 0 && at < len(runes) && runes[at] == ' ' {
				at++
			}
			out += "\n" + pad + coloured(l, leftCol[at:])
			at += utf8.RuneCountInString(l)
		}
	}
	if r.Open && len(r.Details) > 0 {
		for _, d := range r.Details {
			out += "\n" + pad + d
		}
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
		add(l.Text, or(l.Colour, dim))
	}
	return text, colours
}

// coloured is s, each character in its colour.
func coloured(s string, colours []string) string {
	var b strings.Builder
	last := ""
	for i, c := range []rune(s) {
		if colours[i] != last {
			if last != "" {
				b.WriteString("\x1b[0m")
			}
			last = colours[i]
			b.WriteString(last)
		}
		b.WriteRune(c)
	}
	return b.String() + "\x1b[0m"
}

// wrap cuts s into lines of at most first characters, then rest, each
// broken after the last '-' or space it has; one with none is cut at its
// width. A space at a break goes.
func wrap(s string, first, rest int) []string {
	r := []rune(s)
	var out []string
	for w := first; len(r) > w; w = rest {
		cut := w
		if r[w] != ' ' {
			for i := w; i > 0; i-- {
				if r[i-1] == '-' || r[i-1] == ' ' {
					cut = i
					break
				}
			}
		}
		out = append(out, strings.TrimRight(string(r[:cut]), " "))
		r = []rune(strings.TrimLeft(string(r[cut:]), " "))
	}
	return append(out, string(r))
}

// shownLineTwo splits a row's line two into its stable left side (git
// branch or shortened folder outside git, then other labels joined by
// " · ") and its live right side (warm/cold, jobs count ⧗N, processes
// count ▣N, right-aligned).
func shownLineTwo(r Row, p Panel) (left, right []LabelText) {
	col := p.Col
	var gitLabels, otherLabels []LabelText
	jobCount := len(r.Jobs)
	for _, l := range r.Labels {
		if v := l.Tokens[JobsToken]; v != "" {
			if jobCount == 0 {
				jobCount, _ = strconv.Atoi(v)
			}
			continue
		}
		s := l.Shown()
		if s == "" {
			continue
		}
		switch {
		case l.Tokens["branch"] != "" || l.Source == "git":
			gitLabels = append(gitLabels, LabelText{Text: s, Colour: ansiFg(col.Branch)})
		case strings.HasPrefix(s, handoffMark):
			otherLabels = append(otherLabels, LabelText{Text: s, Colour: ansiFg(col.Move)})
		default:
			otherLabels = append(otherLabels, LabelText{Text: s})
		}
	}
	if len(gitLabels) > 0 {
		left = append(left, gitLabels...)
	} else if r.IsAgent && r.Cwd != "" {
		home, _ := os.UserHomeDir()
		if dir := shortPath(r.Cwd, home); dir != "" {
			left = append(left, LabelText{Text: dir, Colour: ansiFg(col.Branch)})
		}
	}
	if r.HandoffIn != "" {
		left = append(left, LabelText{Text: handoffMark + r.HandoffIn, Colour: ansiFg(col.Move)})
	}
	left = append(left, otherLabels...)

	if r.WarmSince != 0 {
		right = append(right, warmLabel(r, col))
	}
	if jobCount > 0 {
		right = append(right, LabelText{Text: JobsGlyph + strconv.Itoa(jobCount), Colour: ansiFg(col.Jobs)})
	}
	if len(r.Procs) > 0 {
		right = append(right, LabelText{Text: procMark + strconv.Itoa(len(r.Procs)), Colour: ansiFg(col.Jobs)})
	}
	return left, right
}

// How long a session kept warm shows before it asks for the user's
// decision louder: it should stay warm only for a while.
const (
	warmLong     = 4 * 60 * 60
	warmTooLong  = 12 * 60 * 60
	warmMark     = "♨  " // two spaces: terminals draw ♨ wide over the next cell
	warmColdText = "cold"
	warmColdWhy  = " · "
)

// warmLabel tells that the row's idle session is warm, and for how long,
// or that it went cold, and why.
func warmLabel(r Row, col Colours) LabelText {
	switch {
	case r.Cold && r.ColdWhy != "":
		return LabelText{Text: warmColdText + warmColdWhy + r.ColdWhy, Colour: ansiFg(col.Cold)}
	case r.Cold:
		return LabelText{Text: warmColdText, Colour: ansiFg(col.Cold)}
	case r.WarmAge >= warmTooLong:
		return LabelText{Text: warmMark + Humanize(r.WarmAge), Colour: ansiFg(col.Cold)}
	case r.WarmAge >= warmLong:
		return LabelText{Text: warmMark + Humanize(r.WarmAge), Colour: ansiFg(col.Warm)}
	}
	return LabelText{Text: warmMark + Humanize(r.WarmAge)}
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

// tokenCount is a count of tokens as the open row shows it: 980, 9.5k,
// 142k, 1.2M; "" for none.
func tokenCount(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n < 1000:
		return strconv.FormatInt(n, 10)
	}
	v, unit := float64(n)/1e3, "k"
	if math.Round(v) >= 1000 {
		v, unit = float64(n)/1e6, "M"
	}
	if v < 9.95 { // one decimal, as long as it rounds below 10
		return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0") + unit
	}
	return strconv.FormatFloat(math.Round(v), 'f', 0, 64) + unit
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

// paneOf is a pane's index in its window and its row.
type paneOf struct {
	index int
	row   Row
}

// window is one window of the tree, its panes best first.
type window struct {
	session string
	index   int
	panes   []paneOf
}

func (w *window) best() Row { return w.panes[0].row }

// hasAgent reports whether a pane of the window runs an agent, has a flag,
// or had one a sweep dropped: the window shows in full, not dim.
func (w *window) hasAgent() bool {
	return slices.ContainsFunc(w.panes, func(p paneOf) bool { return p.row.Rank < 4 })
}

// busyPanes are the window's panes that run an agent or have a flag.
func (w *window) busyPanes() []paneOf {
	var out []paneOf
	for _, p := range w.panes {
		if p.row.Rank < 4 {
			out = append(out, p)
		}
	}
	return out
}

// task is the task a pane of the window is bound to, and its title.
func (w *window) task() (key, title string) {
	for _, p := range w.panes {
		if p.row.Task != "" {
			return p.row.Task, cmp.Or(p.row.TaskTitle, p.row.Task)
		}
	}
	return "", ""
}

// repo is the repository of the window's best pane that has one.
func (w *window) repo() string {
	for _, p := range w.panes {
		if r := p.row.Repo(); r != "" {
			return r
		}
	}
	return ""
}

// target is the window's switch-client target.
func (w *window) target() string { return "=" + w.session + ":" + strconv.Itoa(w.index) }

// RenderPickRows lays out the panel from List's rows (best first) and the
// sessions in tmux's order.
func RenderPickRows(rows []Row, sessions []string, p Panel) []PickRow {
	p.modelW = modelWidth(rows, p)
	if p.View == StateView {
		return renderState(rows, p)
	}
	return renderTree(rows, sessions, p)
}

// entry is one place of the tree: a window, or a task's windows as one
// item.
type entry struct {
	wins  []*window // one for a window; a task's, in index order
	title string    // a task's title; "" for a window
	repo  string
}

func (e entry) isItem() bool { return e.title != "" }

// renderTree lists the sessions, those with a flag first by their best
// rank. Under each, its agent windows, grouped by repository under a rule
// line when the session has two or more: a task's windows as one item
// row, first in their repository, then the others in index order. A
// split window lists its busy panes. Then the session's other windows,
// dim.
func renderTree(rows []Row, sessions []string, p Panel) []PickRow {
	wins := map[string][]*window{}
	byKey := map[string]*window{}
	rank := map[string]int{}
	for _, r := range rows {
		sess, rest, _ := strings.Cut(r.Target, ":")
		idx, pidx, _ := strings.Cut(rest, ".")
		pi, _ := strconv.Atoi(pidx) // tmux prints numbers
		key := sess + ":" + idx
		w, ok := byKey[key]
		if !ok {
			i, _ := strconv.Atoi(idx)
			w = &window{session: sess, index: i}
			byKey[key] = w
			wins[sess] = append(wins[sess], w)
		}
		w.panes = append(w.panes, paneOf{pi, r}) // rows come best first
		if cur, ok := rank[sess]; r.State != "" && (!ok || r.Rank < cur) {
			rank[sess] = r.Rank
		}
	}
	rankOf := func(s string) int {
		if r, ok := rank[s]; ok {
			return r
		}
		return 9
	}
	ordered := slices.Clone(sessions)
	slices.SortStableFunc(ordered, func(a, b string) int { return cmp.Compare(rankOf(a), rankOf(b)) })

	var out []PickRow
	for _, s := range ordered {
		ws := wins[s]
		if len(ws) == 0 {
			continue
		}
		slices.SortFunc(ws, func(a, b *window) int { return cmp.Compare(a.index, b.index) })
		var entries []*entry
		items := map[string]*entry{}
		var plain []*window
		for _, w := range ws {
			key, title := w.task()
			if !MatchesAll(s+" "+w.best().Window+" "+title, p.Words) {
				continue
			}
			switch {
			case key != "":
				if it, ok := items[key]; ok {
					it.wins = append(it.wins, w)
					continue
				}
				items[key] = &entry{wins: []*window{w}, title: title}
				entries = append(entries, items[key])
			case w.hasAgent():
				entries = append(entries, &entry{wins: []*window{w}})
			default:
				plain = append(plain, w)
			}
		}
		roots, owned := ownedEntries(entries)
		var body []PickRow
		var add func(e *entry, depth int)
		add = func(e *entry, depth int) {
			if e.isItem() {
				body = append(body, itemRow(windowRowsOf(e.wins), e.title, p, depth))
			} else {
				body = append(body, windowRows(e.wins[0], true, p, depth)...)
			}
			for _, o := range owned[e] {
				add(o, depth+1)
			}
		}
		groups := byRepo(roots, func(e *entry) string {
			if e.isItem() {
				return itemPane(windowRowsOf(e.wins)).Repo()
			}
			return e.wins[0].repo()
		})
		for _, g := range groups {
			if g.rule {
				body = append(body, ruleRow(s, g.repo, p))
			}
			for _, e := range g.members {
				add(e, 0)
			}
		}
		if len(plain) > 0 && slices.ContainsFunc(groups, func(g repoGroup[*entry]) bool { return g.rule }) {
			// Plain windows belong to no repository the rule above names.
			body = append(body, ruleRow(s, "", p))
		}
		for _, w := range plain {
			body = append(body, windowRows(w, false, p, 0)...)
		}
		if len(body) == 0 {
			continue
		}
		mark := "▸ "
		if s == p.Current {
			mark = "▾ "
		}
		out = append(out, PickRow{Label: s, Session: s, Target: "=" + s + ":",
			Text: "\x1b[1m" + ansiFg(p.Col.Session) + mark + highlight(s, p.Words) + "\x1b[0m"})
		out = append(out, body...)
	}
	out = append(out, scheduleRows(rows, p)...)
	out = append(out, detachedRows(rows, p)...)
	return out
}

// ownedEntries are the entries no other entry owns, and the entries each
// one owns, in order: an entry is owned by the entry of the first of its
// panes' owners (Row.OwnerPane) in the session. A loop of owners keeps
// none of its links but the last.
func ownedEntries(entries []*entry) (roots []*entry, owned map[*entry][]*entry) {
	at := map[string]*entry{}
	for _, e := range entries {
		for _, r := range windowRowsOf(e.wins) {
			at[r.Pane] = e
		}
	}
	ownerOf := map[*entry]*entry{}
	for _, e := range entries {
		for _, r := range windowRowsOf(e.wins) {
			if o, ok := at[r.OwnerPane]; ok && r.OwnerPane != "" && o != e {
				ownerOf[e] = o
				break
			}
		}
	}
	for _, e := range entries {
		seen := map[*entry]bool{e: true}
		for prev, o := e, ownerOf[e]; o != nil; prev, o = o, ownerOf[o] {
			if seen[o] {
				delete(ownerOf, prev)
				break
			}
			seen[o] = true
		}
	}
	owned = map[*entry][]*entry{}
	for _, e := range entries {
		if o, ok := ownerOf[e]; ok {
			owned[o] = append(owned[o], e)
		} else {
			roots = append(roots, e)
		}
	}
	return roots, owned
}

// repoGroup is the members of one repository, and whether a rule line
// heads them.
type repoGroup[T any] struct {
	repo    string
	rule    bool
	members []T
}

// byRepo groups members by repository, in the order each repository
// first comes; members with none come first. An item (a task's row) goes
// before the windows of its repository. Rule lines head the groups when
// there are two or more, except the one with no repository.
func byRepo[T interface{ isItem() bool }](members []T, repoOf func(T) string) []repoGroup[T] {
	var groups []repoGroup[T]
	at := map[string]int{}
	for _, m := range members {
		r := repoOf(m)
		i, ok := at[r]
		if !ok {
			i = len(groups)
			at[r] = i
			groups = append(groups, repoGroup[T]{repo: r})
		}
		groups[i].members = append(groups[i].members, m)
	}
	slices.SortStableFunc(groups, func(a, b repoGroup[T]) int {
		return cmp.Compare(boolInt(a.repo != ""), boolInt(b.repo != ""))
	})
	for i := range groups {
		slices.SortStableFunc(groups[i].members, func(a, b T) int {
			return cmp.Compare(boolInt(!a.isItem()), boolInt(!b.isItem()))
		})
		groups[i].rule = len(groups) > 1 && groups[i].repo != ""
	}
	return groups
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// plainRule is the label of the rule line over the windows of no
// repository.
const plainRule = "─"

// ruleRow is a repository's rule line: ─ name ────, to the row's width;
// with no name, a line of ─ alone. The cursor steps over it.
func ruleRow(session, repo string, p Panel) PickRow {
	dim := ansiFg(p.Col.Dim)
	if repo == "" {
		return PickRow{Label: plainRule, Session: session, Target: "=" + session + ":",
			Text: "  " + dim + strings.Repeat("─", max(p.Width-3, 1)) + "\x1b[0m"}
	}
	name := truncEllipsis(repo, max(p.Width-8, 1))
	rest := max(p.Width-6-utf8.RuneCountInString(name), 1)
	return PickRow{Label: repo, Session: session, Target: "=" + session + ":",
		Text: "  " + dim + "─ \x1b[0m" + ansiFg(p.Col.Repo) + name + "\x1b[0m" + dim + " " + strings.Repeat("─", rest) + "\x1b[0m"}
}

// windowRowsOf are the rows of the windows' panes, best first.
func windowRowsOf(ws []*window) []Row {
	var rows []Row
	for _, w := range ws {
		for _, pn := range w.panes {
			rows = append(rows, pn.row)
		}
	}
	SortRows(rows)
	return rows
}

// itemPane is the pane an item's row stands for: the one that waits for
// the user, else the one that works, else the best.
func itemPane(rows []Row) Row {
	for _, is := range []func(Row) bool{
		func(r Row) bool { return State(r.State) == NeedsYou },
		func(r Row) bool { return State(r.State) == Working },
	} {
		for _, r := range rows {
			if is(r) {
				return r
			}
		}
	}
	return rows[0]
}

// itemRow is a task's windows as one row: its title, bold, and the role
// that matters now. A working pane whose agent runs a role below it (a
// review in a hook) shows that role: no context share of its own, and
// its age since it started.
func itemRow(rows []Row, title string, p Panel, depth int) PickRow {
	r := itemPane(rows)
	c := cellOf(r, title, p)
	c.nest(depth, glyphOf(r, p.Col), markOf(r, p))
	c.bold = r.Move == ""
	if State(r.State) == Working && len(r.Runs) > 0 {
		run := slices.MaxFunc(r.Runs, func(a, b RoleRun) int { return cmp.Compare(a.Start, b.Start) })
		r.Role, c.model = run.Role, "" // the role has the model's column
		c.role, c.share, c.shareFg, c.age = run.Role, "–", p.Col.Dim, run.Age
		c.tag = ""
		if r.Subagents > 0 {
			c.tag = SubagentGlyph + strconv.Itoa(r.Subagents)
		}
	}
	row := c.render(p)
	row.Session, row.Window, row.Target = r.Session, r.Window, "="+r.Target
	win := strings.SplitN(r.Target, ".", 2)[0]
	row.Kill = "=" + win
	for _, o := range rows {
		if w := "=" + strings.SplitN(o.Target, ".", 2)[0]; w != row.Kill && !slices.Contains(row.Also, w) {
			row.Also = append(row.Also, w)
		}
	}
	attachAgentRow(&row, r, p)
	row.Key = r.paneKey()
	for _, o := range rows {
		if o.Pane != r.Pane {
			row.Keys = append(row.Keys, o.paneKey())
		}
	}
	return row
}

// cellOf is a row of the table for an agent pane, named name: its flag,
// its agent's mark, its runs after the name, its role, model, context share
// and age.
func cellOf(r Row, name string, p Panel) cell {
	share, fg := gaugeOf(r, p.Col)
	return cell{move: r.Move, window: r.Window, dimName: r.Move != "", lead: " " + glyphOf(r, p.Col) + " " + markOf(r, p) + " ", leadLen: leadLen,
		name: name, tag: runsTag(r, p), role: r.Role, model: modelCell(r, p), modelFg: p.Col.OfEffort(r.Effort), share: share, shareFg: fg, age: ageOf(r),
		tokens: tokenCount(r.ContextTokens)}
}

// ownedMark leads the mark of an agent shown under its owner.
const ownedMark = "└"

// nestStep is how far each level of owners moves a row right.
const nestStep = 2

// nest moves the cell's mark in under its owner's, depth levels down: a
// └ before it, two more columns in for each level past the first.
func (c *cell) nest(depth int, glyph, mark string) {
	if depth == 0 {
		return
	}
	// └ under the owner's mark, the agent's mark under the owner's name.
	c.lead = " " + glyph + " " + strings.Repeat(" ", nestStep*(depth-1)) + ownedMark + " " + mark + " "
	c.leadLen = leadLen + nestStep*depth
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

// windowRows is a window's row and, for a window with two or more panes
// that run an agent or have a flag, a row for each pane in index order; with
// one such pane, the window's row goes to it and shows its labels. An agent
// window shows its flag, its agent's mark, its role, context share and
// age; another window shows its name dim, and its command. Window indexes
// are left out: the names say more.
func windowRows(w *window, agent bool, p Panel, depth int) []PickRow {
	r := w.best()
	busy := w.busyPanes()
	var row PickRow
	switch {
	case !agent:
		right := ""
		if r.Command != "" && r.Command != r.Window {
			right = r.Command
		}
		row = line(strings.Repeat(" ", leadLen), leadLen, r.Window, ansiFg(p.Col.Dim), right, "", Row{}, p)
	case len(busy) >= 2:
		c := cell{lead: " " + glyphOf(r, p.Col) + " " + markOfWindow(w, p) + " ", leadLen: leadLen, name: r.Window}
		c.nest(depth, glyphOf(r, p.Col), markOfWindow(w, p))
		row = c.render(p)
	default:
		if len(busy) == 1 {
			r = busy[0].row
		}
		c := cellOf(r, r.Window, p)
		c.nest(depth, glyphOf(r, p.Col), markOf(r, p))
		row = c.render(p)
	}
	row.Session, row.Window, row.Target, row.Kill = w.session, r.Window, w.target(), w.target()
	row.Key = r.paneKey()
	switch len(busy) {
	case 0: // its window: a go keeps the pane the window has focused
		row.Key = r.windowKey()
	case 1:
		// The window's id too: with a second busy pane, or none, the
		// window's row is keyed by it, and it stays the row open as a
		// pane's flag comes or goes.
		row.Keys = []string{r.windowKey()}
	}
	if len(busy) < 2 {
		attachAgentRow(&row, r, p)
		if len(w.panes) > 1 && len(busy) == 1 {
			row.Target = w.target() + "." + strconv.Itoa(busy[0].index)
		}
		return []PickRow{row}
	}
	if row.cutName != "" {
		room := max(p.Width-row.endGap-row.indent, 1)
		colour := func(s string) string { return row.cutNameStyle + s + "\x1b[0m" }
		row.Details = []string{wrapped(row.cutName, room, row.indent, p.Words, colour)}
	}
	row.Key = r.windowKey() // each pane's row has the pane's
	out := []PickRow{row}
	panes := slices.Clone(w.panes)
	slices.SortFunc(panes, func(a, b paneOf) int { return cmp.Compare(a.index, b.index) })
	for _, pn := range panes {
		pr := pn.row
		c := cellOf(pr, pr.Command, p)
		number := strconv.Itoa(pn.index) // as tmux would number it without the panel
		if pr.PanelBefore {
			number = strconv.Itoa(pn.index - 1)
		}
		c.lead = "   " + glyphOf(pr, p.Col) + " ." + number + " " + markOf(pr, p) + " "
		c.leadLen = 9 + len(number)
		c.dimName = true
		if pr.Rank >= 4 {
			c.share, c.age = "", ""
		}
		row := c.render(p)
		attachAgentRow(&row, pr, p)
		target := w.target() + "." + strconv.Itoa(pn.index)
		row.Session, row.Window, row.Target, row.Kill = w.session, r.Window, target, target
		row.Key = pr.paneKey()
		out = append(out, row)
	}
	return out
}

// stateGroups are the by-state view's groups in order: a title, its
// colour, and which agent rows go in it.
var stateGroups = []struct {
	title  string
	colour func(Colours) string
	holds  func(Row) bool
}{
	{"NEEDS YOU", func(c Colours) string { return c.NeedsYou }, func(r Row) bool { return State(r.State) == NeedsYou }},
	{"WORKING", func(c Colours) string { return c.Working }, func(r Row) bool { return State(r.State) == Working }},
	{"DONE", func(c Colours) string { return c.Done }, func(r Row) bool { return State(r.State) == Done }},
	{"IDLE", func(c Colours) string { return c.Dim }, func(r Row) bool { return r.Rank == 3 }},
}

// stateUnit is one row of the by-state view: an agent pane, or a task's
// panes as one item.
type stateUnit struct {
	rows  []Row // one for a pane; a task's, best first
	title string
}

func (u stateUnit) isItem() bool { return u.title != "" }
func (u stateUnit) row() Row {
	if u.isItem() {
		return itemPane(u.rows)
	}
	return u.rows[0]
}

// owner is the owner's name of the unit's pane, else of the first of a
// task's panes that has one; "" for none.
func (u stateUnit) owner() string {
	if o := u.row().Owner; o != "" {
		return o
	}
	for _, r := range u.rows {
		if r.Owner != "" {
			return r.Owner
		}
	}
	return ""
}

// renderState lists every agent pane, and each task as one item, under
// the group of its flag, oldest flag first, grouped by repository under a
// rule line when a group has two or more.
func renderState(rows []Row, p Panel) []PickRow {
	var units []stateUnit
	items := map[string]int{}
	for _, r := range rows {
		if r.Task == "" {
			if r.Rank <= 3 {
				units = append(units, stateUnit{rows: []Row{r}})
			}
			continue
		}
		if i, ok := items[r.Task]; ok {
			units[i].rows = append(units[i].rows, r)
			continue
		}
		items[r.Task] = len(units)
		units = append(units, stateUnit{rows: []Row{r}, title: cmp.Or(r.TaskTitle, r.Task)})
	}
	var out []PickRow
	for _, g := range stateGroups {
		var members []stateUnit
		for _, u := range units {
			r := u.row()
			if r.Rank > 3 || !g.holds(r) || !MatchesAll(r.Session+" "+r.Window+" "+u.title, p.Words) {
				continue
			}
			members = append(members, u)
		}
		if len(members) == 0 {
			continue
		}
		slices.SortStableFunc(members, func(a, b stateUnit) int { return cmp.Compare(a.row().At, b.row().At) })
		title := g.title + " · " + strconv.Itoa(len(members))
		out = append(out, PickRow{Label: g.title, Text: " \x1b[1m" + ansiFg(g.colour(p.Col)) + title + "\x1b[0m"})
		for _, rg := range byRepo(members, func(u stateUnit) string { return u.row().Repo() }) {
			if rg.rule {
				out = append(out, ruleRow("", rg.repo, p))
			}
			for _, u := range rg.members {
				var row PickRow
				if u.isItem() {
					row = itemRow(u.rows, u.title, p, 0)
				} else {
					r := u.rows[0]
					row = cellOf(r, r.Window, p).render(p)
					row.Session, row.Window, row.Target, row.Kill = r.Session, r.Window, "="+r.Target, "="+r.Target
					row.Key = r.paneKey()
					attachAgentRow(&row, r, p)
				}
				if owner := u.owner(); owner != "" {
					row.Labels = append([]LabelText{{Text: ownerLabel + owner}}, row.Labels...)
				}
				out = append(out, row)
			}
		}
	}
	out = append(out, scheduleRows(rows, p)...)
	out = append(out, detachedRows(rows, p)...)
	if out == nil && len(p.Words) == 0 {
		out = append(out, PickRow{Label: "none", Text: " " + ansiFg(p.Col.Dim) + "no agents\x1b[0m"})
	}
	return out
}

// ownerLabel leads the owner's name on a row's second line in the
// by-state view, where the agent does not show under its owner.
const ownerLabel = "← "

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

// markOfWindow is the mark of the window's best pane that runs an agent.
func markOfWindow(w *window, p Panel) string {
	for _, pn := range w.panes {
		if _, ok := mark(pn.row, p); ok {
			return markOf(pn.row, p)
		}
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

// wrapped is name over lines of room characters, each in colour, the
// lines after the first indent columns in. A match of words is
// underlined on each line it falls on.
func wrapped(name string, room, indent int, words []string, colour func(string) string) string {
	lines := wrap(name, room, room)
	runes, marked := []rune(name), Matched(name, words)
	at := 0
	for i, l := range lines {
		for i > 0 && at < len(runes) && runes[at] == ' ' { // the break's spaces, which wrap trims
			at++
		}
		n := utf8.RuneCountInString(l)
		lines[i] = colour(underline(runes[at:at+n], marked[at:at+n]))
		at += n
	}
	return strings.Join(lines, "\n"+strings.Repeat(" ", indent))
}

// padLeft and padRight fill s with spaces to n characters.
func padLeft(s string, n int) string {
	return strings.Repeat(" ", max(n-utf8.RuneCountInString(s), 0)) + s
}

func padRight(s string, n int) string {
	return s + strings.Repeat(" ", max(n-utf8.RuneCountInString(s), 0))
}

// minName is how much of a name a row keeps before its right part is cut.
const minName = 14

// line lays out line one of a window without an agent: the lead, the name
// (in colour nameFg, "" for the default), the tag after it in the working
// colour (never cut), and at the row's right edge the context share of
// gauge's row in its colour (never cut), then the right part dim. The
// right part gives way first, down to minName characters of the name; then
// the name.
func line(lead string, leadLen int, name, nameFg, right, tag string, gauge Row, p Panel) PickRow {
	nameLen, rightLen := utf8.RuneCountInString(name), utf8.RuneCountInString(right)
	wholeRight := right
	room := p.Width - leadLen - 1 // after the lead and a space
	if tag != "" {
		room -= utf8.RuneCountInString(tag) + 1
	}
	nameRoom := max(room, 1) // the name's on a line of its own
	share, shareFg := gaugeOf(gauge, p.Col)
	if share != "" {
		room -= utf8.RuneCountInString(share) + 1
	}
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
	tagText := ""
	if tag != "" {
		tagText = " " + ansiFg(p.Col.Working) + tag + "\x1b[0m"
	}
	tail := func(right string) string {
		switch {
		case share != "" && right != "":
			return ansiFg(shareFg) + share + "\x1b[0m " + ansiFg(p.Col.Dim) + right + "\x1b[0m"
		case share != "":
			return ansiFg(shareFg) + share + "\x1b[0m"
		case right != "":
			return ansiFg(p.Col.Dim) + right + "\x1b[0m"
		}
		return ""
	}
	row := PickRow{indent: leadLen + 1, width: p.Width, dimText: ansiFg(p.Col.Dim)}
	row.Text = lead + " " + colour(highlight(shown, p.Words)) + tagText
	if share != "" || right != "" {
		row.Text += strings.Repeat(" ", max(room-shownLen, 0)+1) + tail(right)
	}
	if shown == name {
		return row
	}
	// Open, the share and the right part go on a line below the name, at
	// the row's right edge.
	row.opened = lead + " " + wrapped(name, nameRoom, row.indent, p.Words, colour) + tagText
	if share != "" || wholeRight != "" {
		avail := p.Width - row.indent
		if share != "" {
			avail -= utf8.RuneCountInString(share) + 1
		}
		right := truncEllipsis(wholeRight, max(avail, 0))
		tailLen := utf8.RuneCountInString(right)
		if share != "" {
			tailLen += utf8.RuneCountInString(share)
			if right != "" {
				tailLen++
			}
		}
		row.opened += "\n" + strings.Repeat(" ", max(p.Width-tailLen, row.indent)) + tail(right)
	}
	return row
}

// truncEllipsis cuts s to n characters, the last an ellipsis when it cuts.
func truncEllipsis(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	if n <= 1 {
		return truncRunes("…", n)
	}
	return truncRunes(s, n-1) + "…"
}

// PickRows returns the panel's rows, skipped sessions left out. It sweeps
// first. The colours and the marks come from the core.
func (c *Core) PickRows(ctx context.Context, p Panel) ([]PickRow, error) {
	rows, _, err := c.PickRowsNext(ctx, p)
	return rows, err
}

// PickRowsNext is PickRows, and when what they show changes with no event
// to tell (NextChange); 0 for never.
func (c *Core) PickRowsNext(ctx context.Context, p Panel) ([]PickRow, int64, error) {
	rows, now, err := c.list(ctx)
	if err != nil {
		return nil, 0, err
	}
	next, changes := NextChange(rows, now)
	out, err := c.Tmux.Output(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return nil, 0, err
	}
	sessions := lines(out)
	p.Current = c.clientSession(ctx)
	p.Col, p.Marks, p.Now = c.colours(ctx), c.Marks, now
	if c.Boxes != nil {
		_, p.Detached = c.Boxes(ctx, now)
	}
	if c.Schedules != nil {
		p.Schedules = c.Schedules(ctx, now)
	}
	for _, s := range p.Schedules {
		if s.Due > now {
			if at := now + timeLeftChange(s.Due-now); !changes || at < next {
				next, changes = at, true
			}
		}
	}
	return RenderPickRows(rows, sessions, p), next, nil
}

// clientSession is the session of the client that $TMUX_PANE's panel
// (sidebar.OptClient) follows, else the pane's own session. A pane's
// session_name is the one used last of the sessions that hold its window,
// so a grouped or linked window gives another client's. Outside tmux it is
// the session tmux picks for a command with no client.
func (c *Core) clientSession(ctx context.Context) string {
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "#{"+sidebar.OptClient+"}"+sep+"#{session_name}")
	if err != nil {
		return ""
	}
	f := split(out, 2)
	if f[0] == "" {
		return f[1]
	}
	clients, err := c.Tmux.Output(ctx, "list-clients", "-F", "#{client_name}"+sep+"#{client_session}")
	if err != nil {
		return f[1]
	}
	for _, l := range lines(clients) {
		if cl := split(l, 2); cl[0] == f[0] {
			return cl[1]
		}
	}
	return f[1]
}

// maxProcDetails is the maximum number of box process lines shown on an
// open row before a "+N more" summary line.
const maxProcDetails = 3

// attachAgentRow populates line two (stable left, live right), open-row
// detail lines (model + tokens, full name when cut on line one, jobs,
// processes), and ctrl-g give target.
func attachAgentRow(row *PickRow, r Row, p Panel) {
	row.Labels, row.Right = shownLineTwo(r, p)
	if len(r.Procs) > 0 && r.Box != "" {
		row.Give = r.Box
	}
	room := max(p.Width-row.endGap-row.indent, 1)
	var details []string
	if line := modelDetailLine(r, room, p.Col); line != "" {
		details = append(details, line)
	}
	if row.cutName != "" {
		colour := func(s string) string { return row.cutNameStyle + s + "\x1b[0m" }
		details = append(details, wrapped(row.cutName, room, row.indent, p.Words, colour))
	}
	for _, j := range r.Jobs {
		details = append(details, jobDetailLine(j, room, p.Col))
	}
	if len(r.Procs) > 0 {
		details = append(details, procDetailLines(r.Procs, room, p.Col)...)
	}
	row.Details = details
}

// modelDetailLine formats the open row's model and tokens line:
// "<model> · <tokens> in context", or whichever part is present.
func modelDetailLine(r Row, room int, col Colours) string {
	tok := tokenCount(r.ContextTokens)
	dim := ansiFg(col.Dim)
	var parts []LabelText
	if r.Model != "" {
		parts = append(parts, LabelText{Text: r.Model, Colour: ansiFg(col.OfEffort(r.Effort))})
	}
	if tok != "" {
		parts = append(parts, LabelText{Text: tok + " in context", Colour: dim})
	}
	if len(parts) == 0 {
		return ""
	}
	text, colours := joinLabels(parts, labelSep, dim)
	return coloured(truncEllipsis(text, room), colours)
}

// jobDetailLine formats one active background job for an open row:
// "⧗ <summary> <age>".
func jobDetailLine(j PaneJob, room int, col Colours) string {
	prefix := ansiFg(col.Jobs) + JobsGlyph + "\x1b[0m "
	dim := ansiFg(col.Dim)
	bodyRoom := max(room-2, 1)
	summary := j.Summary
	if j.Age == "" {
		return prefix + truncEllipsis(summary, bodyRoom)
	}
	ageLen := utf8.RuneCountInString(j.Age)
	sumRoom := bodyRoom - ageLen - 1
	if sumRoom < 6 {
		sumRoom = max(bodyRoom/2, 1)
	}
	return prefix + truncEllipsis(summary, sumRoom) + " " + dim + j.Age + "\x1b[0m"
}

// procDetailLines formats a box's non-agent processes for an open row:
// "▣ <command> <age> <folder>", capped at maxProcDetails with "+N more".
func procDetailLines(procs []BoxProc, room int, col Colours) []string {
	dim := ansiFg(col.Dim)
	prefix := ansiFg(col.Jobs) + ProcGlyph + "\x1b[0m "
	bodyRoom := max(room-2, 1)
	home, _ := os.UserHomeDir()
	limit := min(len(procs), maxProcDetails)
	lines := make([]string, 0, limit+1)
	for _, pr := range procs[:limit] {
		var meta []string
		if pr.Age != "" {
			meta = append(meta, pr.Age)
		}
		if dir := shortPath(pr.Cwd, home); dir != "" {
			meta = append(meta, dir)
		}
		suffix := strings.Join(meta, " ")
		cmd := pr.Command
		if suffix == "" {
			lines = append(lines, prefix+truncEllipsis(cmd, bodyRoom))
			continue
		}
		sufLen := utf8.RuneCountInString(suffix)
		cmdRoom := bodyRoom - sufLen - 1
		if cmdRoom < 6 {
			// Very narrow panel: keep command readable, cut suffix.
			cmdRoom = max(bodyRoom/2, 1)
			suffix = truncEllipsis(suffix, max(bodyRoom-cmdRoom-1, 0))
		}
		cmd = truncEllipsis(cmd, cmdRoom)
		line := prefix + cmd
		if suffix != "" {
			line += " " + dim + suffix + "\x1b[0m"
		}
		lines = append(lines, line)
	}
	if extra := len(procs) - maxProcDetails; extra > 0 {
		lines = append(lines, "  "+dim+"+"+strconv.Itoa(extra)+" more\x1b[0m")
	}
	return lines
}

// shortPath shortens dir for the open row: replaces home with ~ and keeps the
// last two path components when longer than two levels.
func shortPath(dir, home string) string {
	if dir == "" || dir == "/" {
		return ""
	}
	if home != "" && dir == home {
		return "~"
	}
	if home != "" && strings.HasPrefix(dir, home+"/") {
		dir = "~/" + strings.TrimPrefix(dir, home+"/")
	}
	parts := strings.Split(dir, "/")
	if len(parts) > 3 {
		return "…/" + filepath.Join(parts[len(parts)-2], parts[len(parts)-1])
	}
	return dir
}

// detachedRows renders the "detached" group after the sessions: one row per
// box whose agent is gone and that still has processes running.
func detachedRows(liveRows []Row, p Panel) []PickRow {
	if len(p.Detached) == 0 {
		return nil
	}
	// Enter on a detached box jumps to its source window when that window is
	// still open.
	winTarget := windowTargets(liveRows)
	dim := ansiFg(p.Col.Dim)
	var body []PickRow
	for _, d := range p.Detached {
		cmds := strings.Join(d.Commands, ", ")
		if cmds == "" {
			cmds = d.Box
		}
		source := d.Window
		if source == "" && d.Cwd != "" && d.Cwd != "/" {
			source = filepath.Base(d.Cwd)
		}
		if source == "" {
			source = d.Box
		}
		if !MatchesAll("detached "+cmds+" "+source+" "+d.Box+" "+d.Cwd, p.Words) {
			continue
		}
		lead := "   " + ansiFg(p.Col.Jobs) + ProcGlyph + "\x1b[0m "
		row := line(lead, leadLen, cmds, "", d.Age, "", Row{}, p)
		key := boxKey + d.Box
		target := key
		if wt := winTarget[d.WindowID]; wt != "" {
			target = wt
		}
		row.Session = "detached"
		row.Window = source
		row.Target = target
		row.Key = key
		row.Kill = key
		row.Give = key
		label := source
		if len(d.Procs) > 1 {
			label += " · " + strconv.Itoa(len(d.Procs)) + " procs"
		}
		row.Labels = []LabelText{{Text: label, Colour: dim}}
		row.Details = procDetailLines(d.Procs, max(p.Width-row.indent, 1), p.Col)
		body = append(body, row)
	}
	if len(body) == 0 {
		return nil
	}
	head := PickRow{
		Label: "detached",
		Text:  "\x1b[1m" + ansiFg(p.Col.Session) + "▾ detached\x1b[0m",
	}
	return append([]PickRow{head}, body...)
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
			out[r.WindowID] = "=" + strings.SplitN(r.Target, ".", 2)[0]
		}
	}
	return out
}

// ScheduleGlyph marks a schedule's row.
const ScheduleGlyph = "◷"

// maxScheduleLines is how much of a schedule's prompt its open row shows.
const maxScheduleLines = 6

// scheduleRows renders the "scheduled" group after the sessions: one row
// per schedule, its agent on line one (a new one with its folder), its
// time, how it repeats, what holds it and the time left on line two, and where it starts, who set it and its
// prompt when open. Enter goes to its agent's window; ctrl-x removes the
// schedule.
func scheduleRows(liveRows []Row, p Panel) []PickRow {
	if len(p.Schedules) == 0 {
		return nil
	}
	winTarget := windowTargets(liveRows)
	home, _ := os.UserHomeDir() // a path stays whole without it
	dim := ansiFg(p.Col.Dim)
	var body []PickRow
	for _, s := range p.Schedules {
		if !MatchesAll("scheduled "+s.Window+" "+s.Text, p.Words) {
			continue
		}
		glyph, when := ansiFg(p.Col.Jobs)+ScheduleGlyph, LabelText{Text: s.At, Colour: dim}
		if s.Failed != "" {
			glyph, when.Colour = ansiFg(p.Col.Failed)+FailedGlyph, ansiFg(p.Col.Failed)
		}
		mark, ok := p.Marks[s.Agent]
		if !ok {
			mark = AgentMark{Glyph: defaultGlyph, Colour: p.Col.Agent}
		}
		lead := " " + glyph + "\x1b[0m " + ansiFg(mark.Colour) + mark.Glyph + "\x1b[0m "
		right := ""
		if s.Dir != "" {
			right = "new in " + filepath.Base(s.Dir)
		}
		row := line(lead, leadLen, s.Window, "", right, "", Row{}, p)
		row.Session, row.Window = "scheduled", s.Window
		row.Key = ScheduleKey + s.ID
		row.Kill = row.Key
		row.Target = cmp.Or(winTarget[s.WindowID], row.Key)
		row.Labels = []LabelText{when}
		if s.Repeats != "" {
			row.Labels = append(row.Labels, LabelText{Text: s.Repeats})
		}
		if left := TimeLeft(s.Due - p.Now); left != "" && s.Failed == "" {
			row.Right = []LabelText{{Text: "in " + left}}
		}
		switch {
		case s.Failed != "":
			row.Labels = append(row.Labels, LabelText{Text: "failed", Colour: when.Colour})
		case s.State != "":
			row.Labels = append(row.Labels, LabelText{Text: s.State})
		}
		if s.WindowID == "" && s.Dir == "" && s.Failed == "" {
			row.Labels = append(row.Labels, LabelText{Text: "closed"})
		}
		room := max(p.Width-row.indent, 1)
		inDim := func(t string) string { return dim + t + "\x1b[0m" }
		plain := func(t string) string { return t }
		if s.Failed != "" {
			row.Details = append(row.Details, wrapped(s.Failed, room, row.indent, nil, func(t string) string { return when.Colour + t + "\x1b[0m" }))
		}
		if s.Dir != "" {
			row.Details = append(row.Details, wrapped("starts in "+shortPath(s.Dir, home), room, row.indent, nil, inDim))
		}
		row.Details = append(row.Details, wrapped("set by "+s.By, room, row.indent, nil, inDim))
		row.Details = append(row.Details, promptLines(s.Text, room, row.indent, plain)...)
		body = append(body, row)
	}
	if len(body) == 0 {
		return nil
	}
	head := PickRow{
		Label: "scheduled",
		Text:  "\x1b[1m" + ansiFg(p.Col.Session) + "▾ scheduled\x1b[0m",
	}
	return append([]PickRow{head}, body...)
}

// promptLines are the first maxScheduleLines lines of text, wrapped to
// room, with … for the rest.
func promptLines(text string, room, indent int, colour func(string) string) []string {
	var out []string
	for l := range strings.Lines(text) {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		out = append(out, strings.Split(wrapped(l, room, indent, nil, colour), "\n"+strings.Repeat(" ", indent))...)
	}
	if len(out) > maxScheduleLines {
		out = append(out[:maxScheduleLines-1], "…")
	}
	return out
}
