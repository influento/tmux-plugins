package attention

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/draw"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

var escape = regexp.MustCompile("\x1b\\[[0-9;]*m")

var testMarks = map[string]AgentMark{"agent-a": {Glyph: "✳", Colour: "#d97757"}}

// panelPanes is a server's panes as List returns them: best first.
func panelPanes() []Row {
	return []Row{
		{Target: "proj-b:2.1", Session: "proj-b", Window: "gamma", State: "needs-you", Rank: 0, Detail: "permission", Age: "4m", Command: "agent-a", IsAgent: true},
		{Target: "host-c:1.0", Session: "host-c", Window: "delta", State: "done", Rank: 1, Detail: "failed: exit 1", Age: "1m", Failed: true, Command: "zsh"},
		{Target: "proj-b:2.0", Session: "proj-b", Window: "gamma", State: "working", Rank: 2, Detail: "working", Age: "5m", Command: "agent-a", IsAgent: true},
		{Target: "proj-b:3.0", Session: "proj-b", Window: "omega", Rank: 3, Detail: "idle · tests", Age: "-", Command: "other", Agent: "other", IsAgent: true, IdleAge: "3h"},
		{Target: "proj-b:10.0", Session: "proj-b", Window: "notes", Rank: 4, Detail: "nvim", Age: "-", Command: "nvim"},
		{Target: "proj-a:0.0", Session: "proj-a", Window: "alpha", Rank: 4, Detail: "zsh", Age: "-", Command: "zsh"},
		{Target: "proj-b:1.0", Session: "proj-b", Window: "zsh", Rank: 4, Detail: "zsh", Age: "-", Command: "zsh"},
	}
}

var testSessions = []string{"proj-a", "proj-b", "host-c"}

func render(p Panel) []string {
	if p.Width == 0 {
		p.Width = 39
	}
	p.Marks = testMarks
	var out []string
	for _, r := range RenderPickRows(panelPanes(), testSessions, p) {
		out = append(out, r.Target+"|"+escape.ReplaceAllString(r.Display(), ""))
	}
	return out
}

func check(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The tree: sessions with a flag first by their best rank, the client's
// marked ▾, the others ▸. Under each,
// the agent windows in index order (no index shown) with their flag, their
// agent's mark and the age (an idle agent's since its last flag), no
// reason; a split window's panes under it. Then the other windows, one
// row each, dim, in index order, the program on the right when it is not
// the window's name.
func TestRenderTree(t *testing.T) {
	check(t, render(Panel{View: TreeView, Current: "proj-b"}), []string{
		"=proj-b:|▾ proj-b",
		"=proj-b:2| ? ✳  gamma",
		"=proj-b:2.0|   ● .0 ✳  agent-a                 5m",
		"=proj-b:2.1|   ? .1 ✳  agent-a                 4m",
		"=proj-b:3|   ◆  omega                        3h",
		"=proj-b:1|      zsh",
		"=proj-b:10|      notes                        nvim",
		"=host-c:|▸ host-c",
		"=host-c:1| ✗    delta                        1m",
		"=proj-a:|▸ proj-a",
		"=proj-a:0|      alpha                         zsh",
	})
}

// A split window's pane rows number its panes as tmux would without the
// panel: the panel joins at the left and takes the first index, which
// turned the rows' .0 and .1 into .1 and .2. A row still goes to the pane
// as tmux numbers it.
func TestPaneNumbersLeaveOutThePanel(t *testing.T) {
	t.Parallel()
	tmuxtest.Require(t, "tmux")
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	c := &Core{Tmux: s.Client}
	win := s.MustTmux(t, "display-message", "-p", "-t", "=proj-a:", "#{window_id}")
	a := s.MustTmux(t, "display-message", "-p", "-t", win, "#{pane_id}")
	b := s.MustTmux(t, "split-window", "-t", win, "-P", "-F", "#{pane_id}")
	for _, p := range []string{a, b} {
		s.MustTmux(t, "set-option", "-p", "-t", p, "@attention", string(NeedsYou))
	}
	panel := s.MustTmux(t, "split-window", "-hbf", "-t", a, "-P", "-F", "#{pane_id}")
	s.MustTmux(t, "set-option", "-p", "-t", panel, sidebar.OptClient, "client-a")
	rows, _, err := c.PickRowsNext(context.Background(), Panel{View: TreeView, Width: 39, Current: "proj-a", Marks: testMarks})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		if strings.HasPrefix(r.Target, "=proj-a:0.") {
			got = append(got, r.Target+"|"+escape.ReplaceAllString(r.Display(), ""))
		}
	}
	if len(got) != 2 || !strings.Contains(got[0], "=proj-a:0.1|") || !strings.Contains(got[0], " .0 ") ||
		!strings.Contains(got[1], "=proj-a:0.2|") || !strings.Contains(got[1], " .1 ") {
		t.Errorf("pane rows:\n%s\nwant =proj-a:0.1 shown as .0, =proj-a:0.2 as .1", strings.Join(got, "\n"))
	}
}

// A search keeps the windows whose session or window name holds every
// word, case aside, under their session's name.
func TestRenderTreeSearch(t *testing.T) {
	check(t, render(Panel{View: TreeView, Words: QueryWords("PROJ-B no")}), []string{
		"=proj-b:|▸ proj-b",
		"=proj-b:10|      notes                        nvim",
	})
	check(t, render(Panel{View: TreeView, Words: QueryWords("alpha")}), []string{
		"=proj-a:|▸ proj-a",
		"=proj-a:0|      alpha                         zsh",
	})
	if got := render(Panel{View: TreeView, Words: QueryWords("nothing")}); got != nil {
		t.Errorf("rows for no match: %q", got)
	}
}

// By state: only agents, under Needs you, Working, Done (a failed run
// with its ✗) and Idle; no reason, no session.
func TestRenderState(t *testing.T) {
	check(t, render(Panel{View: StateView}), []string{
		"| NEEDS YOU · 1",
		"=proj-b:2.1| ? ✳  gamma                        4m",
		"| WORKING · 1",
		"=proj-b:2.0| ● ✳  gamma                        5m",
		"| DONE · 1",
		"=host-c:1.0| ✗    delta                        1m",
		"| IDLE · 1",
		"=proj-b:3.0|   ◆  omega                        3h",
	})
	check(t, render(Panel{View: StateView, Words: QueryWords("delta")}), []string{
		"| DONE · 1",
		"=host-c:1.0| ✗    delta                        1m",
	})
	if got := RenderPickRows(nil, testSessions, Panel{View: StateView, Width: 39}); len(got) != 1 || !got[0].IsLabel() {
		t.Errorf("no agents: %+v, want one label", got)
	}
}

// A narrow row cuts the right part first, down to 14 characters of the
// name; then the name.
func TestLineCutsTheRightFirst(t *testing.T) {
	p := Panel{Width: 30}
	for _, tt := range []struct {
		name, right string
		want        string
	}{
		{"a-long-window-name", "a reason too long · 4m", " ? a-long-window… a reason to…"},
		{"short", "permission · 4m", " ? short       permission · 4m"},
		{"a-very-long-window-name-indeed", "", " ? a-very-long-window-name-in…"},
	} {
		got := escape.ReplaceAllString(line(" ?", 2, tt.name, "", tt.right, p).Text, "")
		if got != tt.want {
			t.Errorf("line(%q, %q) = %q, want %q", tt.name, tt.right, got, tt.want)
		}
	}
}

