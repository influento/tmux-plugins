// Package dashboard draws the spend dashboard (tally.Dashboard) as text
// for a terminal: KPI tiles, then the blocks, each ending with its acts.
package dashboard

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/draw"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

// View is how the dashboard is drawn.
type View struct {
	Width, Height int
	Palette       theme.Palette
	// Marks are each agent's mark and its colour.
	Marks map[string][2]string
	// Periods and Agents are the choices the keys cycle, in order, and
	// Period and Agent the ones shown ("" is all agents).
	Periods []string
	Agents  []string
	Loc     *time.Location
}

// shownSkips is how many of the skips' reasons block 6–7 names.
const shownSkips = 5

// threeColumns is the least width that has three columns of blocks.
const threeColumns = 250

// gap is the cells between two blocks side by side.
const gap = 2

// The rows of the charts.
const (
	runwayRows = 10
	dayRows    = 6
)

// Hit is a span of a line that a click picks something on: Pick is
// "period NAME" or "agent NAME" ("agent " for all), From and To the
// columns, To past the last.
type Hit struct {
	Line, From, To int
	Pick           string
}

// Render is the dashboard's lines, each as the terminal's escapes, and
// what a click picks where; the lines can be more than v.Height (the
// caller scrolls).
func Render(d tally.Dashboard, v View) ([]string, []Hit) {
	ls := v.lines(d)
	out := make([]string, len(ls))
	var hits []Hit
	for i, l := range ls {
		l = l.Fit(v.Width)
		col := 0
		for _, x := range l {
			n := draw.Width(x.Text)
			if x.Click != "" {
				hits = append(hits, Hit{Line: i, From: col, To: col + n, Pick: x.Click})
			}
			col += n
		}
		out[i] = l.ANSI(v.Palette.Base)
	}
	return out, hits
}

func (v View) lines(d tally.Dashboard) []line {
	W := max(v.Width, 80)
	p := v.Palette
	out := []line{v.header(d, W)}
	if d.Unpriced > 0 {
		out = append(out, line{draw.Bold("⚠ ", p.Yellow), draw.Text(fmt.Sprintf("%s tokens have no price: their spend is left out", tally.Count(d.Unpriced)), p.Yellow)})
	}
	out = append(out, nil)
	out = append(out, v.tiles(d, W)...)
	cols := 2
	if W >= threeColumns {
		cols = 3
	}
	cw := (W - gap*(cols-1)) / cols
	blocks := []block{v.runway(d, cw), v.spend(d, cw), v.models(d), v.cache(d), v.context(d, cw), v.workflow(d, cw)}
	for i := 0; i < len(blocks); i += cols {
		row := blocks[i:min(i+cols, len(blocks))]
		h := 0
		for _, b := range row {
			h = max(h, len(b.body))
		}
		var cards [][]line
		for _, b := range row {
			cards = append(cards, v.card(b, cw, h, d))
		}
		out = append(out, beside(gap, cards...)...)
	}
	// Block 8's frame, question, header and note take 5 lines.
	rest := v.Height - len(out) - 5 - v.actLines(d, tally.BlockSessions, W)
	out = append(out, v.card(v.sessions(d, W, max(3, rest)), W, 0, d)...)
	return out
}

func (v View) header(d tally.Dashboard, W int) line {
	p := v.Palette
	head := line{draw.Bold(" Agent spend ", p.Text), draw.Text(fmt.Sprintf(" %s · last %s · list prices, not what the plans charge", d.At.In(v.Loc).Format("Mon 2 Jan 15:04"), d.Period), p.Overlay1)}
	var chips line
	chip := func(text, colour string, on bool, pick string) {
		segs := line{draw.Text("["+text+"]", p.Overlay0)}
		if on {
			segs = line{draw.Text("[", p.Overlay0), draw.Bold(text, colour), draw.Text("]", p.Overlay0)}
		}
		for _, x := range segs {
			x.Click = pick
			chips = append(chips, x)
		}
		chips = append(chips, draw.Spaces(1))
	}
	for _, x := range v.Periods {
		chip(x, p.Text, x == d.Period, "period "+x)
	}
	chips = append(chips, draw.Spaces(2))
	for _, a := range v.Agents {
		if a == "" {
			chip("all", p.Text, d.Agent == "", "agent ")
			continue
		}
		chip(v.mark(a), v.colour(a), d.Agent == a, "agent "+a)
	}
	return append(head, chips.Right(W-head.Width())...)
}

func (v View) mark(agent string) string   { return cmp.Or(v.Marks[agent][0], "•") }
func (v View) colour(agent string) string { return cmp.Or(v.Marks[agent][1], v.Palette.Text) }

