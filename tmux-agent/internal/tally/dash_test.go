package tally

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// dashNow is the fixtures' time; their tokens are an hour before.
var dashNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

// dashPrices: a million tokens cost $10 in, written or out, $1 read.
func dashPrices(agent, model string) (Price, bool) {
	if model == "unpriced" {
		return Price{}, false
	}
	return Price{Rates: Rates{Input: 10, Write5m: 10, Write1h: 10, Read: 1, Output: 10}}, true
}

// spent is an entry of a session in /work/<repo>, ago before dashNow.
func spent(agent, session, repo string, ago time.Duration, t store.Tokens) Entry {
	path := "/work/" + repo
	return Entry{
		Agent: agent, Session: session, Parent: session, Path: path, PPath: path,
		Model: agent + "-model", Effort: "high", Type: mainType, At: dashNow.Add(-ago).Truncate(time.Hour), Tokens: t,
	}
}

func in(n float64) store.Tokens  { return store.Tokens{Input: int64(n * 1e6)} }
func out(n float64) store.Tokens { return store.Tokens{Output: int64(n * 1e6)} }

func dashOf(entries []Entry, calls ...Calls) Dashboard {
	return BuildDashboard(DashInput{
		Data: Data{Entries: entries, Calls: calls}, Prices: dashPrices, Now: dashNow, Period: 7 * 24 * time.Hour,
		Loc: time.UTC, Group: func(agent, model string) string { return "" },
		PlanName: func(agent, group string) string { return strings.ToUpper(agent[:1]) + agent[1:] + group },
		Advice:   map[string]string{"claude": "compact earlier"},
	})
}

// actsOf are the texts of a block's acts.
func actsOf(d Dashboard, block string) []string {
	var out []string
	for _, a := range d.Acts {
		if a.Block == block {
			out = append(out, a.Text)
		}
	}
	return out
}

func wantActs(t *testing.T, d Dashboard, block string, want ...string) {
	t.Helper()
	if got := actsOf(d, block); !slices.Equal(got, want) {
		t.Errorf("block %s acts = %q; want %q", block, got, want)
	}
}

// reading is a weekly reading of agent's group, at days into a window
// that resets at resets.
func reading(agent, group string, resets time.Time, days, used float64) store.Reading {
	at := resets.Add(-weekLength).Add(time.Duration(days * 24 * float64(time.Hour)))
	return store.Reading{At: at, Agent: agent, Group: group, SevenDay: &store.Limit{Used: used, Resets: &resets}}
}