// An agent's labels make a second line, under its name; with none the row
// keeps one line.
func TestLabelsLine(t *testing.T) {
	r := line(" ? ✳ ", 5, "gamma", "", "", Panel{Width: 39})
	if strings.Contains(r.Display(), "\n") {
		t.Errorf("a row without labels has two lines: %q", r.Display())
	}
	r.Labels = []LabelText{{Text: "⎇ main"}, {Text: "3/12"}}
	got := escape.ReplaceAllString(r.Display(), "")
	if want := " ? ✳  gamma\n      ⎇ main · 3/12"; got != want {
		t.Errorf("Display = %q, want %q", got, want)
	}
}

// The name underlines each match of each word; a session's name is bold.
func TestDisplayHighlights(t *testing.T) {
	r := line("   1", 4, "dot dotfiles", "", "", Panel{Width: 39, Words: []string{"DOT", "es"}})
	want := "   1 \x1b[4mdot\x1b[24m \x1b[4mdot\x1b[24mfil\x1b[4mes\x1b[24m"
	if r.Text != want {
		t.Errorf("Text = %q, want %q", r.Text, want)
	}
	rows := RenderPickRows(panelPanes(), testSessions, Panel{View: TreeView, Width: 39, Words: []string{"j-a"}})
	if got := rows[0].Text; got != "\x1b[1m▸ pro\x1b[4mj-a\x1b[24m\x1b[0m" {
		t.Errorf("session Text = %q", got)
	}
}

// A pane's labels make its row's second line: on the window's row for a
// one-pane window, on the pane's row in a split one, and in the by-state
// view; cut to the row's width.
func TestRenderLabels(t *testing.T) {
	rows := panelPanes()
	rows[2].Labels = []Label{{Source: "git", Text: "⎇ main"}, {Source: "tool-a", Tokens: map[string]string{"stage": "review"}}}
	rows[3].Labels = []Label{{Source: "git", Text: "⎇ a-very-long-branch-name-for-a-test wt"}}
	p := Panel{View: TreeView, Width: 39, Marks: testMarks}
	var got []string
	for _, r := range RenderPickRows(rows, testSessions, p)[1:5] {
		got = append(got, escape.ReplaceAllString(r.Display(), ""))
	}
	check(t, got, []string{
		" ? ✳  gamma",
		"   ● .0 ✳  agent-a                 5m\n           ⎇ main · review",
		"   ? .1 ✳  agent-a                 4m",
		"   ◆  omega                        3h\n      ⎇ a-very-long-branch-name-for-…",
	})
	// A closed row always shows line two, including a clean main branch.
	for _, c := range []struct{ text, want string }{
		{"⎇ main", "   ◆  omega                        3h\n      ⎇ main"},
		{"⎇ main ↑3", "   ◆  omega                        3h\n      ⎇ main ↑3"},
		{"⎇ main *", "   ◆  omega                        3h\n      ⎇ main *"},
	} {
		rows[3].Labels = []Label{{Source: "git", Text: c.text, Tokens: map[string]string{"branch": "main"}}}
		if got := escape.ReplaceAllString(RenderPickRows(rows, testSessions, p)[4].Display(), ""); got != c.want {
			t.Errorf("closed row with %q: %q, want %q", c.text, got, c.want)
		}
	}
	p.View = StateView
	for _, r := range RenderPickRows(rows, testSessions, p) {
		if r.Target == "=proj-b:2.0" {
			if got, want := escape.ReplaceAllString(r.Display(), ""), " ● ✳  gamma                        5m\n      ⎇ main · review"; got != want {
				t.Errorf("by state: %q, want %q", got, want)
			}
		}
	}
}

// A split window with one agent pane and a shell is one row: it goes to
// the agent's pane and shows that pane's labels.
func TestOneAgentPaneIsOneRow(t *testing.T) {
	rows := []Row{
		{
			Target: "proj-a:1.1", Session: "proj-a", Window: "work", State: "working", Rank: 2, Age: "9s", Command: "agent-a", IsAgent: true,
			Labels: []Label{{Source: "git", Text: "⎇ main"}},
		},
		{Target: "proj-a:1.2", Session: "proj-a", Window: "work", Rank: 4, Detail: "zsh", Age: "-", Command: "zsh"},
	}
	var got []string
	for _, r := range RenderPickRows(rows, []string{"proj-a"}, Panel{View: TreeView, Width: 39, Marks: testMarks}) {
		got = append(got, r.Target+"|"+escape.ReplaceAllString(r.Display(), ""))
	}
	check(t, got, []string{
		"=proj-a:|▸ proj-a",
		"=proj-a:1.1| ● ✳  work                         9s\n      ⎇ main",
	})
}

// A row whose agent runs subagents shows how many after its name, in the
// working colour. The count is never cut: a name too long for its column
// takes a line of its own, and its columns go on the line below.
func TestRenderSubagentCount(t *testing.T) {
	rows := []Row{
		{Target: "proj-a:1.0", Session: "proj-a", Window: "build-fix", State: "working", Rank: 2, Age: "3m", Command: "agent-a", IsAgent: true, Subagents: 2},
		{Target: "proj-a:2.0", Session: "proj-a", Window: "a-very-long-window-name-here", State: "done", Rank: 1, Detail: "turn ended", Age: "1m", Command: "agent-a", IsAgent: true, Subagents: 12},
		{Target: "proj-a:3.0", Session: "proj-a", Window: "docs", Rank: 3, Age: "-", Command: "agent-a", IsAgent: true, IdleAge: "2h"},
	}
	p := Panel{Width: 39, Marks: testMarks, Col: Colours{Working: "#89b4fa"}}
	var got []string
	for _, r := range RenderPickRows(rows, []string{"proj-a"}, p) {
		got = append(got, escape.ReplaceAllString(r.Display(), ""))
	}
	check(t, got, []string{
		"▸ proj-a",
		" ● ✳  build-fix ⑂2                 3m",
		" ✓ ✳  a-very-long-window… ⑂12      1m",
		"   ✳  docs                         2h",
	})
	p.View = StateView
	var state []string
	for _, r := range RenderPickRows(rows, nil, p) {
		state = append(state, escape.ReplaceAllString(r.Display(), ""))
	}
	if !slices.Contains(state, " ● ✳  build-fix ⑂2                 3m") {
		t.Errorf("state view:\n%s", strings.Join(state, "\n"))
	}
	// Agents the agent started count apart, each kind by its mark.
	nested := Row{
		Target: "proj-a:4.0", Session: "proj-a", Window: "python", State: "working", Rank: 2, Age: "4m",
		Command: "agent-a", IsAgent: true, Subagents: 1, Nested: []string{"agent-a", "agent-a", "other"},
	}
	p.View = TreeView
	var withRuns []string
	for _, r := range RenderPickRows([]Row{nested}, []string{"proj-a"}, p) {
		withRuns = append(withRuns, escape.ReplaceAllString(r.Display(), ""))
	}
	check(t, withRuns, []string{
		"▸ proj-a",
		" ● ✳  python ⑂1 ✳2 ◆1              4m",
	})
	row := RenderPickRows(rows[:1], []string{"proj-a"}, p)[1]
	if !strings.Contains(row.Text, "\x1b[38;2;137;180;250m⑂2") {
		t.Errorf("count not in the working colour: %q", row.Text)
	}
}

// The context share is dim, then in the failed colour from 80%, in the
// needs-you colour from 95%; unknown shows nothing.
func TestGaugeOf(t *testing.T) {
	col := Colours{NeedsYou: "#f38ba8", Failed: "#fab387", Dim: "#6c7086"}
	for _, tt := range []struct {
		context      int
		text, colour string
	}{
		{0, "", ""},
		{1, "1%", col.Dim},
		{79, "79%", col.Dim},
		{80, "80%", col.Failed},
		{94, "94%", col.Failed},
		{95, "95%", col.NeedsYou},
		{130, "130%", col.NeedsYou},
	} {
		if text, colour := gaugeOf(Row{Context: tt.context}, col); text != tt.text || colour != tt.colour {
			t.Errorf("gaugeOf(%d) = %q %q, want %q %q", tt.context, text, colour, tt.text, tt.colour)
		}
	}
}