// planColour is a plan's colour: its agent's, Mauve for an agent's second.
func (v View) planColour(d tally.Dashboard, i int) string {
	for _, o := range d.Plans[:i] {
		if o.Agent == d.Plans[i].Agent {
			return v.Palette.Mauve
		}
	}
	return v.colour(d.Plans[i].Agent)
}

// tiles are the KPI tiles: the spend, each plan's week, the spend at huge
// contexts and the cache.
func (v View) tiles(d tally.Dashboard, W int) []line {
	p := v.Palette
	type tile struct {
		head, value, note, foot line
		alarm                   bool
	}
	spend := tile{head: line{draw.Text("SPEND, LAST "+strings.ToUpper(d.Period), p.Overlay1)}, value: line{draw.Bold(tally.Money(d.USD), p.Text)}}
	for i, a := range d.Spend {
		if i > 0 {
			spend.note = append(spend.note, draw.Text(" · ", p.Subtext0))
		}
		spend.note = append(spend.note, draw.Text(v.mark(a.Agent), v.colour(a.Agent)), draw.Text(" "+tally.Money(a.USD), p.Subtext0))
	}
	tiles := []tile{spend}
	for i, pl := range d.Plans {
		t := tile{head: line{draw.Text(v.mark(pl.Agent), v.planColour(d, i)), draw.Text(" "+strings.ToUpper(pl.Name)+" WEEK", p.Overlay1)}}
		w := pl.Week
		switch {
		case w == nil:
			t.value = line{draw.Bold("–", p.Overlay1)}
			t.note = line{draw.Text("no reading since its reset", p.Overlay1)}
		case w.Full != nil:
			t.alarm = true
			t.value = line{draw.Bold(pctText(w.Used), p.Red)}
			t.note = line{draw.Bold("▲ full since "+w.Full.In(v.Loc).Format("Mon 15:04"), p.Red)}
		case w.RunsOut != nil:
			t.alarm = true
			t.value = line{draw.Bold(pctText(w.Used), p.Red)}
			t.note = line{draw.Bold("▲ runs out ~"+w.RunsOut.In(v.Loc).Format("Mon 15:04"), p.Red)}
		case w.Projected != nil && *w.Projected >= 90:
			t.value = line{draw.Bold(pctText(w.Used), p.Yellow)}
			t.note = line{draw.Bold(fmt.Sprintf("▲ on pace for %d%%", int(*w.Projected)), p.Yellow)}
		case w.Projected != nil:
			t.value = line{draw.Bold(pctText(w.Used), p.Text)}
			t.note = line{draw.Bold(fmt.Sprintf("✓ on pace for %d%%", int(*w.Projected)), p.Green)}
		default:
			t.value = line{draw.Bold(pctText(w.Used), p.Text)}
			t.note = line{draw.Text("too early to project", p.Overlay1)}
		}
		if w != nil {
			t.foot = line{draw.Text("resets "+w.Resets.In(v.Loc).Format("Mon 15:04"), p.Overlay1)}
		}
		if f := pl.FiveHour; f != nil {
			colour := p.Overlay1
			if f.Used > 80 {
				colour = p.Red
			}
			t.foot = append(t.foot, draw.Text(" · ", p.Overlay1), draw.Text("5h "+pctText(f.Used), colour))
		}
		tiles = append(tiles, t)
	}
	var huge tally.ContextSlice
	for _, c := range d.Context {
		if c.Above >= tally.HugeContext {
			huge.USD += c.USD
			huge.Share += c.Share
		}
	}
	tiles = append(tiles, tile{
		head: line{draw.Text(fmt.Sprintf("SPEND AT CONTEXT >%dK", tally.HugeContext/1000), p.Overlay1)}, value: line{draw.Bold(fmt.Sprintf("%d%%", tally.Pct(huge.Share)), p.Text)},
		note: line{draw.Bold(tally.Money(huge.USD), cond(huge.Share >= 0.5, p.Yellow, p.Text)), draw.Text(" of "+tally.Money(d.USD)+" priced", p.Subtext0)},
	})
	hit := "–"
	if d.Cache.Hit != nil {
		hit = tenths(*d.Cache.Hit)
	}
	tiles = append(tiles, tile{
		head: line{draw.Text("CACHE HIT", p.Overlay1)}, value: line{draw.Bold(hit, p.Text)},
		note: line{draw.Text("misses cost ", p.Subtext0), draw.Bold(tally.Money(d.Cache.Misses), p.Text), draw.Text(fmt.Sprintf(" · %d%%", tally.Pct(d.Cache.Share)), p.Subtext0)},
		foot: line{draw.Text("input + cache writes", p.Overlay1)},
	})
	n := len(tiles)
	w := (W - (n - 1)) / n
	var blocks [][]line
	for _, t := range tiles {
		border := cond(t.alarm, p.Red, p.Surface1)
		b := []line{{draw.Text("╭"+strings.Repeat("─", w-2)+"╮", border)}}
		for _, body := range []line{t.head, t.value, t.note, t.foot} {
			b = append(b, append(append(line{draw.Text("│ ", border)}, body.Fit(w-4)...), draw.Text(" │", border)))
		}
		blocks = append(blocks, append(b, line{draw.Text("╰"+strings.Repeat("─", w-2)+"╯", border)}))
	}
	return beside(1, blocks...)
}