// The runway projects each plan's use at its reset from its pace so far,
// once a reading is 12 h into its window, and names where to move work.
func TestDashboardRunway(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	claudeResets := now.Add(-4*24*time.Hour - 12*time.Hour).Add(weekLength)                 // day 4.5 now
	geminiResets := now.Add(-6*24*time.Hour - 7*time.Hour - 12*time.Minute).Add(weekLength) // day 6.3 now
	input := DashInput{
		Readings: []store.Reading{
			reading("claude", "", claudeResets, 4.5, 57),
			reading("agy", "gemini", geminiResets, 6.3, 93),
		},
		Prices: dashPrices, Now: now, Period: 7 * 24 * time.Hour, Loc: time.UTC,
		Live: []Live{
			{Window: "map", Agent: "agy", Model: "neon 4 medium"},
			{Window: "mirror", Agent: "agy", Model: "neon 4 medium"},
			{Window: "proj-a", Agent: "claude", Model: "opus 5.5 high"},
			{Window: "proj-b", Agent: "agy", Model: "opus 5.5 high"},
		},
		Group: func(agent, model string) string {
			switch {
			case agent != "agy":
				return ""
			case strings.Contains(model, "opus"):
				return "3p"
			}
			return "gemini"
		},
		PlanName: func(agent, group string) string {
			return map[string]string{"claude": "Claude", "agy/gemini": "Gemini"}[agent+cond(group != "", "/"+group, "")]
		},
	}
	d := BuildDashboard(input)
	if len(d.Plans) != 2 {
		t.Fatalf("plans = %+v; want Claude and Gemini", d.Plans)
	}
	claude, gemini := d.Plans[0].Week, d.Plans[1].Week
	if claude.Projected == nil || Pct(*claude.Projected/100) != 88 || claude.RunsOut != nil {
		t.Errorf("Claude's week = %+v; want projected 88%%, not out", claude)
	}
	days := 6.3 * 100 / 93
	wantOut := geminiResets.Add(-weekLength).Add(time.Duration(days * 24 * float64(time.Hour)))
	if gemini.RunsOut == nil || gemini.RunsOut.Sub(wantOut).Abs() > time.Second {
		t.Errorf("Gemini runs out at %v; want %v (day 6.77)", gemini.RunsOut, wantOut)
	}
	if got := gemini.RunsOut.Sub(gemini.Start).Hours() / 24; fmt.Sprintf("%.2f", got) != "6.77" {
		t.Errorf("Gemini runs out at day %.2f; want 6.77", got)
	}
	if !slices.Equal(d.Plans[1].Live, []string{"map", "mirror"}) {
		t.Errorf("Gemini's live agents = %q; want map, mirror", d.Plans[1].Live)
	}
	wantActs(t, d, "1", fmt.Sprintf("Gemini runs out ~%s, 5h early: move map, mirror to Claude", wantOut.Format("Mon 15:04")))

	input.Readings = []store.Reading{reading("claude", "", now.Add(-11*time.Hour).Add(weekLength), 11.0/24, 30)}
	d = BuildDashboard(input)
	if w := d.Plans[0].Week; w.Projected != nil || w.RunsOut != nil {
		t.Errorf("a reading 11 h in projects %v, out %v; want nothing", *w.Projected, w.RunsOut)
	}
	wantActs(t, d, "1")

	for _, used := range []float64{99, 100, 105} {
		input.Readings = []store.Reading{reading("claude", "", claudeResets, 4.5, used)}
		d = BuildDashboard(input)
		w := d.Plans[0].Week
		if w.Full == nil || w.Projected != nil || w.RunsOut != nil {
			t.Errorf("used %.0f%%: full=%v projected=%v runs_out=%v; want full set and no projection", used, w.Full, w.Projected, w.RunsOut)
		}
	}
}

func cond[T any](c bool, a, b T) T {
	if c {
		return a
	}
	return b
}

