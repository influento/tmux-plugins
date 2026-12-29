package sidebar

import (
	"slices"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/internal/layout"
)

// cell is a pane of a test layout.
func cell(id string, x, y, w, h int) layout.Cell {
	return layout.Cell{Type: layout.Pane, ID: id, X: x, Y: y, W: w, H: h}
}

func active(c layout.Cell) layout.Cell {
	c.Active = true
	return c
}

func beside(cells ...layout.Cell) layout.Cell { return parent(layout.Horizontal, cells) }

func above(cells ...layout.Cell) layout.Cell { return parent(layout.Vertical, cells) }

// parent is the split that spans cells, given left to right or top down.
func parent(kind string, cells []layout.Cell) layout.Cell {
	first, last := cells[0], cells[len(cells)-1]
	return layout.Cell{
		Type: kind, X: first.X, Y: first.Y,
		W: last.X + last.W - first.X, H: last.Y + last.H - first.Y, Cells: cells,
	}
}

func layoutOf(root layout.Cell) layout.Layout {
	return layout.Layout{Version: 2, Root: root}.Numbered()
}

// geometry is a layout as text: "%1@41,0 79x30*", * for the active pane.
func geometry(l layout.Layout) string {
	var out []string
	var walk func(c layout.Cell)
	walk = func(c layout.Cell) {
		if c.Type == layout.Pane {
			s := c.ID + "@" + strings.ReplaceAll(sizeStr(c.X, c.Y), " ", ",") + " " + strings.ReplaceAll(sizeStr(c.W, c.H), " ", "x")
			if c.Active {
				s += "*"
			}
			out = append(out, s)
			return
		}
		for _, k := range c.Cells {
			walk(k)
		}
	}
	walk(l.Root)
	return strings.Join(out, " ")
}

// commands splits a command list, which must not end in ";".
func commands(t *testing.T, args []string) []string {
	t.Helper()
	if len(args) == 0 || args[len(args)-1] == ";" {
		t.Fatalf("a command list that ends in nothing: %q", args)
	}
	return strings.Split(strings.Join(args, " "), " ; ")
}

func equalCommands(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestPanelWidth(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ want, w, width int }{
		{0, 120, 40},
		{-1, 120, 40},
		{30, 120, 30},
		{40, 81, 40},
		{40, 80, 39}, // half of what the border leaves
		{40, 1, 1},
	} {
		if got := panelWidth(tc.want, tc.w); got != tc.width {
			t.Errorf("panelWidth(%d, %d) = %d, want %d", tc.want, tc.w, got, tc.width)
		}
	}
}

func TestCraft(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		main  layout.Cell
		focus bool
		want  string
		cells int // the root's children
	}{
		{"one pane", active(cell("%1", 0, 0, 120, 30)), false, "%9@0,0 40x30 %1@41,0 79x30*", 2},
		{"the panel has the focus", active(cell("%1", 0, 0, 120, 30)), true, "%9@0,0 40x30* %1@41,0 79x30", 2},
		{
			"a row joins the root", beside(cell("%1", 0, 0, 60, 30), cell("%2", 61, 0, 60, 30)), false,
			"%9@0,0 40x30 %1@41,0 39x30 %2@81,0 39x30", 3,
		},
		{
			"a column stays a split", above(cell("%1", 0, 0, 120, 14), cell("%2", 0, 15, 120, 14)), false,
			"%9@0,0 40x30 %1@41,0 79x15 %2@41,16 79x14", 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := craft(layoutOf(tc.main), 120, 30, "%9", 40, tc.focus)
			if g := geometry(got); g != tc.want {
				t.Errorf("got %s, want %s", g, tc.want)
			}
			if got.Root.Type != layout.Horizontal || len(got.Root.Cells) != tc.cells {
				t.Errorf("root %q with %d children, want h with %d", got.Root.Type, len(got.Root.Cells), tc.cells)
			}
			if first := got.Root.Cells[0]; first.Index == nil || *first.Index != 0 {
				t.Errorf("the panel's index is not 0")
			}
		})
	}
}