func cond[T any](c bool, a, b T) T {
	if c {
		return a
	}
	return b
}

// tenths is a share in percent to a tenth, rounded down as tally.Pct.
func tenths(share float64) string {
	return fmt.Sprintf("%.1f%%", math.Floor(share*1000+1e-6)/10)
}

func pctText(x float64) string {
	if x == math.Trunc(x) {
		return fmt.Sprintf("%.0f%%", x)
	}
	return fmt.Sprintf("%.1f%%", x)
}

// block is a card's number, title, question and body.
type block struct {
	num, title, question string
	body                 []line
	note                 line // a line under the body, at the card's foot
}

// card draws a block in w cells, its body h lines at least, and the
// block's acts under it.
func (v View) card(b block, w, h int, d tally.Dashboard) []line {
	p := v.Palette
	border := p.Surface1
	inner := w - 4
	head := line{draw.Text("╭─ ", border), draw.Text(b.num+" ", p.Overlay0), draw.Bold(b.title, p.Text), draw.Text(" ", border)}
	out := []line{append(head, draw.Text(strings.Repeat("─", max(0, w-head.Width()-1))+"╮", border))}
	body := append([]line{{draw.Text(b.question, p.Overlay1)}}, b.body...)
	for len(body) < h+1 {
		body = append(body, nil)
	}
	if b.note != nil {
		body = append(body, b.note)
	}
	for _, l := range body {
		out = append(out, append(append(line{draw.Text("│ ", border)}, l.Fit(inner)...), draw.Text(" │", border)))
	}
	if acts := v.acts(d, b.num, inner); len(acts) > 0 {
		out = append(out, line{draw.Text("├"+strings.Repeat("─", w-2)+"┤", border)})
		for _, l := range acts {
			out = append(out, append(append(line{draw.Text("│ ", border)}, l.Fit(inner)...), draw.Text(" │", border)))
		}
	}
	return append(out, line{draw.Text("╰"+strings.Repeat("─", w-2)+"╯", border)})
}

// actLines is how many lines block num's acts take in w cells.
func (v View) actLines(d tally.Dashboard, num string, w int) int {
	if n := len(v.acts(d, num, w-4)); n > 0 {
		return n + 1
	}
	return 0
}

// acts are block num's acts, each from → Act:, wrapped to w cells.
func (v View) acts(d tally.Dashboard, num string, w int) []line {
	p := v.Palette
	const lead = "→ Act: "
	leadW := draw.Width(lead)
	var out []line
	for _, a := range d.Acts {
		if a.Block != num {
			continue
		}
		for i, text := range draw.Wrap(a.Text, w-leadW) {
			pre := cond(i == 0, draw.Bold(lead, p.Peach), draw.Spaces(leadW))
			out = append(out, line{pre, draw.Text(text, p.Text)})
		}
	}
	return out
}