// itemPanes are one session's panes over two repositories: a task's
// worker, whose agent runs a review below it, and its demo window; a
// window of the same repository; one of another; one outside git.
func itemPanes() []Row {
	git := func(repo, branch string) Label {
		return Label{Source: "git", Text: "⎇ " + branch, Tokens: map[string]string{"repo": repo, "branch": branch}}
	}
	return []Row{
		{
			Target: "proj-a:4.0", Pane: "%4", WindowID: "@4", Session: "proj-a", Window: "item-1-demo", State: "needs-you", Rank: 0, Age: "1m", Command: "agent-a", IsAgent: true,
			Role: "role-d", Task: "tool-a/item-1", TaskTitle: "item one", Labels: []Label{git("repo-x", "item-1")},
		},
		{
			Target: "proj-a:3.0", Pane: "%3", WindowID: "@3", Session: "proj-a", Window: "item-1", State: "working", Rank: 2, Age: "5m", Command: "agent-a", IsAgent: true,
			Role: "role-w", Context: 40, Task: "tool-a/item-1", TaskTitle: "item one", Runs: []RoleRun{{Role: "role-r", Start: 1, Age: "2m"}},
			Labels: []Label{{Source: "tool-a", Text: "step 2"}, git("repo-x", "item-1")},
		},
		{
			Target: "proj-a:2.0", Pane: "%2", WindowID: "@2", Session: "proj-a", Window: "docs", State: "working", Rank: 2, Age: "3m", Command: "agent-a", IsAgent: true,
			Labels: []Label{git("repo-y", "main")},
		},
		{Target: "proj-a:1.0", Pane: "%1", WindowID: "@1", Session: "proj-a", Window: "notes", State: "done", Rank: 1, Age: "9m", Command: "agent-a", IsAgent: true},
		{
			Target: "proj-a:0.0", Pane: "%0", WindowID: "@0", Session: "proj-a", Window: "fix", Rank: 3, Age: "-", Command: "agent-a", IsAgent: true, IdleAge: "2h",
			Role: "role-w", Labels: []Label{git("repo-x", "fix")},
		},
	}
}

func renderItems(t *testing.T, rows []Row, view View) []PickRow {
	t.Helper()
	return RenderPickRows(rows, []string{"proj-a"}, Panel{View: view, Width: 39, Marks: testMarks})
}

func shown(rows []PickRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Target+"|"+escape.ReplaceAllString(r.Display(), ""))
	}
	return out
}

// A task's windows are one row, bold, named by its title: it stands for
// the pane that waits for the user, else the one that works, with that
// pane's role. A session's agents group by repository under rule lines,
// the item first in its repository, the agents outside git first. Line
// two starts with the branch.
func TestRenderItems(t *testing.T) {
	rows := renderItems(t, itemPanes(), TreeView)
	check(t, shown(rows), []string{
		"=proj-a:|▸ proj-a",
		"=proj-a:1| ✓ ✳  notes                        9m",
		"=proj-a:|  ─ repo-x ───────────────────────────",
		"=proj-a:4.0| ? ✳  item one    role-d           1m\n      ⎇ item-1",
		"=proj-a:0|   ✳  fix         role-w           2h\n      ⎇ fix",
		"=proj-a:|  ─ repo-y ───────────────────────────",
		"=proj-a:2| ● ✳  docs                         3m\n      ⎇ main",
	})
	item := rows[3]
	if !strings.Contains(item.Text, "\x1b[1m") {
		t.Errorf("item row not bold: %q", item.Text)
	}
	if item.Kill != "@4" || !slices.Equal(item.Also, []string{"=proj-a:3"}) {
		t.Errorf("item kill %q, also %q", item.Kill, item.Also)
	}
	if !rows[2].IsLabel() || !rows[5].IsLabel() {
		t.Error("a rule line is no place to go")
	}
}

// With no one waiting, the item shows the role that works: a review its
// agent runs below it shows as that role, with no context share of its
// own and its age since it started. A session with one repository has
// no rule line.
func TestRenderItemBackgroundRole(t *testing.T) {
	panes := itemPanes()
	panes[0].State, panes[0].Rank = "", 3
	check(t, shown(renderItems(t, panes[:2], TreeView)), []string{
		"=proj-a:|▸ proj-a",
		"=proj-a:3.0| ● ✳  item one    role-r        –  2m\n      ⎇ item-1 · step 2",
	})
	panes[1].Runs = nil
	check(t, shown(renderItems(t, panes[:2], TreeView))[1:], []string{
		"=proj-a:3.0| ● ✳  item one    role-w      40%  5m\n      ⎇ item-1 · step 2",
	})
}

// By state, an item is one row under its flag's group, grouped by
// repository as in the tree.
func TestRenderItemsByState(t *testing.T) {
	check(t, shown(renderItems(t, itemPanes(), StateView)), []string{
		"| NEEDS YOU · 1",
		"=proj-a:4.0| ? ✳  item one    role-d           1m\n      ⎇ item-1",
		"| WORKING · 1",
		"=proj-a:2.0| ● ✳  docs                         3m\n      ⎇ main",
		"| DONE · 1",
		"=proj-a:1.0| ✓ ✳  notes                        9m",
		"| IDLE · 1",
		"=proj-a:0.0|   ✳  fix         role-w           2h\n      ⎇ fix",
	})
}

func TestParseRuns(t *testing.T) {
	got := parseRuns("role-r@100 role-s@x", 220)
	want := []RoleRun{{Role: "role-r", Start: 100, Age: "2m"}, {Role: "role-s"}}
	if !slices.Equal(got, want) {
		t.Errorf("parseRuns = %+v, want %+v", got, want)
	}
}

// openRows renders rows with the row whose key is key open.
func openRows(rows []Row, key string) []string {
	var out []string
	for _, r := range RenderPickRows(rows, []string{"proj-a"}, Panel{View: TreeView, Width: 39, Marks: testMarks}) {
		r.Open = r.Key == key
		out = append(out, escape.ReplaceAllString(r.Display(), ""))
	}
	return out
}

// The cursor's row shows its whole name, broken after a '-' where the
// name has one, its columns on the line below; its labels whole, the
// lines after the first two columns further in. A row whose name and
// labels fit looks as it does closed; a closed row cuts them.
func TestOpenRow(t *testing.T) {
	rows := []Row{
		{
			Target: "proj-a:1.0", Pane: "%1", WindowID: "@1", Session: "proj-a", Window: "a-popup-closed-by-its-hotkey-leaves-the-client",
			State: "working", Rank: 2, Age: "3m", Command: "agent-a", IsAgent: true,
			Labels: []Label{{Source: "git", Text: "⎇ f-a-popup-closed-by-its-hotkey-leaves-the-client wt"}},
		},
		{
			Target: "proj-a:2.0", Pane: "%2", WindowID: "@2", Session: "proj-a", Window: "short-one",
			State: "working", Rank: 2, Age: "3m", Command: "agent-a", IsAgent: true,
			Labels: []Label{{Source: "git", Text: "⎇ main"}},
		},
	}
	long := []string{
		"▸ proj-a",
		" ● ✳  a-popup-closed-by-its-…      3m\n" +
			"      ⎇ f-a-popup-closed-by-its-hotk…\n" +
			"      ⎇ f-a-popup-closed-by-its-\n" +
			"      hotkey-leaves-the-client wt\n" +
			"      a-popup-closed-by-its-hotkey-\n" +
			"      leaves-the-client",
		" ● ✳  short-one                    3m\n      ⎇ main",
	}
	check(t, openRows(rows, "%1"), long)
	closed := []string{
		"▸ proj-a",
		" ● ✳  a-popup-closed-by-its-…      3m\n" +
			"      ⎇ f-a-popup-closed-by-its-hotk…",
		" ● ✳  short-one                    3m\n      ⎇ main",
	}
	check(t, openRows(rows, ""), closed)
	check(t, openRows(rows, "%2"), closed)
}