// Each rule of the runway fires at its threshold, and not below it.
func TestDashboardRunwayRules(t *testing.T) {
	t.Parallel()
	resets := dashNow.Add(3 * 24 * time.Hour)
	five := func(used float64) store.Reading {
		r := dashNow.Add(time.Hour)
		return store.Reading{At: dashNow.Add(-time.Minute), Agent: "claude", FiveHour: &store.Limit{Used: used, Resets: &r}, SevenDay: &store.Limit{Used: 1, Resets: &resets}}
	}
	other := reading("agy", "", resets, 3.5, 10)
	otherFive := func(used float64) store.Reading {
		r := other
		at := dashNow.Add(time.Hour)
		r.FiveHour = &store.Limit{Used: used, Resets: &at}
		return r
	}
	lastWeek := reading("agy", "", dashNow.Add(-24*time.Hour), 3.5, 20)
	for _, c := range []struct {
		name     string
		readings []store.Reading
		want     []string
	}{
		{"past 100%", []store.Reading{reading("claude", "", resets, 3.5, 51), other}, []string{"Claude runs out ~Thu 08:42, 3h early: move its work to Agy"}},
		{"already full at 100%", []store.Reading{reading("claude", "", resets, 3.5, 100), other}, []string{"Claude is full, resets Thu 12:00: move its work to Agy"}},
		{"already full over 100%", []store.Reading{reading("claude", "", resets, 3.5, 105)}, []string{"Claude is full, resets Thu 12:00: no other plan has room"}},
		{"already full at 99%", []store.Reading{reading("claude", "", resets, 3.5, 99), other}, []string{"Claude is full, resets Thu 12:00: move its work to Agy"}},
		{"already full before 12 h", []store.Reading{reading("claude", "", resets, 0.25, 100), other}, []string{"Claude is full, resets Thu 12:00: move its work to Agy"}},
		{"at 100%: no room left", []store.Reading{reading("claude", "", resets, 3.5, 50.01), reading("agy", "", resets, 3.5, 50.01)}, []string{
			"Claude runs out ~Thu 11:57, 2m early: no other plan has room", "Agy runs out ~Thu 11:57, 2m early: no other plan has room",
		}},
		{"the other on pace for 90%: no room", []store.Reading{reading("claude", "", resets, 3.5, 51), reading("agy", "", resets, 3.5, 45)}, []string{
			"Claude runs out ~Thu 08:42, 3h early: no other plan has room", "Agy is on pace for 90%: slow down",
		}},
		{"an unused group has room", []store.Reading{reading("claude", "", resets, 3.5, 51), reading("agy", "3p", resets, 3.5, 0)}, []string{
			"Claude runs out ~Thu 08:42, 3h early: move its work to Agy",
		}},
		{"a plan with a reading this week goes before one with none", []store.Reading{reading("claude", "", resets, 3.5, 51), lastWeek, reading("codex", "", resets, 3.5, 10)}, []string{
			"Claude runs out ~Thu 08:42, 3h early: move its work to Codex",
		}},
		{"only a plan with no reading this week", []store.Reading{reading("claude", "", resets, 3.5, 51), lastWeek}, []string{
			"Claude runs out ~Thu 08:42, 3h early: move its work to Agy",
		}},
		{"the other's 5h is full: no room", []store.Reading{reading("claude", "", resets, 3.5, 51), otherFive(99)}, []string{
			"Claude runs out ~Thu 08:42, 3h early: no other plan has room", "Agy 5h at 99%, resets at 13:00",
		}},
		{"the other's 5h is under full", []store.Reading{reading("claude", "", resets, 3.5, 51), otherFive(98.9)}, []string{
			"Claude runs out ~Thu 08:42, 3h early: move its work to Agy", "Agy 5h at 98.9%, resets at 13:00",
		}},
		{"on pace for 100%", []store.Reading{reading("claude", "", resets, 3.5, 50)}, []string{"Claude is on pace for 100%: slow down"}},
		{"on pace for 90%", []store.Reading{reading("claude", "", resets, 3.5, 45)}, []string{"Claude is on pace for 90%: slow down"}},
		{"under 90%", []store.Reading{reading("claude", "", resets, 3.5, 44.9)}, nil},
		{"12 h in", []store.Reading{reading("claude", "", resets, 0.5, 6.5)}, []string{"Claude is on pace for 91%: slow down"}},
		{"5h over 80%", []store.Reading{five(80.5)}, []string{"Claude 5h at 80.5%, resets at 13:00"}},
		{"5h at 80%", []store.Reading{five(80)}, nil},
	} {
		d := BuildDashboard(DashInput{
			Readings: c.readings, Prices: dashPrices, Now: dashNow, Period: 7 * 24 * time.Hour, Loc: time.UTC,
			Group: func(string, string) string { return "" }, PlanName: func(a, g string) string { return strings.ToUpper(a[:1]) + a[1:] },
		})
		if got := actsOf(d, "1"); !slices.Equal(got, c.want) {
			t.Errorf("%s: acts = %q; want %q", c.name, got, c.want)
		}
	}
}

