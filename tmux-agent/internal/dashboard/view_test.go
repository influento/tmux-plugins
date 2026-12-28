package dashboard

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

var testPalette = theme.Palette{Red: "red", Yellow: "yellow", Green: "green", Text: "text", Subtext0: "subtext0", Overlay1: "overlay1", Overlay0: "overlay0"}

// spans are the tally's five spans of gaps, each {returns, kept}.
func spans(rk ...[2]int) []tally.GapSpan {
	names := []string{"5–10m", "10–30m", "30–60m", "1–2h", ">2h"}
	bounds := []int64{300, 600, 1800, 3600, 7200, 0}
	var out []tally.GapSpan
	for i, n := range names {
		out = append(out, tally.GapSpan{Name: n, Above: bounds[i], Below: bounds[i+1], Returns: rk[i][0], Kept: rk[i][1]})
	}
	return out
}

var noReturns = spans([2]int{}, [2]int{}, [2]int{}, [2]int{}, [2]int{})

func text(l line) string {
	var b strings.Builder
	for _, x := range l {
		b.WriteString(x.Text)
	}
	return b.String()
}

// cells are an idle row's label, and its two cells' words: the bar, the
// rate and the counts.
func cells(l line) (string, []string, []string) {
	r := []rune(text(l))
	at := func(from, to int) string { return string(r[min(len(r), from):min(len(r), to)]) }
	first := lifeLabel + lifeCell
	return strings.TrimSpace(at(0, lifeLabel)), strings.Fields(at(lifeLabel, first)), strings.Fields(at(first+1, len(r)))
}

// row is the body's line that starts with prefix.
func row(t *testing.T, body []line, prefix string) line {
	t.Helper()
	for _, l := range body {
		if strings.HasPrefix(strings.TrimSpace(text(l)), prefix) {
			return l
		}
	}
	t.Fatalf("no line starts with %q in\n%s", prefix, dump(body))
	return nil
}

func dump(body []line) string {
	var out []string
	for _, l := range body {
		out = append(out, text(l))
	}
	return strings.Join(out, "\n")
}

// look is the segment whose text is x.
func look(t *testing.T, l line, x string) seg {
	t.Helper()
	for _, sg := range l {
		if strings.TrimSpace(sg.Text) == x {
			return sg
		}
	}
	t.Fatalf("no segment %q in %q", x, text(l))
	return seg{}
}

func bar(n int) string { return strings.Repeat("█", n) }

// Block 6–7 shows each agent's cache after idle: an idle span a row, 5–10m
// and 10–30m as one; with no ping and after pings, a bar of the share kept
// in 10 cells, the rate and the counts from 10 returns, the counts and
// "few" under 10, "–" for none; the rate's colour by its size.
func TestWorkflowCacheLife(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette, Marks: map[string][2]string{"agy": {"✦", "blue"}}}
	d := tally.Dashboard{CacheLife: []tally.CacheLife{{
		Agent:  "agy",
		Gaps:   spans([2]int{6, 5}, [2]int{4, 4}, [2]int{10, 6}, [2]int{20, 8}, [2]int{10, 0}),
		Warmed: spans([2]int{}, [2]int{}, [2]int{3, 1}, [2]int{}, [2]int{}),
		Pings:  tally.Pings{Returns: 25, Kept: 20},
	}}}
	b := v.workflow(d, 120)

	if got, want := strings.TrimSpace(text(row(t, b.body, "✦"))), "✦ agy cache after idle · warm pings: 80% hit (20/25)"; got != want {
		t.Errorf("head = %q, want %q", got, want)
	}
	if got := strings.Fields(text(row(t, b.body, "idle"))); !slices.Equal(got, []string{"idle", "hit,", "no", "ping", "hit,", "after", "ping"}) {
		t.Errorf("column heads = %q", got)
	}
	for _, c := range []struct {
		idle          string
		noPing, after []string
	}{
		{"5–30m", []string{bar(9), "90%", "(9/10)"}, []string{"–"}},
		{"30–60m", []string{bar(6), "60%", "(6/10)"}, []string{"1/3", "·", "few"}},
		{"1–2h", []string{bar(4), "40%", "(8/20)"}, []string{"–"}},
		{">2h", []string{"0%", "(0/10)"}, []string{"–"}},
	} {
		label, noPing, after := cells(row(t, b.body, c.idle))
		if label != c.idle || !slices.Equal(noPing, c.noPing) || !slices.Equal(after, c.after) {
			t.Errorf("row %s = %q %q %q, want %q %q", c.idle, label, noPing, after, c.noPing, c.after)
		}
	}
	for _, c := range []struct {
		idle, rate, colour string
		bold               bool
	}{{"5–30m", "90%", "green", false}, {"30–60m", "60%", "yellow", false}, {"1–2h", "40%", "red", true}} {
		l := row(t, b.body, c.idle)
		if sg := look(t, l, c.rate); sg.Fg != c.colour || sg.Bold != c.bold {
			t.Errorf("%s in %s bold %v, want %s bold %v", c.rate, sg.Fg, sg.Bold, c.colour, c.bold)
		}
		for _, sg := range l {
			if strings.Contains(sg.Text, "█") && sg.Fg != c.colour {
				t.Errorf("%s's bar in %s, want %s", c.idle, sg.Fg, c.colour)
			}
		}
	}
	if got := look(t, row(t, b.body, "✦"), "80%").Fg; got != "green" {
		t.Errorf("pings' 80%% in %s, want green", got)
	}
	if got := strings.TrimSpace(text(b.note)); got != "hit = ≥50% of prior context from cache · rates need ≥10 returns" {
		t.Errorf("note = %q", got)
	}
}

