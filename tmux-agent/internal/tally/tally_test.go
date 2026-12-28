package tally

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/cells"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

const (
	sessA = "aaaaaaaa-1111-4222-8333-444444444444"
	sessB = "bbbbbbbb-1111-4222-8333-444444444444"
)

// testStore holds two sessions: proj-a's, with calls on two days (model-b's
// at no effort the agent said) and a subagent, and proj-b's, with one call.
func testStore(t *testing.T) *store.Store {
	t.Helper()
	st := &store.Store{Dir: t.TempDir()}
	a := store.Usage{Agent: "fakeagent", Session: sessA, Cwd: "/work/proj-a", Title: "fix the build", Version: 1}
	a.Add(time.Date(2026, 1, 5, 21, 30, 0, 0, time.UTC), "model-a", "high", store.Tokens{Input: 1, CacheWrite: 9, CacheRead: 1000, Output: 50})
	a.Add(time.Date(2026, 1, 5, 21, 45, 0, 0, time.UTC), "model-a", "high", store.Tokens{Input: 1, CacheWrite: 9, CacheRead: 1000, Output: 50})
	a.Add(time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), "model-b", "", store.Tokens{Input: 5, CacheRead: 10, Output: 5})
	b := store.Usage{Agent: "fakeagent", Session: sessB, Cwd: "/work/proj-b", Version: 1}
	b.Add(time.Date(2026, 1, 6, 10, 0, 0, 0, time.UTC), "model-a", "medium", store.Tokens{Input: 100, CacheRead: 1, Output: 1})
	for _, u := range []store.Usage{a, b} {
		if err := st.SaveUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	sub := func(id, typ string, tok *store.Tokens) {
		if err := st.UpdateSubagent("fakeagent", sessA, id, func(s *store.Subagent) {
			s.Type, s.Model, s.Effort, s.Started, s.Tokens = typ, "model-b", "low", time.Date(2026, 1, 6, 9, 5, 0, 0, time.UTC).Unix(), tok
		}); err != nil {
			t.Fatal(err)
		}
	}
	sub("sub1", "explore", &store.Tokens{Input: 2, CacheRead: 20, Output: 2})
	sub("sub2", "explore", nil) // still runs: no tokens yet
	return st
}

func loadEntries(t *testing.T, st *store.Store, agents []string, at Attribution) []Entry {
	t.Helper()
	d, err := Load(st, agents, at)
	if err != nil {
		t.Fatal(err)
	}
	return d.Entries
}

func group(t *testing.T, by, sortBy string, since time.Time, loc *time.Location) []Row {
	t.Helper()
	entries := loadEntries(t, testStore(t), []string{"fakeagent"}, Attribution{})
	r, err := Group(entries, Options{Since: since, By: by, Sort: sortBy, Loc: loc})
	if err != nil {
		t.Fatal(err)
	}
	return r.Rows
}

func keys(rows []Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Key)
	}
	return out
}

func TestGroup(t *testing.T) {
	plus3 := time.FixedZone("UTC+3", 3*3600)
	cases := []struct {
		name, by, sortBy string
		loc              *time.Location
		since            time.Time
		want             []string
	}{
		// 21:30 UTC is Jan 06 at UTC+3: every call falls on one day.
		{"days in their zone", "day", "total", plus3, time.Time{}, []string{"Tue Jan 06"}},
		{"days in order", "day", "total", time.UTC, time.Time{}, []string{"Mon Jan 05", "Tue Jan 06"}},
		{"since drops earlier", "day", "total", time.UTC, time.Date(2026, 1, 6, 0, 0, 0, 0, time.UTC), []string{"Tue Jan 06"}},
		{"sessions, most first", "session", "total", time.UTC, time.Time{}, []string{"aaaaaaaa proj-a · fix the build", "bbbbbbbb proj-b"}},
		{"sessions, most fresh first", "session", "fresh", time.UTC, time.Time{}, []string{"bbbbbbbb proj-b", "aaaaaaaa proj-a · fix the build"}},
		{"types", "type", "total", time.UTC, time.Time{}, []string{"main", "explore"}},
		{"models and efforts", "model", "output", time.UTC, time.Time{}, []string{"model-a high", "model-b ?", "model-b low", "model-a medium"}},
		{"paths", "path", "cache", time.UTC, time.Time{}, []string{"/work/proj-a", "/work/proj-b"}},
		{"agents", "agent", "total", time.UTC, time.Time{}, []string{"fakeagent"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := keys(group(t, c.by, c.sortBy, c.since, c.loc)); !slices.Equal(got, c.want) {
				t.Errorf("rows = %q, want %q", got, c.want)
			}
		})
	}
}