// Each rule of blocks 2 to 8 fires at its threshold, and not below it.
func TestDashboardRules(t *testing.T) {
	t.Parallel()
	week := 7 * 24 * time.Hour
	sub := func(e Entry) Entry { e.Subagent, e.Type = true, "Explore"; return e }
	ctx := func(session string, context int64) Calls {
		return Calls{
			Session: Entry{Agent: "claude", Session: session, Parent: session}, Known: true,
			Contexts: map[time.Time][]int64{dashNow.Add(-time.Hour).Truncate(time.Hour): {context}},
		}
	}
	idle := func(session string, tokens float64) Calls {
		return Calls{
			Session: Entry{Agent: "claude", Session: session, Parent: session}, Known: true,
			Returns: []store.IdleReturn{{At: dashNow.Add(-time.Hour), Tokens: int64(tokens * 1e6), Model: "claude-model", Hour: true}},
		}
	}
	repoCase := func(now, before float64) []Entry {
		return []Entry{
			spent("claude", "s1", "proj-a", time.Hour, out(now)), spent("claude", "s2", "proj-b", time.Hour, out(10-now)),
			spent("claude", "s0", "proj-a", week+time.Hour, out(before)), spent("claude", "s3", "proj-b", week+time.Hour, out(10)),
		}
	}
	modelCase := func(input, read float64) []Entry {
		return []Entry{spent("claude", "s1", "proj-a", time.Hour, store.Tokens{Input: int64(input * 1e6), CacheRead: int64(read * 1e6)})}
	}
	missCase := func(input, output float64) []Entry {
		return []Entry{spent("claude", "s1", "proj-a", time.Hour, store.Tokens{Input: int64(input * 1e6), Output: int64(output * 1e6)})}
	}
	for _, c := range []struct {
		name, block string
		d           Dashboard
		want        []string
	}{
		{"repo 40%, up 25%", "2", dashOf(repoCase(4, 3.2)), []string{"proj-a is 40% of the period, up 25%"}},
		{"repo up under 25%", "2", dashOf(repoCase(4, 3.21)), nil},
		{"repo under 40%", "2", dashOf(repoCase(3.99, 1)), nil},
		{"repo new", "2", dashOf(repoCase(5, 0)), []string{"proj-a is 50% of the period, none the period before"}},
		{"model $10 hits 89.99%", "3", dashOf(modelCase(1, 8.99)), []string{"model hits 89%: its calls start cold"}},
		{"model $10 hits 0%", "3", dashOf(modelCase(1, 0)), []string{"model hits 0%: its calls start cold"}},
		{"model hits 90%", "3", dashOf(modelCase(1, 9)), nil},
		{"model under $10", "3", dashOf(modelCase(0.999, 0)), nil},
		{"model's subagents", "3", dashOf([]Entry{sub(spent("claude", "s1", "proj-a", time.Hour, in(2)))}), nil},
		{"repo $20, all misses", "4", dashOf(missCase(2, 0)), []string{"proj-a pays 100% on misses"}},
		{"repo under $20", "4", dashOf(missCase(1.999, 0)), nil},
		{"repo misses 50%", "4", dashOf(missCase(1, 1)), []string{"proj-a pays 50% on misses"}},
		{"repo misses under 50%", "4", dashOf(missCase(1, 1.001)), nil},
		{"over 300k is 50%", "5", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(5)), spent("claude", "s2", "proj-b", time.Hour, out(5))},
			ctx("s1", 300_001), ctx("s2", 100_000)), []string{"50% of spend is in sessions whose p90 context is over 300k; Claude: compact earlier"}},
		{"over 300k under 50%", "5", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(5)), spent("claude", "s2", "proj-b", time.Hour, out(5.001))},
			ctx("s1", 300_001), ctx("s2", 100_000)), nil},
		{"at 300k", "5", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(5))}, ctx("s1", 300_000)), nil},
		{"cold returns 10%", "6–7", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(10))}, idle("s1", 1)), []string{"cold returns are 10% of Claude's spend"}},
		{"cold returns under 10%", "6–7", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(10))}, idle("s1", 0.999)), nil},
		{
			"subagents 30%", "6–7", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(7)), sub(spent("claude", "s1", "proj-a", time.Hour, out(3)))}),
			[]string{"proj-a's subagents are 30% of its spend"},
		},
		{
			"subagents at $20", "6–7", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(1.4)), sub(spent("claude", "s1", "proj-a", time.Hour, out(0.6)))}),
			[]string{"proj-a's subagents are 30% of its spend"},
		},
		{"subagents under $20", "6–7", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(1.39)), sub(spent("claude", "s1", "proj-a", time.Hour, out(0.6)))}), nil},
		{"subagents under 30%", "6–7", dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(7.001)), sub(spent("claude", "s1", "proj-a", time.Hour, out(3)))}), nil},
		{
			"session $25, 10%", "8", dashOf([]Entry{spent("claude", "s1", "proj-s", time.Hour, out(2.5)), spent("claude", "s2", "proj-t", time.Hour, out(22.5))}),
			[]string{"proj-t is 90% of Claude's spend, $225", "proj-s is 10% of Claude's spend, $25"},
		},
		{
			"session under $25", "8", dashOf([]Entry{spent("claude", "s1", "proj-s", time.Hour, out(2.499)), spent("claude", "s2", "proj-t", time.Hour, out(22.5))}),
			[]string{"proj-t is 90% of Claude's spend, $225"},
		},
		{
			"session under 10%", "8", dashOf([]Entry{spent("claude", "s1", "proj-s", time.Hour, out(2.5)), spent("claude", "s2", "proj-t", time.Hour, out(22.8))}),
			[]string{"proj-t is 90% of Claude's spend, $228"},
		},
		{
			"of its own agent", "8", dashOf([]Entry{spent("claude", "s1", "proj-s", time.Hour, out(2.5)), spent("agy", "s2", "proj-t", time.Hour, out(100))}),
			[]string{"proj-t is 100% of Agy's spend, $1,000", "proj-s is 100% of Claude's spend, $25"},
		},
	} {
		if got := actsOf(c.d, c.block); !slices.Equal(got, c.want) {
			t.Errorf("%s: block %s acts = %q; want %q", c.name, c.block, got, c.want)
		}
	}
}