// runway is block 1: each plan's weekly use against the days of its
// window, and where its pace takes it.
func (v View) runway(d tally.Dashboard, w int) block {
	p := v.Palette
	b := block{num: tally.BlockRunway, title: "Runway", question: "Will each plan last until its reset?"}
	const yLabels, right = 6, 18
	cw, ch := w-4-yLabels-right, runwayRows
	if cw < 10 {
		return b
	}
	g := newBraille(cw, ch)
	week := 7 * 24.0
	X := func(h float64) float64 { return h / week * float64(cw*2-1) }
	Y := func(u float64) float64 { return (100 - u) / 100 * float64(ch*4-1) }
	for _, u := range []float64{25, 50, 75} {
		g.line(0, Y(u), float64(cw*2-1), Y(u), p.Surface0, 0, 1)
	}
	g.line(0, Y(100), float64(cw*2-1), Y(100), p.Red, 1, 2)
	g.line(X(0), Y(0), X(week), Y(100), p.Overlay0, 2, 2)
	labels := map[int]line{}
	// place puts a plan's label on its row, or the next free one below.
	place := func(row int, l line) {
		for row < ch-1 && labels[row] != nil {
			row++
		}
		labels[row] = l
	}
	legend := line{}
	for i, pl := range d.Plans {
		colour := v.planColour(d, i)
		legend = append(legend, draw.Text("━ ", colour), draw.Text(v.mark(pl.Agent)+" "+pl.Name+"   ", p.Subtext0))
		for _, past := range pl.Past {
			for j := 1; j < len(past.Points); j++ {
				a, c := past.Points[j-1], past.Points[j]
				g.line(X(a[0]), Y(a[1]), X(c[0]), Y(c[1]), p.Overlay0, 3, 0)
			}
		}
		if n := len(pl.Past); n > 0 && pl.Past[n-1].Full != nil {
			last := pl.Past[n-1]
			at := last.Full.Sub(last.Start).Hours()
			g.line(X(at), Y(100)+1, X(week), Y(100)+1, p.Red, 4, 0)
			g.label(int(X(at))/2-24, 1, line{draw.Text(v.mark(pl.Agent)+" last week: locked out "+span(last.Resets.Sub(*last.Full)), p.Red)})
		}
		wk := pl.Week
		if wk == nil || len(wk.Points) == 0 {
			continue
		}
		for j := 1; j < len(wk.Points); j++ {
			a, c := wk.Points[j-1], wk.Points[j]
			g.line(X(a[0]), Y(a[1]), X(c[0]), Y(c[1]), colour, 6+i, 0)
		}
		last := wk.Points[len(wk.Points)-1]
		for dx := -1.0; dx <= 1; dx++ {
			for dy := -1.0; dy <= 1; dy++ {
				g.dot(X(last[0])+dx, Y(last[1])+dy, colour, 9+i)
			}
		}
		switch {
		case wk.Full != nil:
			at := wk.Full.Sub(wk.Start).Hours()
			g.line(X(at), Y(100)+1, X(week), Y(100)+1, p.Red, 4, 0)
			place(0, line{draw.Bold(v.mark(pl.Agent)+" full "+wk.Full.In(v.Loc).Format("Mon 15:04"), p.Red)})
		case wk.RunsOut != nil:
			at := wk.RunsOut.Sub(wk.Start).Hours()
			g.line(X(last[0]), Y(last[1]), X(at), Y(100), colour, 5+i, 2)
			place(0, line{draw.Bold(v.mark(pl.Agent)+" out ~"+wk.RunsOut.In(v.Loc).Format("Mon 15:04"), colour)})
		case wk.Projected != nil:
			g.line(X(last[0]), Y(last[1]), X(week), Y(*wk.Projected), colour, 5+i, 2)
			place(int(Y(*wk.Projected))/4, line{draw.Bold(fmt.Sprintf("%s %d%% at reset", v.mark(pl.Agent), int(*wk.Projected)), colour)})
		}
	}
	legend = append(legend, draw.Text("━ ", p.Overlay0), draw.Text("past weeks", p.Subtext0))
	yl := map[int]string{0: "100%", int(Y(75)) / 4: " 75%", int(Y(50)) / 4: " 50%", int(Y(25)) / 4: " 25%", ch - 1: "  0%"}
	b.body = append(b.body, legend, nil)
	for i, l := range g.lines() {
		row := line{draw.Text(fmt.Sprintf("%5s ", yl[i]), p.Overlay1)}
		row = append(row, l...)
		b.body = append(b.body, append(append(row, draw.Spaces(1)), labels[i].Fit(right-1)...))
	}
	ticks := []rune(strings.Repeat(" ", cw))
	for day := range 8 {
		at := min(cw-2, int(X(float64(day*24)))/2)
		copy(ticks[at:], []rune(fmt.Sprintf("d%d", day)))
	}
	b.body = append(b.body, line{draw.Text(strings.Repeat(" ", yLabels)+string(ticks), p.Overlay1)}, line{draw.Text(strings.Repeat(" ", yLabels)+"days into the weekly window · ┄ even pace, projection", p.Overlay0)})
	return b
}

// span shows a time span in days and hours, or hours.
func span(d time.Duration) string {
	h := int(d.Round(time.Hour) / time.Hour)
	if h >= 24 {
		return fmt.Sprintf("%dd%dh", h/24, h%24)
	}
	return fmt.Sprintf("%dh", h)
}