// withPanel is a 120×30 window whose main area holds %1 and %2, the panel
// %9 at the left; saved is its OptMain.
func withPanel(saved string) window {
	return window{
		id: "@1", width: 120, height: 30, size: "120 30", main: saved,
		layout: layoutOf(beside(cell("%9", 0, 0, 40, 30), cell("%1", 41, 0, 39, 30), active(cell("%2", 81, 0, 39, 30)))).String(),
	}
}

func savedRow(a, b string) string {
	return layoutOf(beside(active(cell(a, 0, 0, 90, 30)), cell(b, 91, 0, 29, 30))).String()
}

const (
	nowMain   = "%1@41,0 39x30 %2@81,0 39x30*"
	savedMain = "%1@0,0 90x30* %2@91,0 29x30"
)

func TestMainSaved(t *testing.T) {
	t.Parallel()
	alone := window{layout: layoutOf(cell("%9", 0, 0, 120, 30)).String()}
	for _, tc := range []struct {
		name string
		w    window
		want string // "" for no main area
	}{
		{"same panes", withPanel(savedRow("%1", "%2")), savedMain},
		{"same panes, swapped", withPanel(savedRow("%2", "%1")), "%2@0,0 90x30* %1@91,0 29x30"},
		{"another pane", withPanel(savedRow("%1", "%3")), nowMain},
		{"nothing saved", withPanel(""), nowMain},
		{"the panel alone", alone, ""},
		{"no layout", window{main: savedRow("%1", "%2")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := mainSaved(tc.w, "%9")
			if ok != (tc.want != "") {
				t.Fatalf("ok = %v", ok)
			}
			if ok && geometry(got) != tc.want {
				t.Errorf("got %s, want %s", geometry(got), tc.want)
			}
		})
	}
}