// A subagent counts with its session, and once as a run.
func TestGroupSubagents(t *testing.T) {
	rows := group(t, "session", "total", time.Time{}, time.UTC)
	want := Totals{Input: 2 + 5 + 2, CacheWrite: 18, CacheRead: 2010 + 20, Output: 105 + 2, Subagents: 1}
	if kinds(rows[0].Totals) != kinds(want) || rows[0].Session != sessA || rows[0].Agent != "fakeagent" {
		t.Errorf("row = %+v, want %+v", rows[0], want)
	}
	explore := group(t, "type", "total", time.Time{}, time.UTC)[1]
	if explore.Subagents != 1 || explore.Output != 2 {
		t.Errorf("explore = %+v", explore)
	}
}

// kinds is a row's tokens by kind and its counts.
func kinds(t Totals) [6]int64 {
	return [6]int64{t.Input, t.CacheWrite, t.CacheRead, t.Output, int64(t.Subagents), int64(t.Runs)}
}

func TestHitRate(t *testing.T) {
	if h := hitRate(0, 0, 0); h != nil {
		t.Errorf("no input: %v, want nil", *h)
	}
	for _, c := range []struct {
		input, write, read int64
		want               float64
	}{{1, 9, 990, 0.99}, {0, 10, 0, 0}, {0, 0, 7, 1}, {1, 2, 3, 0.5}, {0, 1, 2, 0.6667}} {
		if h := hitRate(c.input, c.write, c.read); h == nil || *h != c.want {
			t.Errorf("hitRate(%d, %d, %d) = %v, want %v", c.input, c.write, c.read, h, c.want)
		}
	}
}