// Wide counts keep each cell under its column head.
func TestWorkflowCacheLifeWide(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette}
	d := tally.Dashboard{CacheLife: []tally.CacheLife{{
		Agent:  "agy",
		Gaps:   spans([2]int{1000, 1000}, [2]int{614, 479}, [2]int{}, [2]int{}, [2]int{}),
		Warmed: spans([2]int{12345, 12000}, [2]int{}, [2]int{}, [2]int{}, [2]int{}),
	}}}
	body := v.workflow(d, 200).body
	head, r := text(row(t, body, "idle")), text(row(t, body, "5–30m"))
	col := len([]rune(head[:strings.Index(head, "hit, after ping")]))
	if got := []rune(r)[col-1:]; got[0] != ' ' || !strings.HasPrefix(strings.TrimSpace(string(got)), bar(9)) {
		t.Errorf("after ping's cell does not start under its head:\n%s\n%s", head, r)
	}
}

func TestWorkflowCacheLifePings(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette, Marks: map[string][2]string{"agy": {"✦", "blue"}}}
	for _, c := range []struct {
		name  string
		pings tally.Pings
		want  string
	}{
		{"none", tally.Pings{}, "✦ agy cache after idle · warm pings: none yet"},
		{"few", tally.Pings{Returns: 4, Kept: 3}, "✦ agy cache after idle · warm pings: 3/4 hit · few"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := tally.Dashboard{CacheLife: []tally.CacheLife{{Agent: "agy", Gaps: spans([2]int{}, [2]int{}, [2]int{}, [2]int{}, [2]int{1, 1}), Warmed: noReturns, Pings: c.pings}}}
			body := v.workflow(d, 120).body
			if got := strings.TrimSpace(text(row(t, body, "✦"))); got != c.want {
				t.Errorf("head = %q, want %q", got, c.want)
			}
		})
	}
}

// An idle span with no span after pings beside it shows "–" there.
func TestWorkflowCacheLifeFewerWarmed(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette}
	gaps := spans([2]int{}, [2]int{}, [2]int{10, 9}, [2]int{}, [2]int{10, 6})
	for _, c := range []struct {
		name   string
		warmed []tally.GapSpan
		after  []string // 30–60m's cell
	}{
		{"none", nil, []string{"–"}},
		{"some", spans([2]int{}, [2]int{}, [2]int{3, 1}, [2]int{}, [2]int{})[:3], []string{"1/3", "·", "few"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			body := v.workflow(tally.Dashboard{CacheLife: []tally.CacheLife{{Agent: "agy", Gaps: gaps, Warmed: c.warmed}}}, 120).body
			if _, noPing, after := cells(row(t, body, "30–60m")); !slices.Equal(noPing, []string{bar(9), "90%", "(9/10)"}) || !slices.Equal(after, c.after) {
				t.Errorf("row 30–60m = %q %q, want after ping %q", noPing, after, c.after)
			}
			if _, noPing, after := cells(row(t, body, ">2h")); !slices.Equal(noPing, []string{bar(6), "60%", "(6/10)"}) || !slices.Equal(after, []string{"–"}) {
				t.Errorf("row >2h = %q %q, want after ping –", noPing, after)
			}
		})
	}
}