func TestLandingPane(t *testing.T) {
	t.Parallel()
	quiet := layoutOf(beside(cell("%9", 0, 0, 40, 30), cell("%2", 41, 0, 39, 30), cell("%1", 81, 0, 39, 30))).String()
	for _, tc := range []struct {
		name string
		w    window
		want string
	}{
		{"the saved active pane", withPanel(savedRow("%1", "%2")), "%1"},
		{"no active pane", window{layout: quiet}, "%1"},
		{"the panel alone", window{layout: layoutOf(cell("%9", 0, 0, 120, 30)).String()}, ""},
	} {
		if got := landingPane(tc.w, "%9"); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDecideKeep(t *testing.T) {
	t.Parallel()
	same := withPanel(savedRow("%1", "%2"))
	resized := same
	resized.size = "200 50"
	for _, tc := range []struct {
		name     string
		w        window
		at       place
		want     string
		saveOnly bool
	}{
		{"the window's size changed", resized, place{inPlace: true, width: 40}, savedMain, false},
		{"in place at its width", same, place{inPlace: true, width: 40}, nowMain, true},
		{"in place at another width", same, place{inPlace: true, width: 55}, savedMain, false},
		{"out of place", same, place{inPlace: false, width: 40}, nowMain, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			main, saveOnly := decideKeep(tc.w, "%9", tc.at, 40)
			if got := geometry(main); got != tc.want || saveOnly != tc.saveOnly {
				t.Errorf("got %s, save only %v; want %s, %v", got, saveOnly, tc.want, tc.saveOnly)
			}
		})
	}
}

func TestPlanAdopt(t *testing.T) {
	t.Parallel()
	saved, err := layout.Parse(savedRow("%1", "%2")) // %1 is active
	if err != nil {
		t.Fatal(err)
	}
	panel := livePane{id: "%9", cwd: "/panel", pid: 90}
	one := livePane{id: "%1", left: 41, cwd: "/one", pid: 10}
	two := livePane{id: "%2", left: 81, cwd: "/two", pid: 20}
	noFolder := one
	noFolder.cwd = ""
	for _, tc := range []struct {
		name string
		last string
		live []livePane
		want []string // nil: nothing to adopt
	}{
		{"no new pane", "%2", []livePane{panel, one, two}, nil},
		{"no main pane", "%2", []livePane{panel, {id: "%3", pid: 30}}, nil},
		{"a new pane outside the panel's column", "%2", []livePane{panel, one, two, {id: "%3", left: 40, pid: 30}}, nil},
		{
			"below the panel, to the pane that had the focus last", "%2",
			[]livePane{panel, one, two, {id: "%3", cwd: "/panel", pid: 30}},
			[]string{"move-pane -v -l 50% -s %3 -t %2", "respawn-pane -k -t %3 -c /two"},
		},
		{
			"beside the panel, to the saved active pane", "",
			[]livePane{panel, two, one, {id: "%3", left: 21, cwd: "/panel", pid: 30}},
			[]string{"move-pane -h -l 50% -s %3 -t %1", "respawn-pane -k -t %3 -c /one"},
		},
		{
			"neither is there: the first main pane", "%7",
			[]livePane{panel, two, {id: "%3", cwd: "/two", pid: 30}},
			[]string{"move-pane -v -l 50% -s %3 -t %2"}, // in its folder already
		},
		{
			"started with a command, and with no process", "%1",
			[]livePane{panel, one, {id: "%3", start: "top", cwd: "/panel", pid: 30}, {id: "%4", left: 21, cwd: "/panel"}},
			[]string{"move-pane -v -l 50% -s %3 -t %1", "move-pane -h -l 50% -s %4 -t %1"},
		},
		{
			"the target has no folder", "%1",
			[]livePane{panel, noFolder, {id: "%3", cwd: "/panel", pid: 30}},
			[]string{"move-pane -v -l 50% -s %3 -t %1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan, ok := planAdopt(window{last: tc.last}, saved, "%9", 40, tc.live)
			if ok != (tc.want != nil) {
				t.Fatalf("ok = %v, plan %+v", ok, plan)
			}
			if ok {
				equalCommands(t, commands(t, plan.args()), tc.want)
			}
		})
	}
}

func TestAdoptEven(t *testing.T) {
	t.Parallel()
	plan := adoptPlan{target: livePane{id: "%1"}, fresh: []freshPane{{id: "%3"}}}
	main := layoutOf(above(cell("%1", 0, 0, 79, 21), cell("%3", 0, 22, 79, 7)))
	got := plan.even(main).Root.Cells
	if got[0].H != 14 || got[1].H != 14 {
		t.Errorf("heights %d and %d, want 14 each", got[0].H, got[1].H)
	}
}

func TestIsFreshAge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		uptime, started float64
		want            bool
	}{
		{100, 99.5, true},
		{100, 98, true},
		{100, 97.99, false},
		{100, 100.5, true}, // the clocks differ by a tick
	} {
		if got := isFreshAge(tc.uptime, tc.started); got != tc.want {
			t.Errorf("isFreshAge(%v, %v) = %v", tc.uptime, tc.started, got)
		}
	}
}

func TestPickStepTarget(t *testing.T) {
	t.Parallel()
	ids, indexes := []string{"@1", "@2", "@3"}, []string{"1", "4", "10"}
	for _, tc := range []struct {
		at         int
		spec, want string
	}{
		{0, "+", "@2"},
		{2, "+", "@1"},
		{1, "-", "@1"},
		{0, "-", "@3"},
		{0, "4", "@2"},
		{0, "10", "@3"},
		{0, "2", ""},
	} {
		if got := pickStepTarget(ids, indexes, tc.at, tc.spec); got != tc.want {
			t.Errorf("%s from %d: %q, want %q", tc.spec, tc.at, got, tc.want)
		}
	}
}