// agentsOf are the agents with spend, in the dashboard's order.
func agentsOf(d tally.Dashboard) []string {
	var out []string
	for _, a := range d.Spend {
		out = append(out, a.Agent)
	}
	return out
}

// spend is block 2: the spend by day (hour) and by repository, by agent.
func (v View) spend(d tally.Dashboard, w int) block {
	p := v.Palette
	b := block{num: tally.BlockSpend, title: "Spend by day and repository", question: "Where does the money go, and is it growing?"}
	agents := agentsOf(d)
	var legend line
	for _, a := range agents {
		legend = append(legend, draw.Text("━ ", v.colour(a)), draw.Text(v.mark(a)+" "+a+"   ", p.Subtext0))
	}
	b.body = append(b.body, legend, nil)
	inner := w - 4
	most := 0.0
	for _, sl := range d.Days {
		t := 0.0
		for _, x := range sl.USD {
			t += x
		}
		most = max(most, t)
	}
	const yw = 7
	colw := max(1, min(3, (inner-yw)/max(1, len(d.Days))-1))
	if most > 0 {
		for r := dayRows - 1; r >= 0; r-- {
			label := ""
			if r == dayRows-1 {
				label = tally.Money(most)
			}
			row := line{draw.Text(fmt.Sprintf("%*s ", yw-1, label), p.Overlay1)}
			for _, sl := range d.Days {
				row = append(row, v.column(sl, agents, most, r, colw)...)
				row = append(row, draw.Spaces(1))
			}
			b.body = append(b.body, row)
		}
		var axis strings.Builder
		axis.WriteString(strings.Repeat(" ", yw))
		step := max(1, (len(d.Days)+15)/16)
		for i, sl := range d.Days {
			tick := ""
			if i%step == 0 {
				tick = sl.Start.In(v.Loc).Format(cond(d.Period == "24h" || d.Period == "1d", "15", "2"))
			}
			fmt.Fprintf(&axis, "%-*s", colw+1, tick)
		}
		b.body = append(b.body, line{draw.Text(axis.String(), p.Overlay1)}, nil)
	}
	repos := d.Repos[:min(6, len(d.Repos))]
	top := 0.0
	for _, r := range repos {
		top = max(top, r.USD)
	}
	const name = 15
	bw := inner - name - 1 - 9
	for _, r := range repos {
		var parts []part
		for _, a := range agents {
			parts = append(parts, part{r.ByAgent[a], v.colour(a)})
		}
		bar := hbar(parts, float64(bw)/max(top, 1e-9), bw)
		repo := draw.Cut(r.Repo, name)
		row := line{draw.Spaces(name - draw.Width(repo)), draw.Text(repo+" ", p.Subtext0)}
		row = append(row, bar...)
		b.body = append(b.body, append(append(row, draw.Spaces(bw-bar.Width()+1)), draw.Text(tally.Money(r.USD), p.Text)))
	}
	return b
}

// column is row r (0 at the bottom) of a day's stacked bar.
func (v View) column(sl tally.Slot, agents []string, most float64, r, colw int) line {
	pos := 0.0
	var cover []part
	lo := float64(r * 8)
	for _, a := range agents {
		e := sl.USD[a] / most * dayRows * 8
		if x := min(lo+8, pos+e) - max(lo, pos); x > 0 {
			cover = append(cover, part{x, v.colour(a)})
		}
		pos += e
	}
	switch {
	case len(cover) == 0:
		return line{draw.Spaces(colw)}
	case len(cover) == 1:
		return line{draw.Text(strings.Repeat(string(eighthsV[max(1, min(8, int(cover[0].v+0.5)))]), colw), cover[0].colour)}
	}
	return line{{Text: strings.Repeat(string(eighthsV[max(1, min(7, int(cover[0].v+0.5)))]), colw), Fg: cover[0].colour, Bg: cover[1].colour}}
}