// With no gap returns in the period, block 6–7 has no cache after idle.
func TestWorkflowNoCacheLife(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette}
	for _, d := range []tally.Dashboard{{}, {CacheLife: []tally.CacheLife{}}} {
		b := v.workflow(d, 120)
		if strings.Contains(dump(b.body), "cache after idle") || b.note != nil {
			t.Errorf("cache after idle shown without returns:\n%s\nnote %q", dump(b.body), text(b.note))
		}
	}
}

func TestWorkflowSubagentTopType(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette}
	var d tally.Dashboard
	d.Workflow.Subagents.Runs = 12
	d.Workflow.Subagents.Types = map[string]int{"haiku": 2, "sonnet": 7, "opus": 3}
	b := v.workflow(d, 120)
	got := text(row(t, b.body, "subagents"))
	if !strings.Contains(got, "12 runs · 7 on sonnet") {
		t.Errorf("subagents row = %q, want %q", got, "12 runs · 7 on sonnet")
	}
}

// Repository, model and session names containing wide runes are truncated and
// padded by terminal cell width so wide-text rows align with ASCII rows.
func TestCacheWideRepoCut(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette}
	wide := strings.Repeat("世界", 6) // 12 runes, 24 cells

	b := v.cache(tally.Dashboard{Repos: []tally.RepoSpend{
		{Repo: wide, USD: 10, Misses: 1},
		{Repo: "ascii-repo", USD: 10, Misses: 1},
	}})
	// cache cuts repo names to 17 cells: 8 wide runes (16 cells) + "…" (1 cell).
	want := strings.Repeat("世界", 4) + "…"
	wideRow := row(t, b.body, want)
	asciiRow := row(t, b.body, "ascii-repo")
	if wideRow.Width() != asciiRow.Width() {
		t.Errorf("cache wide row width = %d, ascii row width = %d\nwide:  %q\nascii: %q",
			wideRow.Width(), asciiRow.Width(), text(wideRow), text(asciiRow))
	}

	spend := v.spend(tally.Dashboard{
		Spend: []tally.AgentSpend{{Agent: "claude", USD: 20}},
		Repos: []tally.RepoSpend{
			{Repo: wide, USD: 10, ByAgent: map[string]float64{"claude": 10}},
			{Repo: "ascii-repo", USD: 10, ByAgent: map[string]float64{"claude": 10}},
		},
	}, 80)
	if w, a := row(t, spend.body, "世界"), row(t, spend.body, "ascii-repo"); w.Width() != a.Width() {
		t.Errorf("spend wide row width = %d, ascii row width = %d", w.Width(), a.Width())
	}

	models := v.models(tally.Dashboard{Models: []tally.ModelSpend{
		{Agent: "claude", Model: wide, Effort: "high", USD: 10, Share: 0.5},
		{Agent: "claude", Model: "ascii-model", Effort: "high", USD: 10, Share: 0.5},
	}})
	if w, a := models.body[1], models.body[2]; w.Width() != a.Width() {
		t.Errorf("models wide row width = %d, ascii row width = %d", w.Width(), a.Width())
	}

	sessions := v.sessions(tally.Dashboard{Sessions: []tally.SessionSpend{
		{Agent: "claude", Key: wide, USD: 10, Share: 0.5, Most: "cache", MostShare: 0.5},
		{Agent: "claude", Key: "ascii-session", USD: 10, Share: 0.5, Most: "cache", MostShare: 0.5},
	}}, 120, 5)
	if w, a := sessions.body[1], sessions.body[2]; w.Width() != a.Width() {
		t.Errorf("sessions wide row width = %d, ascii row width = %d", w.Width(), a.Width())
	}
}