// A window without an agent opens too: its name whole, its command on
// the line below at the row's right edge.
func TestOpenRowWithoutAgent(t *testing.T) {
	rows := []Row{{
		Target: "proj-a:1.0", Pane: "%1", WindowID: "@1", Session: "proj-a", Window: "a-very-long-window-name-for-a-shell-here",
		Rank: 4, Age: "-", Command: "zsh",
	}}
	p := Panel{View: TreeView, Width: 39, Marks: testMarks}
	got := RenderPickRows(rows, []string{"proj-a"}, p)[1]
	if want := "      a-very-long-window-name-for-… zsh"; escape.ReplaceAllString(got.Display(), "") != want {
		t.Errorf("closed: %q, want %q", escape.ReplaceAllString(got.Display(), ""), want)
	}
	got.Open = true
	want := "      a-very-long-window-name-for-a-\n      shell-here\n" + strings.Repeat(" ", 36) + "zsh"
	if escape.ReplaceAllString(got.Display(), "") != want {
		t.Errorf("open: %q, want %q", escape.ReplaceAllString(got.Display(), ""), want)
	}
}

// Each row has a key of its own that the panel's join leaves as it is: a
// pane's row its pane's id, a split window's row its window's id.
func TestRowKeys(t *testing.T) {
	rows := []Row{
		{Target: "proj-a:1.1", Pane: "%5", WindowID: "@3", Session: "proj-a", Window: "work", State: "working", Rank: 2, Age: "1m", Command: "agent-a", IsAgent: true},
		{Target: "proj-a:1.2", Pane: "%6", WindowID: "@3", Session: "proj-a", Window: "work", State: "working", Rank: 2, Age: "1m", Command: "agent-a", IsAgent: true},
		{Target: "proj-a:2.0", Pane: "%7", WindowID: "@4", Session: "proj-a", Window: "solo", State: "done", Rank: 1, Age: "1m", Command: "agent-a", IsAgent: true},
	}
	var got []string
	for _, r := range RenderPickRows(rows, []string{"proj-a"}, Panel{View: TreeView, Width: 39}) {
		got = append(got, r.Target+"|"+r.Key)
	}
	check(t, got, []string{"=proj-a:|", "=proj-a:1|@3", "=proj-a:1.1|%5", "=proj-a:1.2|%6", "=proj-a:2|%7"})
}

// ctrl-x kills by pane or window id (with session id for a linked window),
// never by index that a panel join or pane exit could renumber.
func TestRowKillIDs(t *testing.T) {
	rows := []Row{
		{Target: "proj-a:1.1", Pane: "%5", WindowID: "@3", SessionID: "$1", Session: "proj-a", Window: "work", State: "working", Rank: 2, Age: "1m", Command: "agent-a", IsAgent: true},
		{Target: "proj-a:1.2", Pane: "%6", WindowID: "@3", SessionID: "$1", Session: "proj-a", Window: "work", State: "working", Rank: 2, Age: "1m", Command: "agent-a", IsAgent: true},
		{Target: "proj-a:2.0", Pane: "%7", WindowID: "@4", SessionID: "$1", Session: "proj-a", Window: "solo", State: "done", Rank: 1, Age: "1m", Command: "agent-a", IsAgent: true},
		{Target: "proj-a:3.0", Pane: "%8", WindowID: "@5", SessionID: "$1", Linked: true, Session: "proj-a", Window: "shared", Rank: 4, Age: "-", Command: "zsh"},
	}
	var treeKills []string
	for _, r := range RenderPickRows(rows, []string{"proj-a"}, Panel{View: TreeView, Width: 39}) {
		treeKills = append(treeKills, r.Target+"|"+r.Kill)
	}
	check(t, treeKills, []string{
		"=proj-a:|",
		"=proj-a:1|@3",
		"=proj-a:1.1|%5",
		"=proj-a:1.2|%6",
		"=proj-a:2|@4",
		"=proj-a:3|$1:@5",
	})
	var stateKills []string
	for _, r := range RenderPickRows(rows, []string{"proj-a"}, Panel{View: StateView, Width: 39}) {
		if !r.IsLabel() {
			stateKills = append(stateKills, r.Target+"|"+r.Kill)
		}
	}
	check(t, stateKills, []string{
		"=proj-a:1.1|%5",
		"=proj-a:1.2|%6",
		"=proj-a:2.0|%7",
	})
}

// A task's row is keyed by the pane it stands for, the one that needs
// the user; its other panes' keys name it too.
func TestTaskRowKeys(t *testing.T) {
	rows := []Row{
		{Target: "proj-a:1.0", Pane: "%1", WindowID: "@1", Session: "proj-a", Window: "task-a", State: "working", Rank: 2, Age: "1m", Command: "agent-a", IsAgent: true, Task: "wb/t1"},
		{Target: "proj-a:2.0", Pane: "%2", WindowID: "@2", Session: "proj-a", Window: "task-b", State: "needs-you", Rank: 0, Age: "1m", Command: "agent-a", IsAgent: true, Task: "wb/t1"},
	}
	SortRows(rows)
	row := RenderPickRows(rows, []string{"proj-a"}, Panel{View: TreeView, Width: 39})[1]
	if row.Key != "%2" || !row.Named("%1") || !row.Named("%2") || row.Named("") {
		t.Errorf("task row Key %q, Keys %q; want %%2 and %%1", row.Key, row.Keys)
	}
}

// A search word that the open row's name breaks across lines is
// underlined on each line it falls on, as on a cut row.
func TestOpenRowUnderlinesAcrossBreak(t *testing.T) {
	for _, c := range []struct {
		row  Row
		word string
	}{
		{Row{
			Target: "proj-a:1.0", Pane: "%1", WindowID: "@1", Session: "proj-a", Window: "a-popup-closed-by-its-hotkey-leaves-the-client",
			State: "working", Rank: 2, Age: "3m", Command: "agent-a", IsAgent: true,
		}, "hotkey-leaves"},
		{Row{
			Target: "proj-a:1.0", Pane: "%1", WindowID: "@1", Session: "proj-a", Window: "a-very-long-window-name-for-a-shell-here",
			Rank: 4, Age: "-", Command: "zsh",
		}, "window-name-for-a-shell"},
	} {
		p := Panel{View: TreeView, Width: 39, Marks: testMarks, Words: []string{c.word}}
		got := RenderPickRows([]Row{c.row}, []string{"proj-a"}, p)[1]
		got.Open = true
		d := got.Display()
		if strings.Contains(escape.ReplaceAllString(d, ""), c.word) {
			t.Fatalf("%q is on one line of the open row:\n%s", c.word, escape.ReplaceAllString(d, ""))
		}
		if u := underlined(d); u != c.word {
			t.Errorf("open row underlines %q, want %q:\n%q", u, c.word, d)
		}
	}
}

// underlined is the text of s between an underline's start and its end.
func underlined(s string) string {
	var b strings.Builder
	on := false
	for len(s) > 0 {
		if m := escape.FindStringIndex(s); m != nil && m[0] == 0 {
			switch code := s[:m[1]]; {
			case code == "\x1b[4m":
				on = true
			case code == "\x1b[24m" || strings.HasPrefix(code, "\x1b[0"):
				on = false
			}
			s = s[m[1]:]
			continue
		}
		r, n := utf8.DecodeRuneInString(s)
		if on {
			b.WriteRune(r)
		}
		s = s[n:]
	}
	return b.String()
}