// The acts come in the blocks' order, and a block's in its rules' order.
func TestDashboardActsOrder(t *testing.T) {
	t.Parallel()
	sub := spent("claude", "s1", "proj-a", time.Hour, out(3))
	sub.Subagent, sub.Type = true, "Explore"
	d := dashOf([]Entry{spent("claude", "s1", "proj-a", time.Hour, out(7)), sub}, Calls{
		Session: Entry{Agent: "claude", Session: "s1", Parent: "s1"}, Known: true,
		Returns: []store.IdleReturn{{At: dashNow.Add(-time.Hour), Tokens: 1e6, Model: "claude-model", Hour: true}},
	})
	want := []Act{
		{"2", "proj-a is 100% of the period, none the period before"},
		{"6–7", "cold returns are 10% of Claude's spend"},
		{"6–7", "proj-a's subagents are 30% of its spend"},
		{"8", "proj-a is 100% of Claude's spend, $100"},
	}
	if !slices.Equal(d.Acts, want) {
		t.Errorf("acts = %q; want %q", d.Acts, want)
	}
}

// The period's entries add up by agent, repository, model and day. An
// entry without a price counts only its tokens, one of the period before
// only for its repository's spend then, and an older one for nothing.
func TestDashboardSpend(t *testing.T) {
	t.Parallel()
	week := 7 * 24 * time.Hour
	sub := spent("claude", "s1", "proj-a", time.Hour, out(0.4))
	sub.Subagent, sub.Type = true, "Explore"
	unpriced := spent("claude", "s4", "proj-a", time.Hour, in(2))
	unpriced.Model = "unpriced"
	d := dashOf([]Entry{
		spent("claude", "s1", "proj-a", time.Hour, in(1)), // $10, a miss
		sub, // $4
		spent("claude", "s2", "proj-b", 25*time.Hour, store.Tokens{CacheRead: 1e6}), // $1, the day before
		spent("agy", "s3", "proj-a", time.Hour, out(2.5)),                           // $25
		unpriced,
		spent("claude", "s0", "proj-a", week+time.Hour, out(1)),
		spent("claude", "s9", "proj-a", 2*week+time.Hour, out(9)),
	})
	wantJSON := func(name string, got any, want string) {
		t.Helper()
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != want {
			t.Errorf("%s = %s; want %s", name, b, want)
		}
	}
	if d.USD != 40 || d.Unpriced != 2_000_000 {
		t.Errorf("spend $%v, %d tokens unpriced; want $40, 2000000", d.USD, d.Unpriced)
	}
	wantJSON("agents", d.Spend, `[{"agent":"agy","usd":25,"unpriced_tokens":0},{"agent":"claude","usd":15,"unpriced_tokens":2000000}]`)
	wantJSON("repos", d.Repos, `[{"repo":"proj-a","usd":39,"by_agent":{"agy":25,"claude":14},"previous_usd":10,"misses_usd":10,"cache_hit":0,"subagents_usd":4},`+
		`{"repo":"proj-b","usd":1,"by_agent":{"claude":1},"previous_usd":0,"misses_usd":0,"cache_hit":1,"subagents_usd":0}]`)
	wantJSON("models", d.Models, `[{"agent":"agy","model":"agy-model","effort":"high","usd":25,"share":0.625,"main_usd":25,"main_cache_hit":null,"subagent_runs":0},`+
		`{"agent":"claude","model":"claude-model","effort":"high","usd":15,"share":0.375,"main_usd":11,"main_cache_hit":0.5,"subagent_runs":1},`+
		`{"agent":"claude","model":"unpriced","effort":"high","usd":0,"share":0,"main_usd":0,"main_cache_hit":0,"subagent_runs":0}]`)
	wantJSON("cache", d.Cache, `{"cache_hit":0.25,"misses_usd":10,"misses_share":0.25}`)
	wantJSON("subagents", d.Workflow.Subagents, `{"usd":4,"share":0.1,"runs":1,"types":{"claude-model":1}}`)
	if len(d.Days) != 8 {
		t.Fatalf("%d days; want 8, from the 7th to the 14th", len(d.Days))
	}
	wantJSON("the first day", d.Days[0], `{"start":"2026-12-07T00:00:00Z","usd":{}}`)
	wantJSON("the last two days", d.Days[6:], `[{"start":"2026-12-13T00:00:00Z","usd":{"claude":1}},{"start":"2026-12-14T00:00:00Z","usd":{"agy":25,"claude":14}}]`)
}