func TestPickWheelTarget(t *testing.T) {
	t.Parallel()
	ids := []string{"@1", "@2", "@3"}
	for _, tc := range []struct {
		ids   []string
		at, n int
		want  string
	}{
		{ids, 0, 1, "@2"},
		{ids, 2, 2, "@2"},
		{ids, 0, -1, "@3"},
		{ids, 1, -5, "@3"},
		{ids, 1, 0, ""},
		{ids, 1, -3, ""},
		{nil, 0, 1, ""},
	} {
		if got := pickWheelTarget(tc.ids, tc.at, tc.n); got != tc.want {
			t.Errorf("%+d from %d: %q, want %q", tc.n, tc.at, got, tc.want)
		}
	}
}

func TestPlanFollow(t *testing.T) {
	t.Parallel()
	p := panel{window: "@1", went: "@1"}
	stale := panel{window: "@1", went: "@2"}
	for _, tc := range []struct {
		name string
		p    panel
		c    client
		ok   bool
		want followAct
	}{
		{"no client", p, client{}, false, followClose},
		{"the client elsewhere", p, client{window: "@2"}, true, followMove},
		{"the client where the cursor went", stale, client{window: "@2"}, true, followMove},
		{"the cursor elsewhere", stale, client{window: "@1"}, true, followPlace},
		{"all in place", p, client{window: "@1"}, true, followStay},
	} {
		if got := planFollow(tc.p, tc.c, tc.ok); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestPickElsewhere(t *testing.T) {
	t.Parallel()
	a1 := windowRow{id: "@1", session: "proj-a", active: true}
	a2 := windowRow{id: "@2", session: "proj-a"}
	a3 := windowRow{id: "@3", session: "proj-a", last: true}
	b4 := windowRow{id: "@4", session: "proj-b", last: true}
	b5 := windowRow{id: "@5", session: "proj-b", active: true}
	c6 := windowRow{id: "@6", session: "proj-c", active: true}
	for _, tc := range []struct {
		name  string
		rows  []windowRow
		avoid string
		skip  string
		want  string
	}{
		{"the session's last window", []windowRow{b5, a1, a2, a3}, "", "", "@3"},
		{"another of its windows", []windowRow{b5, a1, a2}, "", "", "@2"},
		{"another session's current window", []windowRow{a1, b4, b5}, "", "", "@5"},
		{"never the avoided session", []windowRow{a1, a2, a3, b4, b5}, "proj-a", "", "@5"},
		{"never a skipped session", []windowRow{a1, b5, c6}, "", "proj-b", "@6"},
		{"nowhere", []windowRow{a1}, "", "", ""},
	} {
		skip := func(session string) bool { return session == tc.skip }
		if got := pickElsewhere(tc.rows, "@1", tc.avoid, skip); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParseEvacTarget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		target string
		want   evacTarget
	}{
		{"=proj-a:", evacTarget{session: "proj-a", isSession: true}},
		{"=proj-a:2", evacTarget{session: "proj-a"}},
		{"=proj-a:2.1", evacTarget{session: "proj-a", isPane: true}},
		{"=proj-a:@3", evacTarget{session: "proj-a", window: "@3"}},
		{"=proj-a:@3.%4", evacTarget{session: "proj-a", isPane: true, window: "@3", pane: "%4"}},
		{"=proj-a:%4", evacTarget{session: "proj-a", isPane: true, pane: "%4"}},
		{"@3", evacTarget{session: "@3", window: "@3"}},
		{"%4", evacTarget{session: "%4", isPane: true, pane: "%4"}},
	} {
		if got := parseEvacTarget(tc.target); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.target, got, tc.want)
		}
	}
}

func TestEvacTargetFound(t *testing.T) {
	t.Parallel()
	at := evacPlace{session: "proj-a", window: "@3", pane: "%4", panes: "2"}
	for target, want := range map[string]bool{
		"@3": true, "@8": false, "%4": true, "%8": false,
		"=proj-a:": true, "=proj-a:2": true, "=proj-a:@3.%4": true, "=proj-a:@3.%8": false, "=proj-a:@8.%4": false,
	} {
		if got := parseEvacTarget(target).found(at); got != want {
			t.Errorf("%s: %v, want %v", target, got, want)
		}
	}
}