// An agent's model and effort show in the open row's details, not on line
// two when closed; a row that has no model shows none.
func TestRenderModel(t *testing.T) {
	rows := panelPanes()
	rows[2].Labels = []Label{{Source: "tool-a", Text: "t"}, {Source: "git", Text: "⎇ main", Tokens: map[string]string{"branch": "main"}}}
	rows[2].Model = "opus 5.5 high"
	rows[0].Model = "sonnet 5.5"
	rendered := RenderPickRows(rows, testSessions, Panel{View: TreeView, Width: 39, Marks: testMarks})[1:5]
	var got []string
	for _, r := range rendered {
		got = append(got, escape.ReplaceAllString(r.Display(), ""))
	}
	check(t, got, []string{
		" ? ✳  gamma",
		"   ● .0 ✳  agent-a                 5m\n           ⎇ main · t",
		"   ? .1 ✳  agent-a                 4m",
		"   ◆  omega                        3h",
	})
	rendered[1].Open = true
	if d := escape.ReplaceAllString(rendered[1].Display(), ""); !strings.Contains(d, "\n           opus 5.5 high") {
		t.Errorf("open row with model = %q, want opus 5.5 high in details", d)
	}
}

// An agent on its way to a new session shows as both: the old one's name
// dim, the new one on a line under it in the move's colour, with the step
// at the right edge; under an owner, and where the name or the columns take
// lines of their own, too.
func TestRenderMove(t *testing.T) {
	agent := func(target, pane, window, owner string) Row {
		return Row{
			Target: target, Pane: pane, Session: "proj-a", Window: window, State: "working", Rank: 2, Age: "9s", Context: 91,
			Command: "agent-a", IsAgent: true, Move: "writing", OwnerPane: owner, Labels: []Label{{Source: "git", Text: "⎇ main"}},
		}
	}
	rows := []Row{
		agent("proj-a:1.1", "%1", "alpha", ""),
		agent("proj-a:2.1", "%2", "beta", "%1"),
		agent("proj-a:3.1", "%3", "a-window-with-a-name-longer-than-the-row", ""),
	}
	p := Panel{View: TreeView, Width: 39, Marks: testMarks, Col: Colours{Move: "#010203", Dim: "#040506"}}
	got := RenderPickRows(rows, []string{"proj-a"}, p)
	var text []string
	for _, r := range got[1:] {
		text = append(text, escape.ReplaceAllString(r.Display(), ""))
	}
	check(t, text, []string{
		" ● ✳  alpha                   91%  9s\n   └ ↻ alpha                  writing\n      ⎇ main",
		" ● └ ✳  beta                  91%  9s\n     └ ↻ beta                 writing\n        ⎇ main",
		" ● ✳  a-window-with-a-name-l… 91%  9s\n   └ ↻ a-window-with-a-name-… writing\n      ⎇ main",
	})
	for _, want := range []string{"\x1b[38;2;4;5;6malpha", "\x1b[38;2;1;2;3m└ ↻ alpha"} {
		if !strings.Contains(got[1].Display(), want) {
			t.Errorf("row %q has no %q", got[1].Display(), want)
		}
	}
	rows[0].Task, rows[0].TaskTitle = "tool/a", "The task"
	p.View = StateView
	item := RenderPickRows(rows[:1], nil, p)
	check(t, []string{escape.ReplaceAllString(item[1].Display(), "")}, []string{
		" ● ✳  The task                91%  9s\n   └ ↻ alpha                  writing\n      ⎇ main",
	})
}

// A row's labels have their colours: a move's and a branch's, the others
// dim, also where the line is cut and where an open row breaks it.
func TestLabelColours(t *testing.T) {
	const move, branch, dim, off = "\x1b[38;2;1;1;1m", "\x1b[38;2;2;2;2m", "\x1b[38;2;3;3;3m", "\x1b[0m"
	col := Colours{Move: "#010101", Branch: "#020202", Dim: "#030303", Session: "#040404"}
	row := Row{
		Target: "proj-a:1.1", Session: "proj-a", Window: "alpha", Rank: 3, Age: "-", Command: "agent-a", IsAgent: true,
		HandoffIn: "8m", Model: "model-a high", Labels: []Label{{Source: "tool-a", Text: "↻ moved"}, {Source: "git", Text: "⎇ fix-the-long-name wt", Tokens: map[string]string{"branch": "fix-the-long-name"}}},
	}
	rows := RenderPickRows([]Row{row}, []string{"proj-a"}, Panel{View: TreeView, Width: 39, Marks: testMarks, Col: col})
	if want := "\x1b[1m\x1b[38;2;4;4;4m▸ proj-a"; !strings.HasPrefix(rows[0].Text, want) {
		t.Errorf("session line = %q, want %q first", rows[0].Text, want)
	}
	line := func(r PickRow) string { _, l, _ := strings.Cut(r.Display(), "\n"); return l }
	if got, want := line(rows[1]), "      "+branch+"⎇ fix-the-long-name wt"+off+dim+" · "+off+move+"↻ 8m"+off+dim+" …"+off; got != want {
		t.Errorf("labels = %q, want %q", got, want)
	}
	rows[1].Open = true
	if got, want := line(rows[1]), "      "+branch+"⎇ fix-the-long-name wt"+off+dim+" · "+off+move+"↻ 8m"+off+dim+" …"+off+
		"\n      "+branch+"⎇ fix-the-long-name wt"+off+dim+" · "+off+move+"↻ 8m"+off+dim+" ·"+off+
		"\n      "+move+"↻ moved"+off+
		"\n      "+dim+"model-a high"+off; got != want {
		t.Errorf("open labels = %q, want %q", got, want)
	}
	col.Branch = "default"
	rows = RenderPickRows([]Row{row}, []string{"proj-a"}, Panel{View: TreeView, Width: 39, Marks: testMarks, Col: col})
	if got := line(rows[1]); !strings.Contains(got, dim+"⎇ fix") {
		t.Errorf("a branch with no colour = %q, want it dim", got)
	}
}

// A row's jobs count sits right-aligned on line two in its colour while
// a long branch truncates on the left.
func TestJobsLabelFirst(t *testing.T) {
	const jobs, branch, off = "\x1b[38;2;1;1;1m", "\x1b[38;2;2;2;2m", "\x1b[0m"
	col := Colours{Jobs: "#010101", Branch: "#020202", Dim: "#030303"}
	row := Row{
		Target: "proj-a:1.1", Session: "proj-a", Window: "alpha", Rank: 1, Age: "1m", Command: "agent-a", IsAgent: true, State: "done",
		Labels: []Label{
			{Source: "git", Text: "⎇ a-very-long-branch-name-for-a-test wt", Tokens: map[string]string{"branch": "a-very-long-branch-name-for-a-test"}},
			{Source: "jobs", Text: "⧗ 1 job", Tokens: map[string]string{JobsToken: "1"}},
		},
	}
	rows := RenderPickRows([]Row{row}, []string{"proj-a"}, Panel{View: TreeView, Width: 39, Marks: testMarks, Col: col})
	_, line, _ := strings.Cut(rows[1].Display(), "\n")
	if want := " " + jobs + "⧗1" + off; !strings.HasSuffix(line, want) {
		t.Errorf("labels = %q, want them to end with %q", line, want)
	}
	if !strings.HasPrefix(line, "      "+branch+"⎇ a-very") {
		t.Errorf("labels = %q, want the branch on the left", line)
	}
}