// models is block 3: the spend by model and effort, and the main agent's
// hit rate.
func (v View) models(d tally.Dashboard) block {
	p := v.Palette
	b := block{num: tally.BlockModels, title: "Models and effort", question: "Is an expensive model doing cheap work?"}
	b.body = append(b.body, line{draw.Text(fmt.Sprintf("  %-22s%8s  %-12s%8s%11s", "model · effort", "cost", "share", "main hit", "subagents"), p.Overlay1)})
	var rest float64
	n := 0
	for _, m := range d.Models {
		if m.USD < 1 || n == 8 {
			rest += m.USD
			continue
		}
		n++
		label := strings.TrimPrefix(m.Model, m.Agent+"-") + " · " + cmp.Or(m.Effort, "?")
		bar := hbar([]part{{m.Share * 100, v.colour(m.Agent)}}, 0.1, 10)
		cut := draw.Cut(label, 22)
		row := line{draw.Text(v.mark(m.Agent), v.colour(m.Agent)), draw.Text(" "+cut, p.Text), draw.Spaces(22 - draw.Width(cut)), draw.Text(fmt.Sprintf("%8s  ", tally.Money(m.USD)), p.Text)}
		row = append(row, bar...)
		row = append(row, draw.Spaces(10-bar.Width()), draw.Text(fmt.Sprintf("%4d%%", tally.Pct(m.Share)), p.Subtext0))
		hit, low := "–", false
		if m.MainHit != nil && m.MainUSD > 0 {
			hit, low = tenths(*m.MainHit), *m.MainHit < 0.9
		}
		row = append(row, seg{Text: fmt.Sprintf("%8s", hit), Fg: cond(low, p.Red, p.Text), Bold: low}, draw.Text(fmt.Sprintf("%11d", m.Subagents), p.Subtext0))
		b.body = append(b.body, row)
	}
	if rest > 0 {
		b.body = append(b.body, line{draw.Text(fmt.Sprintf("  %-22s%8s", fmt.Sprintf("%d more", len(d.Models)-n), tally.Money(rest)), p.Overlay1)})
	}
	return b
}

// cache is block 4: each repository's hit rate and what its misses cost.
func (v View) cache(d tally.Dashboard) block {
	p := v.Palette
	b := block{num: tally.BlockCache, title: "Cache, by repository", question: "Which work keeps paying to fill its cache again?"}
	b.body = append(b.body, line{draw.Text(fmt.Sprintf("%-18s%7s%9s   of its spend", "repository", "hit", "misses"), p.Overlay1)})
	for _, r := range d.Repos[:min(6, len(d.Repos))] {
		share := 0.0
		if r.USD > 0 {
			share = r.Misses / r.USD
		}
		hit, low := "–", false
		if r.Hit != nil {
			hit, low = tenths(*r.Hit), *r.Hit < 0.95
		}
		high := share >= 0.5
		bar := hbar([]part{{share * 100, cond(high, p.Red, p.Overlay0)}}, 0.12, 12)
		repo := draw.Cut(r.Repo, 17)
		row := line{
			draw.Text(repo, p.Text),
			draw.Spaces(18 - draw.Width(repo)),
			seg{Text: fmt.Sprintf("%7s", hit), Fg: cond(low, p.Red, p.Text), Bold: low},
			draw.Text(fmt.Sprintf("%9s   ", tally.Money(r.Misses)), p.Text),
		}
		row = append(row, bar...)
		row = append(row, draw.Spaces(13-bar.Width()), seg{Text: fmt.Sprintf("%3d%%", tally.Pct(share)), Fg: cond(high, p.Red, p.Subtext0), Bold: high})
		b.body = append(b.body, row)
	}
	return b
}

// context is block 5: the spend of sessions by their p90 context.
func (v View) context(d tally.Dashboard, w int) block {
	p := v.Palette
	b := block{num: tally.BlockContext, title: "Context size", question: "How much do huge contexts cost?"}
	inner := w - 4
	bw := inner - 10 - 15
	top := 0.0
	for _, c := range d.Context {
		top = max(top, c.USD)
	}
	for _, c := range d.Context {
		if c.Above < 0 && c.USD == 0 {
			continue
		}
		huge := c.Above >= tally.HugeContext
		bar := hbar([]part{{c.USD, cond(huge, p.Red, p.Overlay0)}}, float64(bw)/max(top, 1e-9), bw)
		row := line{draw.Text(fmt.Sprintf("%9s ", c.Name), p.Subtext0)}
		row = append(row, bar...)
		row = append(row, draw.Spaces(bw-bar.Width()), seg{Text: fmt.Sprintf(" %s · %d%%", tally.Money(c.USD), tally.Pct(c.Share)), Fg: cond(huge, p.Red, p.Text), Bold: huge})
		b.body = append(b.body, row)
	}
	b.note = line{draw.Text("sessions by their p90 context; ? where it is unknown", p.Overlay0)}.Right(inner)
	return b
}