// An unused group of limits shows no plan, and a skip's reasons count
// once however their sizes and durations differ.
func TestDashboardUnusedAndSkips(t *testing.T) {
	t.Parallel()
	resets := dashNow.Add(3 * 24 * time.Hour)
	at := func(ago time.Duration, why string) store.Handoff {
		return store.Handoff{At: dashNow.Add(-ago), What: store.HandoffSkipped, Agent: "claude", Why: why}
	}
	d := BuildDashboard(DashInput{
		Readings: []store.Reading{reading("claude", "", resets, 3.5, 20), reading("agy", "3p", resets, 3.5, 0)},
		Handoffs: []store.Handoff{
			at(time.Hour, "context 102185 under 120000 tokens"), at(2*time.Hour, "context 63429 under 120000 tokens"),
			at(3*time.Hour, "kept warm for 2h3m1s"), at(4*time.Hour, "not taken back in 5m0s"),
		},
		Prices: dashPrices, Now: dashNow, Period: 7 * 24 * time.Hour, Loc: time.UTC,
		Group: func(string, string) string { return "" }, PlanName: func(a, g string) string { return strings.ToUpper(a[:1]) + a[1:] },
	})
	if len(d.Plans) != 1 || d.Plans[0].Agent != "claude" {
		t.Errorf("plans %+v; want Claude's alone", d.Plans)
	}
	want := map[string]int{"context under 120000 tokens": 2, "kept warm": 1, "not taken back": 1}
	if !maps.Equal(d.Workflow.Moves.Why, want) {
		t.Errorf("skips' reasons %v; want %v", d.Workflow.Moves.Why, want)
	}
}