// modelRow is an agent's row with a model and the main branch.
func modelRow(window, model, name string, effort int) Row {
	return Row{
		Target: "proj-a:1.0", Pane: "%1", WindowID: "@1", Session: "proj-a", Window: window, State: "working", Rank: 2,
		Age: "3m", Context: 60, Command: "agent-a", IsAgent: true, Model: model, ModelName: name, Effort: effort,
		Labels: []Label{{Source: "git", Text: "⎇ main", Tokens: map[string]string{"branch": "main"}}},
	}
}

// The model column is as wide as its longest name. A name too long for
// what is left takes a line of its own; a row with no model leaves the
// column blank; a row with a role, and a model too long for the column,
// have the model on line two. No line is wider than the panel.
func TestModelColumn(t *testing.T) {
	rows := []Row{
		modelRow("short", "opus 5.5 high", "opus", 3),
		modelRow("a-name-of-25-characters-x", "sonnet 5.5 max", "sonnet", 5),
		modelRow("none", "", "", 0),
		modelRow("with-role", "opus 5.5 high", "opus", 3),
		modelRow("long-model", "model-x high", "model-x", 3),
	}
	rows[3].Role = "role-w"
	for i := range rows {
		rows[i].Target = "proj-a:" + string(rune('1'+i)) + ".0"
	}
	p := Panel{View: TreeView, Width: 39, Marks: testMarks}
	var got []string
	for _, r := range RenderPickRows(rows, []string{"proj-a"}, p)[1:] {
		got = append(got, escape.ReplaceAllString(r.Display(), ""))
	}
	check(t, got, []string{
		" ● ✳  short            opus   60%  3m\n      ⎇ main",
		" ● ✳  a-name-of-25-ch… sonnet 60%  3m\n      ⎇ main",
		" ● ✳  none                    60%  3m\n      ⎇ main",
		" ● ✳  with-role   role-w      60%  3m\n      ⎇ main",
		" ● ✳  long-model              60%  3m\n      ⎇ main",
	})
	for l := range strings.SplitSeq(strings.Join(got, "\n"), "\n") {
		if n := utf8.RuneCountInString(l); n > p.Width {
			t.Errorf("line of %d characters: %q", n, l)
		}
	}
	p.View = StateView
	if state := shown(RenderPickRows(rows[:1], nil, p)); state[1] != "=proj-a:1.0| ● ✳  short              opus 60%  3m\n      ⎇ main" {
		t.Errorf("by state: %q", state[1])
	}
	p.View, p.Width = TreeView, 20
	for _, r := range RenderPickRows(rows, []string{"proj-a"}, p)[1:] {
		if strings.Contains(escape.ReplaceAllString(r.Text, ""), "opus") {
			t.Errorf("a narrow panel has a model column: %q", r.Text)
		}
	}
}

// The cursor's row keeps line one unchanged (model stays in the model
// column) and shows full model and tokens in context below line two.
func TestOpenRowTokens(t *testing.T) {
	p := Panel{View: TreeView, Width: 39, Marks: testMarks, Col: Colours{Failed: "#030303"}}
	r := modelRow("short", "opus 5.5 high", "opus", 3)
	r.Context, r.ContextTokens = 88, 142_000
	row := RenderPickRows([]Row{r}, []string{"proj-a"}, p)[1]
	first := func(r PickRow) string { l, _, _ := strings.Cut(r.Display(), "\n"); return l }
	gap := strings.Repeat(" ", 13)
	if got, want := escape.ReplaceAllString(first(row), ""), " ● ✳  short"+gap+" opus 88%  3m"; got != want {
		t.Errorf("closed row = %q, want %q", got, want)
	}
	row.Open = true
	if got, want := escape.ReplaceAllString(first(row), ""), " ● ✳  short"+gap+" opus 88%  3m"; got != want {
		t.Errorf("open row = %q, want %q", got, want)
	}
	if d := escape.ReplaceAllString(row.Display(), ""); !strings.Contains(d, "opus 5.5 high · 142k in context") {
		t.Errorf("open row = %q, want model and tokens in context", d)
	}
	r.ContextTokens = 0
	row = RenderPickRows([]Row{r}, []string{"proj-a"}, p)[1]
	row.Open = true
	if d := escape.ReplaceAllString(row.Display(), ""); !strings.Contains(d, "\n      opus 5.5 high") || strings.Contains(d, "in context") {
		t.Errorf("open row with no count = %q, want model without tokens", d)
	}
	for n, want := range map[int64]string{980: "980", 142_000: "142k", 1_200_000: "1.2M"} {
		if got := tokenCount(n); got != want {
			t.Errorf("tokenCount(%d) = %q, want %q", n, got, want)
		}
	}
}

// The cursor's row keeps lines one and two identical to closed and adds
// the full model below line two in its effort colour.
func TestModelColumnOpen(t *testing.T) {
	p := Panel{View: TreeView, Width: 39, Marks: testMarks, Col: Colours{Dim: "#010101", Branch: "#010101", Effort: [EffortLevels]string{2: "#020202"}}}
	row := RenderPickRows([]Row{modelRow("short", "opus 5.5 high", "opus", 3)}, []string{"proj-a"}, p)[1]
	const effort, off = "\x1b[38;2;2;2;2m", "\x1b[0m"
	closed := row.Display()
	if !strings.Contains(closed, effort+"opus") || !strings.Contains(closed, "\n") {
		t.Errorf("closed row = %q", closed)
	}
	row.Open = true
	if got, want := row.Display(), closed+"\n      "+effort+"opus 5.5 high"+off; got != want {
		t.Errorf("open row = %q, want %q", got, want)
	}
}

// An idle agent whose cache is warm shows for how long on its second line,
// louder the longer, and once it went cold, why; one with no cache state
// shows nothing of it.
func TestRowWarm(t *testing.T) {
	const peach, red, off = "\x1b[38;2;1;1;1m", "\x1b[38;2;2;2;2m", "\x1b[0m"
	col := Colours{Warm: "#010101", Cold: "#020202", Dim: "#030303"}
	line := func(r Row) string {
		rows := RenderPickRows([]Row{r}, []string{"proj-a"}, Panel{View: TreeView, Width: 39, Marks: testMarks, Col: col})
		_, l, _ := strings.Cut(rows[1].Display(), "\n")
		return l
	}
	row := Row{Target: "proj-a:1.1", Session: "proj-a", Window: "alpha", Rank: 3, Age: "-", Command: "agent-a", IsAgent: true}
	if got := line(row); strings.Contains(got, "♨") {
		t.Errorf("never warmed: %q", got)
	}
	for _, tc := range []struct {
		age  int64
		cold bool
		why  string
		want string
	}{
		{age: 2 * 3600, want: "♨  2h"},
		{age: 5 * 3600, want: peach + "♨  5h" + off},
		{age: 13 * 3600, want: red + "♨  13h" + off},
		{age: 25 * 3600, cold: true, want: red + "cold" + off},
		{age: 25 * 3600, cold: true, why: "24h over", want: red + "cold · 24h over" + off},
	} {
		r := row
		r.WarmSince, r.WarmAge, r.Cold, r.ColdWhy = 1, tc.age, tc.cold, tc.why
		if got := line(r); !strings.Contains(got, tc.want) {
			t.Errorf("warm for %ds: %q, want %q in it", tc.age, got, tc.want)
		}
	}
}