// workflow is blocks 6–7: what subagents, cold returns and moves came to.
func (v View) workflow(d tally.Dashboard, w int) block {
	p := v.Palette
	b := block{num: tally.BlockWorkflow, title: "Workflow and keep-warm", question: "Do subagents, warm pings and moves pay off?"}
	f := d.Workflow
	share := func(x float64) string {
		if x == 0 {
			return "–"
		}
		return fmt.Sprintf("%d%%", tally.Pct(x))
	}
	models := ""
	if len(f.Subagents.Types) > 0 {
		names := slices.SortedFunc(maps.Keys(f.Subagents.Types), func(a, c string) int {
			return cmp.Compare(f.Subagents.Types[c], f.Subagents.Types[a])
		})
		models = fmt.Sprintf(" · %d on %s", f.Subagents.Types[names[0]], names[0])
	}
	rows := [][4]string{
		{"subagents", tally.Money(f.Subagents.USD), share(f.Subagents.Share), fmt.Sprintf("%d runs%s", f.Subagents.Runs, models)},
		{"cold returns", tally.Money(f.Idle.USD), share(f.Idle.Share), fmt.Sprintf("%d returns · p90 $%.2f", f.Idle.Returns, f.Idle.P90)},
		{"auto-handoff", "", "", fmt.Sprintf("%d moved · %d skipped", f.Moves.Moved, f.Moves.Skipped)},
	}
	b.body = append(b.body, line{draw.Text(fmt.Sprintf("%-14s%7s%7s   note", "what", "cost", "share"), p.Overlay1)})
	for _, r := range rows {
		b.body = append(b.body, line{draw.Text(fmt.Sprintf("%-14s%7s%7s   ", r[0], r[1], r[2]), p.Text), draw.Text(r[3], p.Subtext0)})
	}
	if len(f.Moves.Why) > 0 {
		whys := slices.SortedFunc(maps.Keys(f.Moves.Why), func(a, b string) int {
			return cmp.Or(f.Moves.Why[b]-f.Moves.Why[a], strings.Compare(a, b)) // the most first
		})
		var parts []string
		for _, why := range whys[:min(len(whys), shownSkips)] {
			parts = append(parts, fmt.Sprintf("%s %d", why, f.Moves.Why[why]))
		}
		if more := len(whys) - shownSkips; more > 0 {
			parts = append(parts, fmt.Sprintf("%d more", more))
		}
		b.body = append(b.body, nil)
		for i, l := range draw.Wrap("skips: "+strings.Join(parts, " · "), w-4-7) {
			b.body = append(b.body, line{draw.Text(cond(i == 0, "", "       ")+l, p.Overlay1)})
		}
	}
	for _, c := range d.CacheLife {
		b.body = append(b.body, nil)
		b.body = append(b.body, v.cacheLife(c)...)
	}
	if len(d.CacheLife) > 0 {
		b.note = line{draw.Text(fmt.Sprintf("hit = ≥%d%% of prior context from cache · rates need ≥%d returns", tally.Pct(tally.KeptShare), fewReturns), p.Overlay0)}.Right(w - 4)
	}
	return b
}

// The cache after idle table: its idle column, each cell at least (wider
// when its widest cell needs it), and a bar's cells.
const (
	lifeLabel = 9
	lifeCell  = 26
	lifeBar   = 10
)

// The cache after idle's rules: a rate shows from fewReturns returns, and
// its colour by its size.
const (
	fewReturns = 10
	keptWell   = 80 // percent
	keptHalf   = 50
	shortGap   = 30 * 60 // seconds: the spans below it show as one
)

// cacheLife is an agent's lines of block 6–7: how often its cache lived
// through an idle gap, with no ping and after pings, and its pings.
func (v View) cacheLife(c tally.CacheLife) []line {
	p := v.Palette
	gaps, warmed := joinShort(c.Gaps), joinShort(c.Warmed)
	head := line{draw.Text(v.mark(c.Agent), v.colour(c.Agent)), draw.Bold(" "+c.Agent+" cache after idle", p.Text), draw.Text(" · ", p.Overlay0), draw.Text("warm pings: ", p.Overlay1)}
	switch n, k := c.Pings.Returns, c.Pings.Kept; {
	case n == 0:
		head = append(head, draw.Text("none yet", p.Overlay1))
	case n < fewReturns:
		head = append(head, draw.Text(fmt.Sprintf("%d/%d hit", k, n), p.Subtext0), draw.Text(" · few", p.Overlay1))
	default:
		pct, colour := v.keptColour(k, n)
		head = append(head, seg{Text: fmt.Sprintf("%d%%", pct), Fg: colour, Bold: pct < keptHalf}, draw.Text(fmt.Sprintf(" hit (%d/%d)", k, n), p.Subtext0))
	}
	var rows [][2]line
	cw := lifeCell
	for i, g := range gaps {
		var w tally.GapSpan
		if i < len(warmed) {
			w = warmed[i]
		}
		r := [2]line{v.keptCell(g.Kept, g.Returns), v.keptCell(w.Kept, w.Returns)}
		cw = max(cw, r[0].Width()+1, r[1].Width()+1)
		rows = append(rows, r)
	}
	out := []line{head, {draw.Text(fmt.Sprintf("%-*s%-*s %s", lifeLabel, "idle", cw, "hit, no ping", "hit, after ping"), p.Overlay1)}}
	for i, r := range rows {
		l := append(line{draw.Text(fmt.Sprintf("%-*s", lifeLabel, gaps[i].Name), p.Subtext0)}, r[0]...)
		out = append(out, append(append(l, draw.Spaces(cw-r[0].Width()+1)), r[1]...))
	}
	return out
}