// Every row, its runs' line and the total carry the hit rate and the
// tokens of each model and effort, the most first; by model a row is one.
func TestGroupModels(t *testing.T) {
	entries := loadEntries(t, testStore(t), []string{"fakeagent"}, Attribution{})
	r, err := Group(entries, Options{By: "session", Sort: "total", Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	a := r.Rows[0]
	if a.CacheHit == nil || *a.CacheHit != 0.9869 { // 2030 of 9 + 18 + 2030
		t.Errorf("hit = %v", a.CacheHit)
	}
	type use struct {
		model, effort string
		total         int64
		subagents     int
	}
	var got []use
	for _, u := range a.Models {
		got = append(got, use{u.Model, u.Effort, u.Total(), u.Subagents})
	}
	want := []use{{"model-a", "high", 2120, 0}, {"model-b", "low", 24, 1}, {"model-b", "", 20, 0}}
	if !slices.Equal(got, want) {
		t.Errorf("models = %+v, want %+v", got, want)
	}
	if b := a.Models[1]; b.CacheHit == nil || *b.CacheHit != 0.9091 { // 20 of 2 + 20
		t.Errorf("model-b low hit = %v", b.CacheHit)
	}
	if c := a.modelCell(); c != "model-a high +2" {
		t.Errorf("cell = %q", c)
	}
	if len(r.Total.Models) != 4 || r.Total.CacheHit == nil {
		t.Errorf("total = %+v", r.Total)
	}

	r, err = Group(entries, Options{By: "model", Sort: "total", Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range append(r.Rows, Row{Totals: r.Total}) {
		if row.Models != nil || row.CacheHit == nil {
			t.Errorf("by model, row %q: models %v, hit %v", row.Key, row.Models, row.CacheHit)
		}
	}
	if top := r.Rows[0]; top.Model != "model-a" || top.Effort != "high" {
		t.Errorf("by model, first row = %+v", top)
	}
}

// A use is named without its agent's name, its effort ? when unknown.
func TestUseLabel(t *testing.T) {
	for _, c := range []struct {
		u    Use
		want string
	}{
		{Use{Model: "fakeagent-big-2", Effort: "high", agent: "fakeagent"}, "big-2 high"},
		{Use{Model: "other-big-2", Effort: "low", agent: "fakeagent"}, "other-big-2 low"},
		{Use{Model: "fakeagent-big-2", agent: "fakeagent"}, "big-2 ?"},
		{Use{agent: "fakeagent"}, "?"},
	} {
		if got := c.u.label(); got != c.want {
			t.Errorf("label(%+v) = %q, want %q", c.u, got, c.want)
		}
	}
}

func TestGroupFilters(t *testing.T) {
	entries := loadEntries(t, testStore(t), []string{"fakeagent"}, Attribution{})
	cases := []struct {
		name, model, effort string
		want                []string
	}{
		{"a model", "model-b", "", []string{"model-b low", "model-b ?"}},
		{"part of a name", "-a", "", []string{"model-a high", "model-a medium"}},
		{"an effort", "", "medium", []string{"model-a medium"}},
		{"an effort in another case", "", "Medium", []string{"model-a medium"}},
		{"an unknown effort", "", "?", []string{"model-b ?"}},
		{"both", "model-b", "low", []string{"model-b low"}},
		{"none left", "model-c", "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := Group(entries, Options{By: "model", Sort: "total", Loc: time.UTC, Model: c.model, Effort: c.effort})
			if err != nil {
				t.Fatal(err)
			}
			if got := keys(r.Rows); !slices.Equal(got, c.want) {
				t.Errorf("rows = %q, want %q", got, c.want)
			}
		})
	}
}

// A tally from before efforts, whose transcript is gone, still counts:
// its calls at no effort the agent said.
func TestEntriesOldTally(t *testing.T) {
	st := &store.Store{Dir: t.TempDir()}
	u := store.Usage{Agent: "fakeagent", Session: sessA, Cwd: "/work/proj-a", Version: 1}
	u.Add(time.Date(2026, 1, 5, 11, 0, 0, 0, time.UTC), "model-a", "high", store.Tokens{Output: 4})
	if err := st.SaveUsage(u); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(st.Dir, "sessions", "fakeagent", sessB, "usage.json")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte(`{"agent":"fakeagent","session_id":"`+sessB+`","cwd":"/work/proj-b","offset":9,`+
		`"hours":{"2026-01-05T10":{"model-a":{"input":0,"cache_write":0,"cache_read":9,"output":3}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	entries := loadEntries(t, st, []string{"fakeagent"}, Attribution{})
	r, err := Group(entries, Options{By: "model", Sort: "output", Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(r.Rows); !slices.Equal(got, []string{"model-a high", "model-a ?"}) || r.Total.Output != 7 {
		t.Errorf("rows = %q, total %+v", got, r.Total)
	}
}

func TestGroupRefusesUnknown(t *testing.T) {
	if _, err := Group(nil, Options{By: "week", Sort: "total", Loc: time.UTC}); err == nil {
		t.Error("by week: no error")
	}
	if _, err := Group(nil, Options{By: "day", Sort: "price", Loc: time.UTC}); err == nil {
		t.Error("sort by price: no error")
	}
}

func TestSince(t *testing.T) {
	loc := time.FixedZone("UTC+2", 2*3600)
	now := time.Date(2026, 1, 10, 15, 30, 0, 0, loc)
	cases := []struct {
		in   string
		want time.Time
		bad  bool
	}{
		{in: "1d", want: time.Date(2026, 1, 10, 0, 0, 0, 0, loc)},
		{in: "7d", want: time.Date(2026, 1, 4, 0, 0, 0, 0, loc)},
		{in: "24h", want: now.Add(-24 * time.Hour)},
		{in: "2026-01-02", want: time.Date(2026, 1, 2, 0, 0, 0, 0, loc)},
		{in: "all"},
		{in: "0d", bad: true},
		{in: "d", bad: true},
		{in: "7w", bad: true},
		{in: "-3d", bad: true},
		{in: "7dh", bad: true},
		{in: "7hd", bad: true},
		{in: "", bad: true},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, err := Since(c.in, now, loc)
			if (err != nil) != c.bad || !got.Equal(c.want) {
				t.Errorf("Since(%q) = %v, %v; want %v, bad %v", c.in, got, err, c.want, c.bad)
			}
		})
	}
}

func TestCount(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1_000: "1.0k", 12_345: "12.3k", 141_234_567: "141.2M", 1_734_000_000: "1.73B"} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestWriteTable(t *testing.T) {
	entries := loadEntries(t, testStore(t), []string{"fakeagent"}, Attribution{})
	r, err := Group(entries, Options{By: "session", Sort: "total", Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := r.WriteTable(&b, 1); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"session                          model            fresh in  cache read    hit  output  subagents  runs",
		"aaaaaaaa proj-a · fix the build  model-a high +2        27        2.0k  98.7%     107          1     –",
		"… 1 more",
		"total                            model-a high +3       127        2.0k  94.1%     108          1     –",
		"",
	}, "\n")
	if b.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", b.String(), want)
	}
}

// Wide characters in session titles align by terminal cells, not runes,
// in both writeAligned (Report.WriteTable) and writeColumns (SpenderReport.WriteTable).
func TestWriteTableWideChars(t *testing.T) {
	t.Parallel()
	// "日本語" is 3 runes, 6 cells; "aaaaaaaa" is 8 runes, 8 cells.
	// "aaaaaaaa · 日本語" is 14 runes, 17 cells.
	// "bbbbbbbb · ascii" is 16 runes, 16 cells.
	// By cells, the wide row is 1 cell wider, so "bbbbbbbb · ascii" gets 1 trailing space
	// before the 2-space column gap, and "total" (5 cells) gets 12 trailing spaces.
	r := Report{
		By: "session",
		Rows: []Row{
			{Key: "aaaaaaaa · 日本語", Totals: Totals{Output: 10}},
			{Key: "bbbbbbbb · ascii", Totals: Totals{Output: 20}},
		},
		Total: Totals{Output: 30},
	}
	var b bytes.Buffer
	if err := r.WriteTable(&b, 0); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"session            model  fresh in  cache read  hit  output  subagents  runs",
		"aaaaaaaa · 日本語                0           0    –      10          –     –",
		"bbbbbbbb · ascii                 0           0    –      20          –     –",
		"total                            0           0    –      30          –     –",
		"",
	}, "\n")
	if b.String() != want {
		t.Errorf("Report.WriteTable:\n%s\nwant:\n%s", b.String(), want)
	}

	// Verify SpenderReport.WriteTable (writeColumns) aligns the cost column at the same cell offset.
	sr := SpenderReport{
		Rows: []Spender{
			{Key: "aaaaaaaa · 日本語", USD: 1.50},
			{Key: "bbbbbbbb · ascii", USD: 2.50},
		},
		USD: 4.00,
	}
	b.Reset()
	if err := sr.WriteTable(&b, 0); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("SpenderReport.WriteTable lines = %d, want 4:\n%s", len(lines), b.String())
	}
	costCol := func(line, marker string) int {
		i := strings.Index(line, marker)
		if i < 0 {
			t.Fatalf("marker %q not found in %q", marker, line)
		}
		return cells.Width(line[:i])
	}
	wantCol := costCol(lines[0], "cost")
	for _, tc := range []struct {
		line, marker string
	}{
		{lines[1], "$1.50"},
		{lines[2], "$2.50"},
		{lines[3], "$4.00"},
	} {
		// Right-aligned column: right edge of value matches right edge of header/values.
		gotRight := costCol(tc.line, tc.marker) + cells.Width(tc.marker)
		wantRight := wantCol + cells.Width("cost")
		// "$1.50" is 5 cells wide vs "cost" 4 cells, so header "cost" is shifted right by 1.
		if gotRight != wantRight {
			t.Errorf("line %q: right edge of %q at cell %d, want %d\nfull table:\n%s", tc.line, tc.marker, gotRight, wantRight, b.String())
		}
	}
}

func TestCutCells(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"日本語", 6, "日本語"},
		{"日本語", 5, "日本…"},
		{"日本語", 4, "日…"},
		{"日本語", 1, "…"},
		{"日本語", 0, ""},
		{"a\u0301b", 2, "a\u0301b"},
	} {
		got := cut(c.in, c.n)
		if got != c.want {
			t.Errorf("cut(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
		if w := cells.Width(got); w > c.n {
			t.Errorf("cut(%q, %d) = %q has width %d > %d", c.in, c.n, got, w, c.n)
		}
	}
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"/a/日本語", 9, "/a/日本語"},
		{"/a/日本語", 7, "…日本語"},
		{"/a/日本語", 6, "…本語"},
		{"/a/日本語", 1, "…"},
		{"/a/日本語", 0, ""},
		{"xe\u0301b", 2, "…b"},
		{"xe\u0301b", 3, "xe\u0301b"},
	} {
		got := cutLeft(c.in, c.n)
		if got != c.want {
			t.Errorf("cutLeft(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
		if w := cells.Width(got); w > c.n {
			t.Errorf("cutLeft(%q, %d) = %q has width %d > %d", c.in, c.n, got, w, c.n)
		}
	}
}

// A parent's children and its total with them are rows of the same
// columns; a line of hidden children is as wide as it is.
func TestWriteTableChildren(t *testing.T) {
	r := Report{By: "session", Rows: []Row{{
		Key:      "parent",
		Totals:   Totals{Output: 1_234_567_890_123},
		Children: []Row{{Key: "run a", Totals: Totals{Output: 5}}, {Key: "run b"}},
		WithRuns: &Totals{Output: 7},
	}}}
	var b bytes.Buffer
	if err := r.WriteTable(&b, 1); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"session        model  fresh in  cache read  hit    output  subagents  runs",
		"parent                       0           0    –  1234.57B          –     –",
		"  ↳ run a                    0           0    –         5          –     –",
		"  ↳ … 1 more",
		"  = with runs                0           0    –         7          –     –",
		"total                        0           0    –         0          –     –",
		"",
	}, "\n")
	if b.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestWriteJSON(t *testing.T) {
	r, err := Group(nil, Options{Since: time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC), By: "day", Sort: "total", Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := r.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var got struct {
		By, Since string
		Rows      []json.RawMessage
		Total     map[string]int64
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.By != "day" || got.Since != "2026-01-04T00:00:00Z" || got.Rows == nil || len(got.Rows) != 0 || got.Total["output"] != 0 {
		t.Errorf("report = %s", b.String())
	}
}

// By model the key names the model and effort: no model column.
func TestWriteTableByModel(t *testing.T) {
	entries := loadEntries(t, testStore(t), []string{"fakeagent"}, Attribution{})
	r, err := Group(entries, Options{By: "model", Sort: "total", Loc: time.UTC, Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := r.WriteTable(&b, 0); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"model         fresh in  cache read    hit  output  subagents  runs",
		"model-a high        20        2.0k  99.0%     100          –     –",
		"total               20        2.0k  99.0%     100          –     –",
		"",
	}, "\n")
	if b.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestWriteJSONModels(t *testing.T) {
	entries := loadEntries(t, testStore(t), []string{"fakeagent"}, Attribution{})
	r, err := Group(entries, Options{By: "day", Sort: "total", Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := r.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Rows []struct {
			Key      string   `json:"key"`
			CacheHit *float64 `json:"cache_hit"`
			Models   []struct {
				Model, Effort string
				CacheRead     int64    `json:"cache_read"`
				CacheHit      *float64 `json:"cache_hit"`
			} `json:"models"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Rows) != 2 || got.Rows[0].CacheHit == nil || len(got.Rows[0].Models) != 1 {
		t.Fatalf("report = %s", b.String())
	}
	m := got.Rows[0].Models[0]
	if m.Model != "model-a" || m.Effort != "high" || m.CacheRead != 2000 || m.CacheHit == nil || *m.CacheHit != 0.9901 {
		t.Errorf("first day's model = %+v", m)
	}
}

// mapMost is the most items one parallel.Map takes at once.
const mapMost = 8

// TestLoadBoundsReads checks that Load reads no more records at once than
// one parallel.Map does. Each record is a FIFO, whose read waits until the
// test writes it: the test sees every read under way, and lets one go on
// only when all of its Map's workers wait.
func TestLoadBoundsReads(t *testing.T) {
	t.Parallel()
	const (
		sessions = mapMost + 2 // more than one Map's workers
		look     = 100 * time.Microsecond
		giveUp   = 10 * time.Second // a Load that hangs fails the test
	)
	agents := []string{"agent-a", "agent-b"}
	limit := min(runtime.GOMAXPROCS(0), mapMost)
	st := &store.Store{Dir: t.TempDir()}

	type record struct {
		path string
		data []byte
		fd   int // the write end, while its read is held
	}
	// A group is what one parallel.Map reads: an agent's tallies, or its
	// subagents.
	type group struct{ unread, held []*record }
	var groups []*group
	for _, ag := range agents {
		for i := range sessions {
			session := fmt.Sprintf("sess-%02d", i)
			if err := st.SaveUsage(store.Usage{Agent: ag, Session: session, Version: store.UsageCalls}); err != nil {
				t.Fatal(err)
			}
			if err := st.UpdateSubagent(ag, session, "sub1", func(s *store.Subagent) { s.Tokens = &store.Tokens{Input: 1} }); err != nil {
				t.Fatal(err)
			}
		}
		// Only this agent's records are regular files still.
		byName := map[string]*group{}
		err := filepath.WalkDir(st.Dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || filepath.Ext(p) != ".json" {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if err := os.Remove(p); err != nil {
				return err
			}
			g := byName[d.Name()]
			if g == nil {
				g = &group{}
				byName[d.Name()] = g
				groups = append(groups, g)
			}
			g.unread = append(g.unread, &record{path: p, data: data})
			return syscall.Mkfifo(p, 0o600)
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	var got Data
	done := make(chan error, 1)
	go func() {
		var err error
		got, err = Load(st, agents, Attribution{})
		done <- err
	}()
	peak := 0
	for start := time.Now(); ; {
		moved, atOnce := false, 0
		for _, g := range groups {
			g.unread = slices.DeleteFunc(g.unread, func(r *record) bool {
				// Without a reader, a FIFO refuses a writer that does not wait.
				fd, err := syscall.Open(r.path, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
				if errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EINTR) {
					return false
				}
				if err != nil {
					t.Fatal(err)
				}
				r.fd = fd
				g.held = append(g.held, r)
				return true
			})
			atOnce += len(g.held)
		}
		peak = max(peak, atOnce)
		for _, g := range groups {
			n := len(g.held)
			if n == 0 || n < min(limit, n+len(g.unread)) {
				continue // none read yet, or a worker of the Map is still on its way
			}
			r := g.held[0]
			g.held = g.held[1:]
			if _, err := syscall.Write(r.fd, r.data); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Close(r.fd); err != nil {
				t.Fatal(err)
			}
			moved = true
		}
		if moved {
			continue
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			if peak != limit {
				t.Errorf("Load read %d records at once, want %d", peak, limit)
			}
			if want := len(agents) * sessions; len(got.Calls) != want || len(got.Entries) != want {
				t.Errorf("Load = %d sessions and %d entries, want %d of each", len(got.Calls), len(got.Entries), want)
			}
			return
		default:
		}
		if time.Since(start) > giveUp {
			t.Fatalf("Load did not end in %v: %d records read at once", giveUp, peak)
		}
		time.Sleep(look)
	}
}

func TestNilLocationDefaults(t *testing.T) {
	t.Parallel()
	entries := loadEntries(t, testStore(t), []string{"fakeagent"}, Attribution{})
	gotGroup, err := Group(entries, Options{By: "day", Sort: "total"})
	if err != nil {
		t.Fatal(err)
	}
	wantGroup, err := Group(entries, Options{By: "day", Sort: "total", Loc: time.Local})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keys(gotGroup.Rows), keys(wantGroup.Rows)) {
		t.Errorf("Group(Loc: nil) = %q, want %q", keys(gotGroup.Rows), keys(wantGroup.Rows))
	}

	now := time.Date(2026, 1, 10, 15, 30, 0, 0, time.UTC)
	for _, s := range []string{"1d", "2026-01-02"} {
		got, err := Since(s, now, nil)
		if err != nil {
			t.Fatalf("Since(%q, nil): %v", s, err)
		}
		want, err := Since(s, now, time.Local)
		if err != nil {
			t.Fatalf("Since(%q, Local): %v", s, err)
		}
		if !got.Equal(want) || got.Location() != time.Local {
			t.Errorf("Since(%q, nil) = %v (%v), want %v (%v)", s, got, got.Location(), want, want.Location())
		}
	}

	at := time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC)
	data := Data{
		Entries: []Entry{{Agent: "fakeagent", Session: sessA, Parent: sessA, Path: "/work/proj-a", PPath: "/work/proj-a", Model: "m", At: at, Tokens: store.Tokens{Output: 1e6}}},
		Calls: []Calls{{
			Session: Entry{Agent: "fakeagent", Session: sessA, Parent: sessA, Path: "/work/proj-a", PPath: "/work/proj-a"},
			Returns: []store.IdleReturn{{At: at, Tokens: 1e6, Model: "m", Hour: true}},
		}},
	}
	prices := func(string, string) (Price, bool) {
		return Price{Rates: Rates{Input: 10, Write5m: 10, Write1h: 10, Read: 1, Output: 10}}, true
	}
	gotIdle := IdleReturns(data, Options{By: "day"}, prices)
	wantIdle := IdleReturns(data, Options{By: "day", Loc: time.Local}, prices)
	if len(gotIdle.Rows) != len(wantIdle.Rows) || len(gotIdle.Rows) == 0 || gotIdle.Rows[0].Key != wantIdle.Rows[0].Key {
		t.Errorf("IdleReturns(Loc: nil) = %+v, want %+v", gotIdle.Rows, wantIdle.Rows)
	}
}
