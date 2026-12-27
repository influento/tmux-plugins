package attention

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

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
	return slices.ContainsFunc(w.panes, func(p paneOf) bool { return p.row.Rank < rankPlainPane })
}

// busyPanes are the window's panes that run an agent or have a flag.
func (w *window) busyPanes() []paneOf {
	var out []paneOf
	for _, p := range w.panes {
		if p.row.Rank < rankPlainPane {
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

// entry is one place of the tree: a window, or a task's windows as one
// item.
type entry struct {
	wins  []*window // one for a window; a task's, in index order
	title string    // a task's title; "" for a window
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
		return rankNone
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
		out = append(out, PickRow{
			Label: s, Session: s, Target: "=" + s + ":",
			Text: "\x1b[1m" + ansiFg(p.Col.Session) + mark + highlight(s, p.Words) + "\x1b[0m",
		})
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
		row = line(strings.Repeat(" ", leadLen), leadLen, r.Window, ansiFg(p.Col.Dim), right, p)
	case len(busy) >= 2:
		c := cell{lead: " " + glyphOf(r, p.Col) + " " + markOfWindow(w, p) + " ", leadLen: leadLen, name: r.Window}
		c = c.nest(depth, glyphOf(r, p.Col), markOfWindow(w, p))
		row = c.render(p)
	default:
		if len(busy) == 1 {
			r = busy[0].row
		}
		c := cellOf(r, r.Window, p)
		c = c.nest(depth, glyphOf(r, p.Col), markOf(r, p))
		row = c.render(p)
	}
	row.Session, row.Window, row.Target, row.Kill = w.session, r.Window, w.target(), r.windowKey()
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
		if pr.Rank >= rankPlainPane {
			c.share, c.age = "", ""
		}
		row := c.render(p)
		attachAgentRow(&row, pr, p)
		target := w.target() + "." + strconv.Itoa(pn.index)
		row.Session, row.Window, row.Target, row.Kill = w.session, r.Window, target, pr.paneKey()
		row.Key = pr.paneKey()
		out = append(out, row)
	}
	return out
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
