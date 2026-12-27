package attention

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/draw"
)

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
		return PickRow{
			Label: plainRule, Session: session, Target: "=" + session + ":",
			Text: "  " + dim + strings.Repeat("─", max(p.Width-3, 1)) + "\x1b[0m",
		}
	}
	name := draw.Cut(repo, max(p.Width-8, 1))
	rest := max(p.Width-6-draw.Width(name), 1)
	return PickRow{
		Label: repo, Session: session, Target: "=" + session + ":",
		Text: "  " + dim + "─ \x1b[0m" + ansiFg(p.Col.Repo) + name + "\x1b[0m" + dim + " " + strings.Repeat("─", rest) + "\x1b[0m",
	}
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
	c = c.nest(depth, glyphOf(r, p.Col), markOf(r, p))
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
	win, _, _ := strings.Cut(r.Target, ".")
	winTarget := "=" + win
	row.Kill = r.windowKey()
	for _, o := range rows {
		w, _, _ := strings.Cut(o.Target, ".")
		if w = "=" + w; w != winTarget && !slices.Contains(row.Also, w) {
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