func TestPanelOptionALineTwo(t *testing.T) {
	t.Parallel()
	col := Colours{
		Branch: "#94e2d5", Jobs: "#f9e2af", Warm: "#fab387", Cold: "#f38ba8",
		Move: "#f5c2e7", Dim: "#7f849c", Working: "#89b4fa",
		Effort: [EffortLevels]string{"#6c7086", "#89b4fa", "#fab387", "#f38ba8", "#cba6f7"},
	}
	p := Panel{View: TreeView, Width: 39, Marks: testMarks, Col: col}

	t.Run("clean main shows line 2 closed", func(t *testing.T) {
		t.Parallel()
		r := modelRow("proj-d", "opus 5.5 high", "opus", 3)
		row := RenderPickRows([]Row{r}, []string{"proj-a"}, p)[1]
		lines := strings.Split(escape.ReplaceAllString(row.Display(), ""), "\n")
		if len(lines) != 2 {
			t.Fatalf("clean main lines = %d (%q), want 2", len(lines), row.Display())
		}
		if !strings.Contains(lines[1], "⎇ main") {
			t.Errorf("line 2 = %q, want ⎇ main", lines[1])
		}
	})

	t.Run("live indicators right-aligned without shifting branch", func(t *testing.T) {
		t.Parallel()
		base := modelRow("work", "opus 5.5 high", "opus", 3)
		base.Labels = []Label{{Source: "git", Text: "⎇ main ↑1", Tokens: map[string]string{"branch": "main"}}}
		withLive := base
		withLive.WarmSince, withLive.WarmAge = 1, 7
		withLive.Labels = append(slices.Clone(base.Labels), Label{Source: "jobs", Text: "⧗ 2 jobs", Tokens: map[string]string{JobsToken: "2"}})
		withLive.Procs = []BoxProc{{PID: 1, Command: "node dev", Age: "3m"}}

		lBase := strings.Split(escape.ReplaceAllString(RenderPickRows([]Row{base}, []string{"proj-a"}, p)[1].Display(), ""), "\n")[1]
		lLive := strings.Split(escape.ReplaceAllString(RenderPickRows([]Row{withLive}, []string{"proj-a"}, p)[1].Display(), ""), "\n")[1]
		if strings.Index(lBase, "⎇ main ↑1") != strings.Index(lLive, "⎇ main ↑1") {
			t.Errorf("branch shifted:\nbase: %q\nlive: %q", lBase, lLive)
		}
		if !strings.HasSuffix(lLive, "⧗2 ▣ 1") {
			t.Errorf("live line 2 = %q, want suffix ⧗2 ▣ 1", lLive)
		}
	})

	t.Run("long branch truncates while right side stays intact", func(t *testing.T) {
		t.Parallel()
		r := modelRow("proj-e", "gemini 3 pro high", "gemini", 3)
		r.WarmSince, r.WarmAge, r.Cold, r.ColdWhy = 1, 7200, true, "under 40k"
		r.Labels = []Label{
			{Source: "git", Text: "⎇ w-mic-gain-very-long-branch-name", Tokens: map[string]string{"branch": "w-mic-gain-very-long-branch-name"}},
			{Source: "jobs", Text: "⧗ 1 job", Tokens: map[string]string{JobsToken: "1"}},
		}
		r.Procs = []BoxProc{{PID: 1, Command: "node", Age: "1m"}, {PID: 2, Command: "adb", Age: "2m"}}
		l2 := strings.Split(escape.ReplaceAllString(RenderPickRows([]Row{r}, []string{"proj-a"}, p)[1].Display(), ""), "\n")[1]
		if !strings.HasSuffix(l2, "cold · under 40k ⧗1 ▣ 2") {
			t.Errorf("line 2 = %q, want intact right side", l2)
		}
		if !strings.Contains(l2, "…") {
			t.Errorf("line 2 = %q, want truncated branch with …", l2)
		}
	})

	t.Run("long name truncates on line 1 without wrapping columns", func(t *testing.T) {
		t.Parallel()
		r := modelRow("a-very-long-window-name-that-overflows", "opus 5.5 high", "opus", 3)
		lines := strings.Split(escape.ReplaceAllString(RenderPickRows([]Row{r}, []string{"proj-a"}, p)[1].Display(), ""), "\n")
		if len(lines) != 2 {
			t.Fatalf("lines = %d (%q), want 2", len(lines), strings.Join(lines, "\n"))
		}
		if !strings.Contains(lines[0], "…") || !strings.Contains(lines[0], "opus") || !strings.Contains(lines[0], "60%") || !strings.Contains(lines[0], "3m") {
			t.Errorf("line 1 = %q, want truncated name with opus, 60%%, 3m on line 1", lines[0])
		}
	})
	t.Run("outside git shows shortened folder", func(t *testing.T) {
		t.Parallel()
		r := Row{
			Target: "proj-a:1.0", Pane: "%1", WindowID: "@1", Session: "proj-a", Window: "notes",
			Rank: 3, Age: "-", IdleAge: "10m", Command: "agent-a", IsAgent: true, Cwd: "/work/docs/notes",
			WarmSince: 1, WarmAge: 600,
		}
		lines := strings.Split(escape.ReplaceAllString(RenderPickRows([]Row{r}, []string{"proj-a"}, p)[1].Display(), ""), "\n")
		if len(lines) != 2 {
			t.Fatalf("lines = %d, want 2", len(lines))
		}
		if !strings.Contains(lines[1], "…/docs/notes") || !strings.Contains(lines[1], "♨  10m") {
			t.Errorf("line 2 = %q, want shortened folder left and warm right", lines[1])
		}
	})

	t.Run("by-state view and task rows follow Option A", func(t *testing.T) {
		t.Parallel()
		r := modelRow("worker", "opus 5.5 high", "opus", 3)
		r.Owner = "boss"
		r.Task, r.TaskTitle = "wb/1", "panel task"
		r.Jobs = []PaneJob{{Summary: "go test ./...", Age: "2m"}}
		sp := p
		sp.View = StateView
		row := RenderPickRows([]Row{r}, []string{"proj-a"}, sp)[1]
		lines := strings.Split(escape.ReplaceAllString(row.Display(), ""), "\n")
		if len(lines) != 2 {
			t.Fatalf("lines = %d, want 2", len(lines))
		}
		if !strings.Contains(lines[1], "← boss · ⎇ main") || !strings.HasSuffix(lines[1], "⧗1") {
			t.Errorf("by-state task line 2 = %q, want ← boss · ⎇ main left and ⧗1 right", lines[1])
		}
	})
}

