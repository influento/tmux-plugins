// Package layout reads and writes tmux 3.8 window layouts, which are JSON
// (#{window_layout}, select-layout). It removes panes from a layout and
// scales a layout to a window size: select-layout applies the cell sizes
// as given and does not scale them to the window.
//
// select-layout gives each pane cell to the pane its "I" names, so a
// layout keeps its panes in place whatever their order in the window.
package layout

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Cell types: a pane, or a split of cells side by side (h) or one above
// the other (v).
const (
	Pane       = "p"
	Horizontal = "h"
	Vertical   = "v"
)

// Layout is a window's layout.
type Layout struct {
	Version int  `json:"V"`
	Root    Cell `json:"L"`

	extra fields
}

// Cell is a pane or a split in a layout. Sizes and positions are in
// terminal cells; a border of one cell separates the children of a split.
type Cell struct {
	Type   string `json:"t"`
	W      int    `json:"w"`
	H      int    `json:"h"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Active bool   `json:"a,omitempty"`
	Last   *int   `json:"l,omitempty"`
	Index  *int   `json:"i,omitempty"` // select-layout needs it on a pane
	Z      *int   `json:"z,omitempty"` // a floating pane's place in the stack; nil for a tiled one
	ID     string `json:"I,omitempty"` // the pane's id, %N
	Cells  []Cell `json:"c,omitempty"`

	extra fields
}

// fields are the keys of a JSON object that this package does not know:
// a later tmux can add some, and select-layout must get them back.
type fields map[string]json.RawMessage

// UnmarshalJSON reads a layout and keeps the keys it does not know.
func (l *Layout) UnmarshalJSON(b []byte) error {
	var extra fields
	if err := json.Unmarshal(b, &extra); err != nil {
		return err
	}
	*l = Layout{extra: extra}
	return errors.Join(take(extra, "V", &l.Version), take(extra, "L", &l.Root))
}

// MarshalJSON writes the keys UnmarshalJSON did not know after the others.
func (l Layout) MarshalJSON() ([]byte, error) {
	type known Layout
	return encode(known(l), l.extra)
}

// UnmarshalJSON reads a cell and keeps the keys it does not know.
func (c *Cell) UnmarshalJSON(b []byte) error {
	var extra fields
	if err := json.Unmarshal(b, &extra); err != nil {
		return err
	}
	*c = Cell{extra: extra}
	return errors.Join(
		take(extra, "t", &c.Type), take(extra, "w", &c.W), take(extra, "h", &c.H),
		take(extra, "x", &c.X), take(extra, "y", &c.Y), take(extra, "a", &c.Active),
		take(extra, "l", &c.Last), take(extra, "i", &c.Index), take(extra, "z", &c.Z),
		take(extra, "I", &c.ID), take(extra, "c", &c.Cells))
}

// MarshalJSON writes the keys UnmarshalJSON did not know after the others.
func (c Cell) MarshalJSON() ([]byte, error) {
	type known Cell
	return encode(known(c), c.extra)
}

// take moves key's value, if f has one, from f into to. It matches the key
// exactly: encoding/json would read a new key "T" into the field of "t".
func take[T any](f fields, key string, to *T) error {
	v, ok := f[key]
	if !ok {
		return nil
	}
	delete(f, key)
	if err := json.Unmarshal(v, to); err != nil {
		return fmt.Errorf("%q: %w", key, err)
	}
	return nil
}

// encode writes known, which has at least one key, with extra's keys
// after its own.
func encode[T any](known T, extra fields) ([]byte, error) {
	b, err := json.Marshal(known)
	if err != nil || len(extra) == 0 {
		return b, err
	}
	more, err := json.Marshal(extra)
	if err != nil {
		return nil, err
	}
	b[len(b)-1] = ','
	return append(b, more[1:]...), nil
}

// Parse reads a layout.
func Parse(s string) (Layout, error) {
	var l Layout
	if err := json.Unmarshal([]byte(s), &l); err != nil {
		return Layout{}, fmt.Errorf("layout: %w", err)
	}
	if l.Root.Type == "" {
		return Layout{}, errors.New("layout: no root cell")
	}
	return l, nil
}

// String is the layout as select-layout takes it.
func (l Layout) String() string {
	b, err := json.Marshal(l)
	if err != nil {
		panic(err) // the types above always marshal
	}
	return string(b)
}

// Panes are the ids of the layout's panes, sorted.
func (l Layout) Panes() []string {
	var ids []string
	var walk func(c Cell)
	walk = func(c Cell) {
		if c.Type == Pane {
			ids = append(ids, c.ID)
		}
		for _, k := range c.Cells {
			walk(k)
		}
	}
	walk(l.Root)
	slices.Sort(ids)
	return ids
}

// ActivePane is the id of the pane marked active; "" for none.
func (l Layout) ActivePane() string {
	var walk func(c Cell) string
	walk = func(c Cell) string {
		if c.Type == Pane && c.Active {
			return c.ID
		}
		for _, k := range c.Cells {
			if id := walk(k); id != "" {
				return id
			}
		}
		return ""
	}
	return walk(l.Root)
}

// Even is the layout with panes a and b the same size, where they share a
// split: their widths in a split side by side, their heights in one above
// the other. Elsewhere it is the layout as it was.
func (l Layout) Even(a, b string) Layout {
	l.Root = even(l.Root, a, b)
	return l
}

func even(c Cell, a, b string) Cell {
	if c.Type == Pane {
		return c
	}
	ia, ib := -1, -1
	kids := mapCells(c.Cells, func(i int, k Cell) Cell {
		if k.Type == Pane && k.ID == a {
			ia = i
		}
		if k.Type == Pane && k.ID == b {
			ib = i
		}
		return even(k, a, b)
	})
	if ia >= 0 && ib >= 0 {
		switch c.Type {
		case Horizontal:
			n := (kids[ia].W + kids[ib].W) / 2
			kids[ia].W, kids[ib].W = n, n
		case Vertical:
			n := (kids[ia].H + kids[ib].H) / 2
			kids[ia].H, kids[ib].H = n, n
		}
	}
	c.Cells = kids
	return c
}

// Without is the layout with the panes ids taken out: a split left with
// one child becomes that child. ok is false when no pane is left. Sizes
// stay as they were; Scale fits them to a window.
func (l Layout) Without(ids ...string) (out Layout, ok bool) {
	root, ok := strip(l.Root, ids)
	if !ok {
		return Layout{}, false
	}
	l.Root = root
	return l, true
}

func strip(c Cell, ids []string) (Cell, bool) {
	if c.Type == Pane {
		return c, !slices.Contains(ids, c.ID)
	}
	var kids []Cell
	for _, k := range c.Cells {
		if k, ok := strip(k, ids); ok {
			kids = append(kids, k)
		}
	}
	switch len(kids) {
	case 0:
		return Cell{}, false
	case 1:
		return kids[0], true
	}
	c.Cells = kids
	return c, true
}

// Inactive is the layout with no pane marked active.
func (l Layout) Inactive() Layout {
	l.Root = inactive(l.Root)
	return l
}

func inactive(c Cell) Cell {
	c.Active = false
	c.Cells = mapCells(c.Cells, func(_ int, k Cell) Cell { return inactive(k) })
	return c
}

// Scale is the layout fitted to a w×h window at the top left, each split
// keeping its children's proportions, its panes numbered again.
func (l Layout) Scale(w, h int) Layout {
	l.Root = ScaleCell(l.Root, 0, 0, w, h)
	return l.Numbered()
}

// Numbered is the layout with its panes' indexes 0, 1, ... in order:
// select-layout refuses two panes with one index.
func (l Layout) Numbered() Layout {
	n := 0
	var walk func(c Cell) Cell
	walk = func(c Cell) Cell {
		if c.Type == Pane {
			i := n
			n++
			c.Index = &i
			return c
		}
		c.Cells = mapCells(c.Cells, func(_ int, k Cell) Cell { return walk(k) })
		return c
	}
	l.Root = walk(l.Root)
	return l
}

// ScaleCell is the cell fitted to w×h at x, y, which it fills as a tiled
// one. The floating panes in it stay as they are: they take no room from
// the split that lists them.
func ScaleCell(c Cell, x, y, w, h int) Cell {
	c.X, c.Y, c.W, c.H, c.Z = x, y, w, h, nil
	if c.Type == Pane || len(c.Cells) == 0 {
		return c
	}
	var (
		total, at int
		weight    func(Cell) int
		place     func(Cell, int, int) Cell
	)
	switch c.Type {
	case Horizontal:
		total, at = w, x
		weight = func(k Cell) int { return k.W }
		place = func(k Cell, pos, size int) Cell { return ScaleCell(k, pos, y, size, h) }
	case Vertical:
		total, at = h, y
		weight = func(k Cell) int { return k.H }
		place = func(k Cell, pos, size int) Cell { return ScaleCell(k, x, pos, w, size) }
	default:
		return c
	}
	var weights []int
	for _, k := range c.Cells {
		if k.Z == nil {
			weights = append(weights, weight(k))
		}
	}
	sizes := share(total, weights)
	c.Cells = mapCells(c.Cells, func(_ int, k Cell) Cell {
		if k.Z != nil {
			return k
		}
		size := sizes[0]
		sizes = sizes[1:]
		child := place(k, at, size)
		at += size + 1
		return child
	})
	return c
}

func mapCells(cells []Cell, fn func(int, Cell) Cell) []Cell {
	if len(cells) == 0 {
		return nil
	}
	out := make([]Cell, len(cells))
	for i, k := range cells {
		out[i] = fn(i, k)
	}
	return out
}

// share hands total cells out by weights, less one border between each
// two: each gets at least 1 and they add up to total minus the borders
// when there is room. The rounding rest goes to the largest remainders.
func share(total int, weights []int) []int {
	n := len(weights)
	if n == 0 {
		return nil
	}
	room := total - (n - 1)
	sum := 0
	for _, w := range weights {
		sum += max(w, 0)
	}
	sizes := make([]int, n)
	rems := make([]int, n)
	for i, w := range weights {
		if sum == 0 {
			sizes[i], rems[i] = room/n, 0
		} else {
			sizes[i], rems[i] = max(w, 0)*room/sum, max(w, 0)*room%sum
		}
	}
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return rems[b] - rems[a] })
	rest := room
	for _, s := range sizes {
		rest -= s
	}
	for i := 0; rest > 0; i++ {
		sizes[order[i%n]]++
		rest--
	}
	// Each at least 1, taken from the largest.
	for i := range sizes {
		for sizes[i] < 1 {
			j := slices.Index(sizes, slices.Max(sizes))
			if sizes[j] <= 1 {
				sizes[i] = 1 // no room: tmux refuses the layout
				break
			}
			sizes[j]--
			sizes[i]++
		}
	}
	return sizes
}