// The huge-context KPI tile and block 5 select the >300k bucket by Above
// rather than by slice index, so empty, short or reordered Context slices
// render without panicking or mislabelling.
func TestHugeContextSelection(t *testing.T) {
	t.Parallel()
	v := View{Width: 120, Height: 40, Palette: testPalette, Loc: time.UTC}

	t.Run("empty and short context do not panic", func(t *testing.T) {
		t.Parallel()
		for _, ctx := range [][]tally.ContextSlice{
			nil,
			{},
			{{Above: 0, Below: 100_000, Name: "<100k", USD: 100, Share: 1}},
		} {
			d := tally.Dashboard{USD: 100, Context: ctx}
			lines, _ := Render(d, v)
			if len(lines) == 0 {
				t.Fatal("Render returned no lines")
			}
			tiles := dump(v.tiles(d, 120))
			if !strings.Contains(tiles, "SPEND AT CONTEXT >300K") || !strings.Contains(tiles, "$0 of $100 priced") {
				t.Errorf("unexpected tiles for %+v:\n%s", ctx, tiles)
			}
		}
	})

	t.Run("selected by Above regardless of index", func(t *testing.T) {
		t.Parallel()
		// Put >300k at index 4 (after an extra bucket) and another bucket at index 3.
		d := tally.Dashboard{
			USD: 100,
			Context: []tally.ContextSlice{
				{Above: 0, Below: 50_000, Name: "<50k", USD: 5, Share: 0.05},
				{Above: 50_000, Below: 100_000, Name: "50k–100k", USD: 5, Share: 0.05},
				{Above: 100_000, Below: 200_000, Name: "100k–200k", USD: 10, Share: 0.10},
				{Above: 200_000, Below: tally.HugeContext, Name: "200k–300k", USD: 20, Share: 0.20},
				{Above: tally.HugeContext, Below: 0, Name: ">300k", USD: 60, Share: 0.60},
			},
		}
		tiles := dump(v.tiles(d, 120))
		if !strings.Contains(tiles, "60%") || !strings.Contains(tiles, "$60 of $100 priced") {
			t.Errorf("huge tile did not pick >300k bucket:\n%s", tiles)
		}

		blk := v.context(d, 80)
		mid := row(t, blk.body, "200k–300k")
		if sg := look(t, mid, "$20 · 20%"); sg.Fg != "text" || sg.Bold {
			t.Errorf("200k–300k row at index 3 highlighted as huge: fg=%q bold=%v", sg.Fg, sg.Bold)
		}
		huge := row(t, blk.body, ">300k")
		if sg := look(t, huge, "$60 · 60%"); sg.Fg != "red" || !sg.Bold {
			t.Errorf(">300k row at index 4 not highlighted as huge: fg=%q bold=%v", sg.Fg, sg.Bold)
		}
	})
}

// Each of the tally's blocks has a card that shows the block's acts.
func TestRenderActsOfEachBlock(t *testing.T) {
	t.Parallel()
	blocks := []string{
		tally.BlockRunway, tally.BlockSpend, tally.BlockModels, tally.BlockCache,
		tally.BlockContext, tally.BlockWorkflow, tally.BlockSessions,
	}
	d := tally.Dashboard{Period: "7d", Context: make([]tally.ContextSlice, 4)}
	for _, b := range blocks {
		d.Acts = append(d.Acts, tally.Act{Block: b, Text: "act of block " + b})
	}
	lines, _ := Render(d, View{Width: 120, Height: 40, Palette: testPalette, Loc: time.UTC})
	screen := strings.Join(lines, "\n")
	for _, a := range d.Acts {
		if n := strings.Count(screen, a.Text); n != 1 {
			t.Errorf("%q shows %d times; want once", a.Text, n)
		}
	}
}