func TestDashboardNilDefaults(t *testing.T) {
	t.Parallel()
	resets := dashNow.Add(3 * 24 * time.Hour)
	fiveResets := dashNow.Add(time.Hour)
	r1 := reading("claude", "", resets, 3.5, 51)
	r1.FiveHour = &store.Limit{Used: 85, Resets: &fiveResets}
	r2 := reading("agy", "gemini", resets, 3.5, 20)
	entry := spent("claude", "s1", "proj-a", time.Hour, out(10))
	calls := Calls{
		Session:  Entry{Agent: "claude", Session: "s1", Parent: "s1"},
		Known:    true,
		Contexts: map[time.Time][]int64{dashNow.Add(-time.Hour).Truncate(time.Hour): {HugeContext + 1}},
		Returns:  []store.IdleReturn{{At: dashNow.Add(-time.Hour), Tokens: 2e6, Model: "claude-model", Hour: true}},
	}
	in := DashInput{
		Data:     Data{Entries: []Entry{entry}, Calls: []Calls{calls}},
		Readings: []store.Reading{r1, r2},
		Prices:   dashPrices,
		Now:      dashNow,
		Period:   7 * 24 * time.Hour,
		Live:     []Live{{Window: "proj-a", Agent: "claude", Model: "claude-model"}},
		Advice:   map[string]string{"claude": "compact earlier"},
	}
	d := BuildDashboard(in)
	if len(d.Days) == 0 || d.Days[0].Start.Location() != time.Local {
		t.Errorf("days[0].Start = %v; want time.Local", d.Days[0].Start)
	}
	if len(d.Plans) != 2 || d.Plans[0].Name != "claude" || d.Plans[1].Name != "agy/gemini" {
		t.Errorf("plan names = %+v; want claude and agy/gemini", d.Plans)
	}
	if !slices.Equal(d.Plans[0].Live, []string{"proj-a"}) {
		t.Errorf("claude live = %q; want [proj-a]", d.Plans[0].Live)
	}
	if len(actsOf(d, "1")) != 2 {
		t.Errorf("block 1 acts = %q; want 2 acts", actsOf(d, "1"))
	}

	in.Period = 24 * time.Hour
	hourly := BuildDashboard(in)
	if len(hourly.Days) == 0 || hourly.Days[0].Start.Location() != time.Local {
		t.Errorf("hourly days[0].Start = %v; want time.Local", hourly.Days[0].Start)
	}
}

// A dashboard with nothing to show gives --json's readers each list as [],
// never null.
func TestDashboardEmptyLists(t *testing.T) {
	t.Parallel()
	d := dashOf(nil)
	var b strings.Builder
	if err := d.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Spend, Plans, Repos, Models, Sessions, Acts json.RawMessage
		CacheLife                                   json.RawMessage `json:"cache_life"`
		Workflow                                    struct {
			Idle struct{ Agents json.RawMessage }
		}
	}
	if err := json.Unmarshal([]byte(b.String()), &got); err != nil {
		t.Fatalf("%v: %s", err, b.String())
	}
	for name, list := range map[string]json.RawMessage{
		"spend": got.Spend, "plans": got.Plans, "repos": got.Repos, "models": got.Models,
		"cache_life": got.CacheLife, "sessions": got.Sessions, "acts": got.Acts,
		"workflow.idle.agents": got.Workflow.Idle.Agents,
	} {
		if string(list) != "[]" {
			t.Errorf("%s = %s; want []", name, list)
		}
	}
}

// Block 5's act counts the slices from HugeContext up, wherever they are
// in the list, and a list without one gives no act.
func TestContextActsPickHugeByBound(t *testing.T) {
	t.Parallel()
	in := DashInput{
		Advice:   map[string]string{"claude": "compact earlier"},
		PlanName: func(agent, _ string) string { return agent },
	}
	tests := []struct {
		name    string
		context []ContextSlice
		want    []string
	}{
		{name: "no slices"},
		{name: "no huge slice", context: []ContextSlice{{Above: 0, Below: 100_000, Share: 1, ByAgent: map[string]float64{"claude": 100}}}},
		{
			name: "a bound below the huge one at the old index",
			context: []ContextSlice{
				{Above: 0, Below: 50_000, Share: 0.05},
				{Above: 50_000, Below: 100_000, Share: 0.05},
				{Above: 100_000, Below: 200_000, Share: 0.10},
				{Above: 200_000, Below: HugeContext, Share: 0.20, ByAgent: map[string]float64{"agy": 20}},
				{Above: HugeContext, Share: 0.60, ByAgent: map[string]float64{"claude": 60}},
				{Above: -1, Name: unknownSessions},
			},
			want: []string{"60% of spend is in sessions whose p90 context is over 300k; claude: compact earlier"},
		},
		{
			name: "a bound above the huge one",
			context: []ContextSlice{
				{Above: 0, Below: HugeContext, Share: 0.40},
				{Above: HugeContext, Below: 500_000, Share: 0.25, ByAgent: map[string]float64{"claude": 25}},
				{Above: 500_000, Share: 0.35, ByAgent: map[string]float64{"claude": 35}},
				{Above: -1, Name: unknownSessions},
			},
			want: []string{"60% of spend is in sessions whose p90 context is over 300k; claude: compact earlier"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := Dashboard{Context: tt.context}
			if got := d.contextActs(in); !slices.Equal(got, tt.want) {
				t.Errorf("contextActs = %q; want %q", got, tt.want)
			}
		})
	}
}