func TestPlanEvacuate(t *testing.T) {
	t.Parallel()
	ps := []panel{
		{pane: "%7", window: "@1", session: "proj-a"},
		{pane: "%8", window: "@2", session: "proj-a"},
		{pane: "%9", window: "@3", session: "proj-b"},
	}
	for _, tc := range []struct {
		name, target string
		at           evacPlace
		want         []string
		avoid        string
	}{
		{"a session", "=proj-a:", evacPlace{session: "proj-a", window: "@1", panes: "2"}, []string{"%7", "%8"}, "proj-a"},
		{"a session tmux gives no name for", "=proj-b:", evacPlace{}, []string{"%9"}, "proj-b"},
		{"a session by the start of its name", "proj:", evacPlace{session: "proj-b"}, []string{"%9"}, "proj-b"},
		{"a window", "@1", evacPlace{session: "proj-a", window: "@1", panes: "3"}, []string{"%7"}, ""},
		{"a window with no panel", "@6", evacPlace{session: "proj-a", window: "@6", panes: "3"}, nil, ""},
		{"the last pane beside the panel", "%1", evacPlace{window: "@1", pane: "%1", panes: "2"}, []string{"%7"}, ""},
		{"one pane of more", "%1", evacPlace{window: "@1", pane: "%1", panes: "3"}, nil, ""},
	} {
		hit, avoid := planEvacuate(parseEvacTarget(tc.target), tc.at, ps)
		var got []string
		for _, p := range hit {
			got = append(got, p.pane)
		}
		if !slices.Equal(got, tc.want) || avoid != tc.avoid {
			t.Errorf("%s: %q avoiding %q, want %q avoiding %q", tc.name, got, avoid, tc.want, tc.avoid)
		}
	}
}

