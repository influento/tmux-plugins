package layout

import (
	"slices"
	"testing"
)

// three is a 120×30 window: %0 on the left, %1 above %2 on the right.
const three = `{"V":2,"L":{"t":"h","w":120,"h":30,"x":0,"y":0,"c":[{"t":"p","w":60,"h":30,"x":0,"y":0,"a":true,"i":0,"I":"%0"},{"t":"v","w":59,"h":30,"x":61,"y":0,"c":[{"t":"p","w":59,"h":15,"x":61,"y":0,"l":1,"i":1,"I":"%1"},{"t":"p","w":59,"h":14,"x":61,"y":16,"l":0,"i":2,"I":"%2"}]}]}}`

func TestParseRoundTrip(t *testing.T) {
	l, err := Parse(three)
	if err != nil {
		t.Fatal(err)
	}
	if got := l.String(); got != three {
		t.Errorf("String() =\n%s\nwant\n%s", got, three)
	}
	if got := l.Panes(); !slices.Equal(got, []string{"%0", "%1", "%2"}) {
		t.Errorf("Panes() = %v", got)
	}
}

// Keys no tmux has yet, one of them a known key in the other case.
func TestUnknownKeysAreKept(t *testing.T) {
	const in = `{"V":2,"L":{"t":"h","w":81,"h":24,"x":0,"y":0,"c":[` +
		`{"t":"p","w":40,"h":24,"x":0,"y":0,"i":0,"I":"%0","T":"new","n":{"b":[1,2]}},` +
		`{"t":"p","w":40,"h":24,"x":41,"y":0,"i":1,"I":"%1"}],"q":null},"zz":1}`
	l, err := Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := l.String(); got != in {
		t.Errorf("String() =\n%s\nwant\n%s", got, in)
	}
	if got := l.Scale(81, 24).String(); got != in {
		t.Errorf("Scale to its own size =\n%s\nwant\n%s", got, in)
	}
	main, _ := l.Without("%1")
	const want = `{"V":2,"L":{"t":"p","w":40,"h":24,"x":0,"y":0,"i":0,"I":"%0","T":"new","n":{"b":[1,2]}},"zz":1}`
	if got := main.String(); got != want {
		t.Errorf("Without(%%1) =\n%s\nwant\n%s", got, want)
	}
}

// tmux lists a floating pane in a split, but the tiled panes alone fill it.
func TestScaleLeavesFloatingPanes(t *testing.T) {
	l, err := Parse(`{"V":2,"L":{"t":"h","w":120,"h":30,"x":0,"y":0,"c":[` +
		`{"t":"p","w":60,"h":30,"x":0,"y":0,"i":0,"I":"%0"},` +
		`{"t":"p","w":60,"h":7,"x":4,"y":2,"i":1,"z":0,"I":"%2"},` +
		`{"t":"p","w":59,"h":30,"x":61,"y":0,"i":2,"I":"%1"}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"V":2,"L":{"t":"h","w":81,"h":20,"x":0,"y":0,"c":[` +
		`{"t":"p","w":40,"h":20,"x":0,"y":0,"i":0,"I":"%0"},` +
		`{"t":"p","w":60,"h":7,"x":4,"y":2,"i":1,"z":0,"I":"%2"},` +
		`{"t":"p","w":40,"h":20,"x":41,"y":0,"i":2,"I":"%1"}]}}`
	if got := l.Scale(81, 20).String(); got != want {
		t.Errorf("Scale() =\n%s\nwant\n%s", got, want)
	}
}

func TestParseRefuses(t *testing.T) {
	for _, s := range []string{"", "b25d,120x30,0,0,0", `{"V":2}`} {
		if _, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) took it", s)
		}
	}
}

func TestWithout(t *testing.T) {
	l, _ := Parse(three)
	got, ok := l.Without("%0")
	if !ok {
		t.Fatal("nothing left")
	}
	// The h split had two children: the v split takes its place.
	if got.Root.Type != Vertical || !slices.Equal(got.Panes(), []string{"%1", "%2"}) {
		t.Errorf("Without(%%0) = %s", got)
	}
	if _, ok := l.Without("%0", "%1", "%2"); ok {
		t.Error("Without(all) left something")
	}
	same, _ := l.Without("%9")
	if same.String() != three {
		t.Errorf("Without(an id not there) = %s", same)
	}
}

func TestScale(t *testing.T) {
	l, _ := Parse(three)
	main, _ := l.Without("%0")
	s := main.Scale(80, 20)
	r := s.Root
	if r.X != 0 || r.Y != 0 || r.W != 80 || r.H != 20 {
		t.Fatalf("root = %+v", r)
	}
	a, b := r.Cells[0], r.Cells[1]
	if a.H+1+b.H != 20 || a.Y != 0 || b.Y != a.H+1 {
		t.Errorf("children %+v and %+v do not fill 20 rows", a, b)
	}
	if a.H < b.H {
		t.Errorf("the larger child got less: %d < %d", a.H, b.H)
	}
	for _, c := range r.Cells {
		if c.W != 80 || c.X != 0 {
			t.Errorf("child %+v not 80 wide at 0", c)
		}
	}
}