// Click hit spans use terminal cell width so wide runes in header chips do not
// shrink a chip's hit box or shift subsequent chips' hit columns.
func TestRenderHitsWide(t *testing.T) {
	t.Parallel()
	v := View{
		Width:   120,
		Height:  40,
		Palette: testPalette,
		Marks:   map[string][2]string{"wide": {"世界", "blue"}, "agy": {"✦", "green"}},
		Periods: []string{"7d"},
		Agents:  []string{"", "wide", "agy"},
		Loc:     time.UTC,
	}
	d := tally.Dashboard{
		At:      time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC),
		Period:  "7d",
		Context: make([]tally.ContextSlice, 4),
	}
	_, hits := Render(d, v)

	spanOf := func(pick string) (from, to int, ok bool) {
		for _, h := range hits {
			if h.Pick != pick {
				continue
			}
			if !ok {
				from, to, ok = h.From, h.To, true
			} else {
				from = min(from, h.From)
				to = max(to, h.To)
			}
		}
		return from, to, ok
	}

	// Header is right-aligned to 120 cells with trailing space after each chip:
	// "[all] " (6), "[世界] " (7), "[✦] " (4).
	for _, want := range []struct {
		pick     string
		from, to int
	}{
		{"agent ", 103, 108},
		{"agent wide", 109, 115},
		{"agent agy", 116, 119},
	} {
		from, to, ok := spanOf(want.pick)
		if !ok {
			t.Fatalf("no hit for %q in %v", want.pick, hits)
		}
		if from != want.from || to != want.to {
			t.Errorf("hit %q = [%d, %d), want [%d, %d)", want.pick, from, to, want.from, want.to)
		}
	}
}

func TestRunwayLegend(t *testing.T) {
	t.Parallel()
	v := View{
		Palette: testPalette,
		Marks:   map[string][2]string{"agy": {"✦", "blue"}, "claude": {"◆", "yellow"}},
		Loc:     time.UTC,
	}

	t.Run("plans and past weeks", func(t *testing.T) {
		t.Parallel()
		b := v.runway(tally.Dashboard{Plans: []tally.Plan{
			{Agent: "claude", Name: "pro"},
			{Agent: "agy", Name: "team"},
		}}, 80)
		if len(b.body) == 0 {
			t.Fatal("runway returned empty body")
		}
		want := "━ ◆ pro   ━ ✦ team   ━ past weeks"
		if got := text(b.body[0]); got != want {
			t.Errorf("legend = %q, want %q", got, want)
		}
	})

	t.Run("no plans", func(t *testing.T) {
		t.Parallel()
		b := v.runway(tally.Dashboard{}, 80)
		if len(b.body) == 0 {
			t.Fatal("runway returned empty body")
		}
		if got, want := text(b.body[0]), "━ past weeks"; got != want {
			t.Errorf("legend = %q, want %q", got, want)
		}
	})

	t.Run("narrow width", func(t *testing.T) {
		t.Parallel()
		b := v.runway(tally.Dashboard{Plans: []tally.Plan{{Agent: "agy", Name: "team"}}}, 20)
		if len(b.body) != 0 {
			t.Errorf("narrow runway body len = %d, want 0", len(b.body))
		}
	})
}

func TestFullPlanTileAndRunway(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	fullAt := start.Add(4 * 24 * time.Hour)
	resets := start.Add(7 * 24 * time.Hour)
	v := View{
		Palette: testPalette,
		Marks:   map[string][2]string{"claude": {"◆", "yellow"}},
		Loc:     time.UTC,
	}
	d := tally.Dashboard{
		Period: "7d",
		Plans: []tally.Plan{{
			Agent: "claude",
			Name:  "Claude",
			Week: &tally.Window{
				Start:  start,
				Resets: resets,
				Points: [][2]float64{{96, 100}},
				Used:   100,
				Full:   &fullAt,
			},
		}},
	}

	tiles := dump(v.tiles(d, 140))
	if !strings.Contains(tiles, "▲ full since Mon 12:00") {
		t.Errorf("tiles missing full note:\n%s", tiles)
	}
	if strings.Contains(tiles, "runs out") || strings.Contains(tiles, "too early") {
		t.Errorf("tiles should not show projection note for full plan:\n%s", tiles)
	}

	runway := dump(v.runway(d, 100).body)
	if !strings.Contains(runway, "◆ full Mon 12:00") {
		t.Errorf("runway missing full label:\n%s", runway)
	}
	if strings.Contains(runway, "out ~") {
		t.Errorf("runway should not show runs-out projection for full plan:\n%s", runway)
	}
}