func TestPresetStepArgs(t *testing.T) {
	t.Parallel()
	for what, want := range map[string]string{
		"next": "next-layout -t @1", "previous": "previous-layout -t @1", "tiled": "select-layout -t @1 tiled",
	} {
		if got := strings.Join(presetStepArgs("@1", what), " "); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
}

func TestMovedSize(t *testing.T) {
	t.Parallel()
	to := window{width: 80, height: 24}
	for _, tc := range []struct {
		c      client
		status int
		w, h   int
	}{
		{client{width: 120, height: 31}, 1, 120, 30},
		{client{width: 120, height: 31}, 0, 120, 31},
		{client{}, 1, 80, 24},
		{client{width: 120, height: 2}, 2, 80, 24},
	} {
		if w, h := movedSize(tc.c, to, tc.status); w != tc.w || h != tc.h {
			t.Errorf("%+v less %d: %d×%d, want %d×%d", tc.c, tc.status, w, h, tc.w, tc.h)
		}
	}
}

// forgotten is what forget("@1") must do.
var forgotten = []string{
	"set-option -wu -t @1 @sidebar_main", "set-option -wu -t @1 @sidebar_size",
	"set-option -wu -t @1 @sidebar_mark", "set-option -wu -t @1 @sidebar_last",
}

func TestBuildMoveArgs(t *testing.T) {
	t.Parallel()
	toMain := layoutOf(cell("%5", 0, 0, 120, 30))
	from := window{
		id: "@1", width: 120, height: 30,
		layout: layoutOf(beside(cell("%9", 0, 0, 40, 30), cell("%1", 41, 0, 79, 30))).String(),
	}
	alone := window{id: "@1", width: 120, height: 30, layout: layoutOf(cell("%9", 0, 0, 120, 30)).String()}
	leave := append(slices.Clone(forgotten), "labels @1",
		"select-layout -t @1 "+layoutOf(cell("%1", 0, 0, 120, 30)).String())
	arrive := func(focus bool) []string {
		left := cell("%9", 0, 0, 40, 30)
		left.Active = focus
		return []string{
			"set-option -w -t @2 @sidebar_main " + toMain.String(),
			"set-option -w -t @2 @sidebar_size 120 30",
			"set-option -w -t @2 @sidebar_last %5",
			"select-layout -t @2 " + layoutOf(beside(left, cell("%5", 41, 0, 79, 30))).String(),
			"set-option -w -F -t @2 @sidebar_mark " + markFormat,
		}
	}
	const off = "labels-off @2"
	const taken = "switch-client -c tty1 -t @2"
	for _, tc := range []struct {
		name          string
		from          window
		focused, take bool
		want          []string
	}{
		{
			"a go with the focus", from, true, true,
			slices.Concat([]string{off, "join-pane -h -b -f -l 40 -s %9 -t %5"}, leave, []string{taken}, arrive(true)),
		},
		{
			"a go without the focus", from, false, true,
			slices.Concat([]string{off, "join-pane -d -h -b -f -l 40 -s %9 -t %5"}, leave, []string{taken}, arrive(false)),
		},
		{
			"a follow with the focus", from, true, false,
			slices.Concat([]string{off, "join-pane -d -h -b -f -l 40 -s %9 -t %5", "select-pane -t %9"}, leave, arrive(true)),
		},
		{
			"a follow from a window that goes", alone, false, false,
			slices.Concat([]string{off, "join-pane -d -h -b -f -l 40 -s %9 -t %5"}, arrive(false)),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := buildMoveArgs(moving{
				client: client{name: "tty1"}, panel: panel{pane: "%9", active: tc.focused},
				from: tc.from, to: window{id: "@2", active: "%5"}, toMain: toMain, first: "%5",
				w: 120, h: 30, width: 40, take: tc.take,
				labelsOff: []string{"labels-off", "@2", ";"}, labels: []string{"labels", "@1", ";"},
			})
			equalCommands(t, commands(t, got), tc.want)
		})
	}
}

func TestBuildCloseArgs(t *testing.T) {
	t.Parallel()
	w := window{
		id: "@1", width: 120, height: 30,
		layout: layoutOf(beside(cell("%9", 0, 0, 40, 30), cell("%1", 41, 0, 79, 30))).String(),
	}
	full := []string{"labels @1", "select-layout -t @1 " + layoutOf(cell("%1", 0, 0, 120, 30)).String()}
	kill := append(slices.Clone(forgotten), "kill-pane -t %9")
	alone := window{id: "@1", layout: layoutOf(cell("%9", 0, 0, 120, 30)).String()}
	for _, tc := range []struct {
		name string
		c    closing
		want []string
	}{
		{"one of more", closing{w: w}, slices.Concat(kill, full)},
		{
			"the last, with a focus",
			closing{w: w, last: true, focus: "%1"},
			slices.Concat([]string{"set-option -gu @sidebar_open"}, kill, full, []string{"select-pane -t %1"}),
		},
		{"alone in its window", closing{w: alone}, kill},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.c.pane, tc.c.labels = "%9", []string{"labels", "@1", ";"}
			equalCommands(t, commands(t, buildCloseArgs(tc.c)), tc.want)
		})
	}
}

func TestLayOutArgs(t *testing.T) {
	t.Parallel()
	main := layoutOf(cell("%1", 0, 0, 120, 30))
	want := []string{
		"set-option", "-w", "-t", "@1", OptMain, main.String(), ";",
		"set-option", "-w", "-t", "@1", OptSize, "120 30", ";",
		"select-layout", "-t", "@1", layoutOf(beside(cell("%9", 0, 0, 40, 30), cell("%1", 41, 0, 79, 30))).String(),
	}
	if got := layOutArgs(window{id: "@1", width: 120, height: 30}, main, "%9", 40, false); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
