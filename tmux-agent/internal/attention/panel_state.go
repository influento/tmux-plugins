package attention

import (
	"cmp"
	"slices"
	"strconv"
)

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
	{"IDLE", func(c Colours) string { return c.Dim }, func(r Row) bool { return r.Rank == rankIdleAgent }},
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
			if r.Rank <= rankIdleAgent {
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
			if r.Rank > rankIdleAgent || !g.holds(r) || !MatchesAll(r.Session+" "+r.Window+" "+u.title, p.Words) {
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
					row.Session, row.Window, row.Target, row.Kill = r.Session, r.Window, "="+r.Target, r.paneKey()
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