// keptCell is kept of n returns: a bar of the share kept and the rate in
// its colour, and the counts; the counts alone under fewReturns, "–" for
// none.
func (v View) keptCell(kept, n int) line {
	p := v.Palette
	switch {
	case n == 0:
		return line{draw.Text("–", p.Overlay0)}
	case n < fewReturns:
		return line{draw.Text(fmt.Sprintf("%d/%d", kept, n), p.Subtext0), draw.Text(" · few", p.Overlay1)}
	}
	pct, colour := v.keptColour(kept, n)
	b := hbar([]part{{float64(kept) / float64(n) * 100, colour}}, lifeBar/100.0, lifeBar)
	return append(append(b, draw.Spaces(lifeBar-b.Width())), seg{Text: fmt.Sprintf(" %3d%%", pct), Fg: colour, Bold: pct < keptHalf}, draw.Text(fmt.Sprintf(" (%d/%d)", kept, n), p.Subtext0))
}

// keptColour is the percent kept of n, and its colour.
func (v View) keptColour(kept, n int) (int, string) {
	pct := tally.Pct(float64(kept) / float64(n))
	switch {
	case pct >= keptWell:
		return pct, v.Palette.Green
	case pct >= keptHalf:
		return pct, v.Palette.Yellow
	}
	return pct, v.Palette.Red
}

// joinShort makes the spans below shortGap one span.
func joinShort(spans []tally.GapSpan) []tally.GapSpan {
	var out []tally.GapSpan
	for _, g := range spans {
		short := g.Below > 0 && g.Below <= shortGap
		if n := len(out); short && n > 0 && out[n-1].Below > 0 && out[n-1].Below <= shortGap {
			j := &out[n-1]
			j.Below, j.Returns, j.Kept = g.Below, j.Returns+g.Returns, j.Kept+g.Kept
			j.Name = fmt.Sprintf("%d–%dm", j.Above/60, j.Below/60)
			continue
		}
		out = append(out, g)
	}
	return out
}

// sessions is block 8: the sessions that cost most, as many as n.
func (v View) sessions(d tally.Dashboard, w, n int) block {
	p := v.Palette
	b := block{num: tally.BlockSessions, title: "Sessions that cost most", question: "Is one session burning far more than the rest?"}
	key := min(60, max(20, w-4-3-8-8-3-22-12))
	b.body = append(b.body, line{draw.Text(fmt.Sprintf("   %-*s%8s%8s   %-22s%12s", key, "session", "cost", "share", "most of it", "p90 context"), p.Overlay1)})
	for _, r := range d.Sessions[:min(n, len(d.Sessions))] {
		ctx, big := "?", false
		if r.P90 != nil {
			ctx, big = fmt.Sprintf("%dk", *r.P90/1000), *r.P90 > tally.HugeContext
		}
		sess := draw.Cut(r.Key, key-1)
		b.body = append(b.body, line{
			draw.Text(" "+v.mark(r.Agent)+" ", v.colour(r.Agent)), draw.Text(sess, p.Text), draw.Spaces(key - draw.Width(sess)),
			draw.Bold(fmt.Sprintf("%8s", tally.Money(r.USD)), p.Text), draw.Text(fmt.Sprintf("%7.1f%%", r.Share*100), p.Subtext0),
			draw.Text(fmt.Sprintf("   %-22s", fmt.Sprintf("%s %d%%", r.Most, tally.Pct(r.MostShare))), p.Subtext0),
			seg{Text: fmt.Sprintf("%12s", ctx), Fg: cond(big, p.Red, p.Text), Bold: big},
		})
	}
	b.note = line{draw.Text("shares are of each agent's own spend", p.Overlay0)}
	return b
}