func TestPanelOptionAOpenRow(t *testing.T) {
	t.Parallel()
	col := Colours{
		Branch: "#94e2d5", Jobs: "#f9e2af", Warm: "#fab387", Cold: "#f38ba8",
		Dim: "#7f849c", Working: "#89b4fa",
		Effort: [EffortLevels]string{"#6c7086", "#89b4fa", "#fab387", "#f38ba8", "#cba6f7"},
	}
	p := Panel{View: TreeView, Width: 39, Marks: testMarks, Col: col}

	r := modelRow("a-very-long-window-name-that-overflows", "opus 5.5 high", "opus", 3)
	r.ContextTokens = 610_000
	r.WarmSince, r.WarmAge, r.Cold, r.ColdWhy = 1, 7200, true, "under 40k"
	r.Jobs = []PaneJob{{Summary: "go test ./...", Age: "2m"}}
	r.Procs = []BoxProc{
		{PID: 1, Command: "node dev-server", Age: "3m", Cwd: "/home/u/proj-a"},
		{PID: 2, Command: "adb fork-server", Age: "2d", Cwd: "/home/u/proj-b"},
		{PID: 3, Command: "sway --config /tmp/c", Age: "1h", Cwd: "/home/u"},
		{PID: 4, Command: "python3 -m http.server", Age: "5m", Cwd: "/home/u/proj-c"},
		{PID: 5, Command: "esbuild --watch", Age: "4m", Cwd: "/home/u/proj-c"},
	}
	row := RenderPickRows([]Row{r}, []string{"proj-a"}, p)[1]
	closedLines := strings.Split(row.Display(), "\n")
	row.Open = true
	openLines := strings.Split(row.Display(), "\n")
	if len(closedLines) != 2 || len(openLines) < 7 {
		t.Fatalf("closed=%d open=%d lines\nopen:\n%s", len(closedLines), len(openLines), escape.ReplaceAllString(row.Display(), ""))
	}
	if openLines[0] != closedLines[0] || openLines[1] != closedLines[1] {
		t.Errorf("open lines 1-2 differ from closed:\nclosed:\n%s\n%s\nopen:\n%s\n%s", closedLines[0], closedLines[1], openLines[0], openLines[1])
	}
	details := escape.ReplaceAllString(strings.Join(openLines[2:], "\n"), "")
	for _, want := range []string{
		"opus 5.5 high · 610k in context",
		"a-very-long-window-name-that-",
		"overflows",
		"⧗ go test ./... 2m",
		"▣ node dev-",
		"▣ adb fork-",
		"▣ sway --config",
		"+2 more",
	} {
		if !strings.Contains(details, want) {
			t.Errorf("open details missing %q:\n%s", want, details)
		}
	}
	if strings.Contains(details, "python3") || strings.Contains(details, "esbuild") {
		t.Errorf("open details should cap at 3 procs:\n%s", details)
	}
	if strings.Contains(details, "cold · under 40k") || strings.Contains(details, "⎇ main") {
		t.Errorf("open details must not repeat line 2:\n%s", details)
	}

	// Short name is not repeated in open details.
	short := modelRow("short", "opus 5.5 high", "opus", 3)
	sRow := RenderPickRows([]Row{short}, []string{"proj-a"}, p)[1]
	sRow.Open = true
	sOpen := strings.Split(escape.ReplaceAllString(sRow.Display(), ""), "\n")
	if len(sOpen) != 3 || strings.Contains(sOpen[2], "short") {
		t.Errorf("short open row = %q, want only model detail line", strings.Join(sOpen, "\n"))
	}

	// Cut left-side labels (long worktree branch + trailing jobgate wait)
	// expand below line 2 when open without repeating right-side indicators.
	cut := modelRow("panel-layout", "opus 5.5 high", "opus", 3)
	cut.WarmSince, cut.WarmAge, cut.Cold, cut.ColdWhy = 1, 7200, true, "under 40k"
	cut.Labels = []Label{
		{Source: "git", Text: "⎇ w-stable-panel-row-layout-option-a-261216-2258 wt ↑2 *", Tokens: map[string]string{"branch": "w-stable-panel-row-layout-option-a-261216-2258", "worktree": "1"}},
		{Source: "jobgate", Text: "waiting for resources: memory low"},
	}
	cutRow := RenderPickRows([]Row{cut}, []string{"proj-a"}, p)[1]
	cutClosed := strings.Split(cutRow.Display(), "\n")
	cutRow.Open = true
	cutOpen := strings.Split(cutRow.Display(), "\n")
	if cutOpen[0] != cutClosed[0] || cutOpen[1] != cutClosed[1] {
		t.Errorf("cut-label open lines 1-2 differ from closed")
	}
	cutDetails := escape.ReplaceAllString(strings.Join(cutOpen[2:], "\n"), "")
	for _, want := range []string{"wt ↑2 *", "waiting for resources: memory", "low", "opus 5.5 high"} {
		if !strings.Contains(cutDetails, want) {
			t.Errorf("cut-label open details missing %q:\n%s", want, cutDetails)
		}
	}
	if strings.Contains(cutDetails, "cold · under 40k") {
		t.Errorf("cut-label open details must not repeat right-side cold reason:\n%s", cutDetails)
	}
}

func TestColouredShortSlice(t *testing.T) {
	t.Parallel()
	const red = "\x1b[31m"
	const blue = "\x1b[34m"
	const off = "\x1b[0m"

	cases := []struct {
		name    string
		s       string
		colours []string
		want    string
	}{
		{"nil colours", "abc", nil, "abc" + off},
		{"shorter than runes", "a·bc", []string{red, blue}, red + "a" + off + blue + "·" + off + "bc" + off},
		{"exact length", "ab", []string{red, blue}, red + "a" + off + blue + "b" + off},
		{"longer than runes", "a", []string{red, blue}, red + "a" + off},
		{"empty string", "", nil, off},
	}
	for _, tc := range cases {
		if got := coloured(tc.s, tc.colours); got != tc.want {
			t.Errorf("%s: coloured(%q, %v) = %q, want %q", tc.name, tc.s, tc.colours, got, tc.want)
		}
	}

	// Open row with wrapped labels containing extra spaces must not panic.
	row := PickRow{
		Text:  "row",
		Open:  true,
		width: 12,
		Labels: []LabelText{
			{Text: "  alpha   beta  ", Colour: red},
			{Text: "gamma   delta", Colour: blue},
		},
	}
	if got := escape.ReplaceAllString(row.Display(), ""); !strings.Contains(got, "delta") {
		t.Errorf("wrapped open row missing label text: %q", got)
	}
}

// Wide runes (2 terminal cells each) are truncated and aligned by cell width
// in both panel rows and session picker rows.
func TestWideRuneCellTruncation(t *testing.T) {
	t.Parallel()
	wide := strings.Repeat("世界", 12) // 24 runes, 48 cells
	p := Panel{View: TreeView, Width: 30, Marks: testMarks}
	row := Row{
		Target: "proj-a:1.0", Session: "proj-a", Window: wide,
		State: "working", Rank: 2, Age: "1m", Command: "agent-a", IsAgent: true,
		Labels: []Label{{Source: "git", Text: "⎇ " + wide}},
	}
	pr := RenderPickRows([]Row{row}, []string{"proj-a"}, p)[1]
	for i, l := range strings.Split(escape.ReplaceAllString(pr.Display(), ""), "\n") {
		if w := draw.Width(l); w > p.Width {
			t.Errorf("panel line %d width = %d > %d: %q", i, w, p.Width, l)
		}
		if !strings.Contains(l, "…") {
			t.Errorf("panel line %d should be truncated with ellipsis: %q", i, l)
		}
	}
	pr.Open = true
	openLines := strings.Split(escape.ReplaceAllString(pr.Display(), ""), "\n")
	if len(openLines) <= 2 {
		t.Fatalf("open panel row should expand wrapped lines, got %d:\n%s", len(openLines), strings.Join(openLines, "\n"))
	}
	for i, l := range openLines {
		if w := draw.Width(l); w > p.Width {
			t.Errorf("open panel line %d width = %d > %d: %q", i, w, p.Width, l)
		}
	}
	if got := wrap("世界", 1, 1); len(got) != 2 || got[0] != "世" || got[1] != "界" {
		t.Errorf("wrap wide runes with room 1 = %q, want [世 界]", got)
	}
	if got := wrap("世-界世界", 4, 4); len(got) != 3 || got[0] != "世-" || got[1] != "界世" || got[2] != "界" {
		t.Errorf("wrap wide runes with hyphen = %q, want [世- 界世 界]", got)
	}

	sRows := RenderSessionRows(
		[]string{wide},
		[]Window{{Session: wide, Name: wide}},
		Colours{},
	)
	if len(sRows) != 1 {
		t.Fatalf("got %d session rows, want 1", len(sRows))
	}
	// Session head is cut to 14 cells (7 wide runes), then " ", then "  ", then window name cut to 16 cells (8 wide runes).
	want := strings.Repeat("世界", 3) + "世" + "   " + strings.Repeat("世界", 4)
	if sRows[0].Display != want {
		t.Errorf("session row = %q (width %d), want %q (width %d)", sRows[0].Display, draw.Width(sRows[0].Display), want, draw.Width(want))
	}
}