func TestShare(t *testing.T) {
	for _, c := range []struct {
		total   int
		weights []int
		want    []int
	}{
		{81, []int{40, 40}, []int{40, 40}},
		{80, []int{40, 40}, []int{40, 39}},
		{10, []int{1, 1, 1}, []int{3, 3, 2}},
		{5, []int{100, 1, 1}, []int{1, 1, 1}},
		{20, []int{0, 0}, []int{10, 9}},
	} {
		got := Share(c.total, c.weights)
		if !slices.Equal(got, c.want) {
			t.Errorf("Share(%d, %v) = %v, want %v", c.total, c.weights, got, c.want)
		}
		sum := len(got) - 1
		for _, s := range got {
			sum += s
			if s < 1 {
				t.Errorf("Share(%d, %v) has a size under 1: %v", c.total, c.weights, got)
			}
		}
		if sum != c.total && c.total >= 2*len(got)-1 {
			t.Errorf("Share(%d, %v) = %v adds up to %d", c.total, c.weights, got, sum)
		}
	}
}

func TestInactive(t *testing.T) {
	l, _ := Parse(three)
	if l.Inactive().Root.Cells[0].Active {
		t.Error("a pane is still active")
	}
	if !l.Root.Cells[0].Active {
		t.Error("Inactive changed the original")
	}
}

func TestEven(t *testing.T) {
	l, _ := Parse(three)
	v := l.Even("%1", "%2").Root.Cells[1]
	if v.Cells[0].H != v.Cells[1].H {
		t.Errorf("heights = %d, %d; want them even", v.Cells[0].H, v.Cells[1].H)
	}
	if l.String() != three {
		t.Error("Even changed the original")
	}
	if same := l.Even("%0", "%1"); same.String() != three {
		t.Errorf("Even of panes in different splits changed the layout: %s", same)
	}

	horiz := Layout{
		Version: 2,
		Root: Cell{
			Type: Horizontal, W: 100, H: 30,
			Cells: []Cell{
				{Type: Pane, W: 70, H: 30, ID: "%0"},
				{Type: Pane, W: 29, H: 30, ID: "%1"},
			},
		},
	}
	got := horiz.Even("%0", "%1").Root
	if got.Cells[0].W != 49 || got.Cells[1].W != 49 {
		t.Errorf("horizontal Even widths = %d, %d; want 49, 49", got.Cells[0].W, got.Cells[1].W)
	}
}

func TestScaleHorizontalAndOffset(t *testing.T) {
	l, err := Parse(three)
	if err != nil {
		t.Fatal(err)
	}
	got := ScaleCell(l.Root, 10, 5, 100, 40)
	if got.X != 10 || got.Y != 5 || got.W != 100 || got.H != 40 {
		t.Fatalf("root = %+v", got)
	}
	left, right := got.Cells[0], got.Cells[1]
	if left.W+1+right.W != 100 || left.X != 10 || right.X != 10+left.W+1 {
		t.Errorf("horizontal children %+v and %+v do not fill 100 cols from x=10", left, right)
	}
	if left.Y != 5 || left.H != 40 || right.Y != 5 || right.H != 40 {
		t.Errorf("horizontal children y/h mismatch: %+v, %+v", left, right)
	}
	top, bot := right.Cells[0], right.Cells[1]
	if top.H+1+bot.H != 40 || top.Y != 5 || bot.Y != 5+top.H+1 {
		t.Errorf("nested vertical children %+v and %+v do not fill 40 rows from y=5", top, bot)
	}
	if top.X != right.X || top.W != right.W || bot.X != right.X || bot.W != right.W {
		t.Errorf("nested vertical children x/w mismatch: %+v, %+v", top, bot)
	}
	if l.String() != three {
		t.Error("ScaleCell changed the original")
	}
}

func TestUnknownCellType(t *testing.T) {
	orig := Layout{
		Version: 2,
		Root: Cell{
			Type: "x", W: 80, H: 24,
			Cells: []Cell{
				{Type: Pane, W: 50, H: 16, ID: "%0"},
				{Type: Pane, W: 29, H: 7, ID: "%1"},
			},
		},
	}
	if got := orig.Even("%0", "%1"); got.String() != orig.String() {
		t.Errorf("Even changed unknown split: got %s, want %s", got, orig)
	}
	scaled := ScaleCell(orig.Root, 0, 0, 100, 40)
	want := orig
	want.Root.W, want.Root.H = 100, 40
	if got := (Layout{Version: 2, Root: scaled}).String(); got != want.String() {
		t.Errorf("ScaleCell altered children of unknown split:\ngot  %s\nwant %s", got, want)
	}
}