// Filtering by Agent narrows spend, context, idle returns, cache life,
// handoffs (keeping agent-less records), sessions and shown plans to that
// agent, while runway acts still see other agents' plans with room and the
// caller's input slices stay untouched.
func TestDashboardAgentFilter(t *testing.T) {
	t.Parallel()
	resets := dashNow.Add(3 * 24 * time.Hour)
	at := dashNow.Add(-time.Hour)
	hour := at.Truncate(time.Hour)
	input := DashInput{
		Data: Data{
			Entries: []Entry{
				spent("claude", "s1", "proj-a", time.Hour, out(10)),
				spent("agy", "s2", "proj-b", time.Hour, out(20)),
			},
			Calls: []Calls{
				{
					Session:  Entry{Agent: "claude", Session: "s1", Parent: "s1"},
					Known:    true,
					Contexts: map[time.Time][]int64{hour: {150_000}},
					Returns:  []store.IdleReturn{{At: at, Tokens: 1e6, Model: "claude-model", Hour: true}},
					Gaps:     []store.GapReturn{{At: at, Gap: 600, Context: 1000, CacheRead: 900}},
				},
				{
					Session:  Entry{Agent: "agy", Session: "s2", Parent: "s2"},
					Known:    true,
					Contexts: map[time.Time][]int64{hour: {HugeContext + 1}},
					Returns:  []store.IdleReturn{{At: at, Tokens: 5e6, Model: "agy-model", Hour: true}},
					Gaps:     []store.GapReturn{{At: at, Gap: 600, Context: 1000, CacheRead: 900}},
				},
			},
		},
		Readings: []store.Reading{
			reading("claude", "", resets, 3.5, 51),
			reading("agy", "", resets, 3.5, 10),
		},
		Handoffs: []store.Handoff{
			{At: at, What: store.HandoffMoved, Agent: "claude"},
			{At: at, What: store.HandoffMoved, Agent: "agy"},
			{At: at, What: store.HandoffSkipped, Agent: "", Why: "kept warm for 1m"},
		},
		Prices: dashPrices, Now: dashNow, Period: 7 * 24 * time.Hour, Agent: "claude", Loc: time.UTC,
		PlanName: func(a, _ string) string { return strings.ToUpper(a[:1]) + a[1:] },
	}
	d := BuildDashboard(input)

	if d.USD != 100 || len(d.Spend) != 1 || d.Spend[0].Agent != "claude" {
		t.Errorf("spend = $%v %+v; want $100 claude only", d.USD, d.Spend)
	}
	if len(d.Sessions) != 1 || d.Sessions[0].Agent != "claude" {
		t.Errorf("sessions = %+v; want claude only", d.Sessions)
	}
	if !slices.Equal(d.Workflow.Idle.Agents, []string{"claude"}) || d.Workflow.Idle.Returns != 1 {
		t.Errorf("idle = %+v; want 1 claude return", d.Workflow.Idle)
	}
	if len(d.CacheLife) != 1 || d.CacheLife[0].Agent != "claude" {
		t.Errorf("cacheLife = %+v; want claude only", d.CacheLife)
	}
	if d.Workflow.Moves.Moved != 1 || d.Workflow.Moves.Skipped != 1 {
		t.Errorf("moves = %+v; want 1 moved (claude) and 1 skipped (agent-less)", d.Workflow.Moves)
	}
	if len(d.Plans) != 1 || d.Plans[0].Agent != "claude" {
		t.Errorf("plans = %+v; want claude only", d.Plans)
	}
	wantActs(t, d, BlockRunway, "Claude runs out ~Thu 08:42, 3h early: move its work to Agy")
	if len(input.Data.Entries) != 2 || len(input.Data.Calls) != 2 || len(input.Handoffs) != 3 {
		t.Errorf("caller input mutated: entries=%d calls=%d handoffs=%d", len(input.Data.Entries), len(input.Data.Calls), len(input.Handoffs))
	}
}
