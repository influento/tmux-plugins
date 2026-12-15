package dashboard

import (
	"slices"
	"strings"
	"testing"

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

func text(l line) string {
	var b strings.Builder
	for _, x := range l {
		b.WriteString(x.text)
	}
	return b.String()
}

// cells are a row of the cache lifetime table: its label and each span's
// cell, trimmed.
func cells(l line) []string {
	r := []rune(text(l))
	out := []string{strings.TrimSpace(string(r[:min(len(r), lifeLabel)]))}
	for at := lifeLabel; at < len(r); at += lifeCell {
		out = append(out, strings.TrimSpace(string(r[at:min(len(r), at+lifeCell)])))
	}
	return out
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

// colourOf is the colour of the segment whose text is x.
func colourOf(t *testing.T, l line, x string) string {
	t.Helper()
	for _, sg := range l {
		if strings.TrimSpace(sg.text) == x {
			return sg.fg
		}
	}
	t.Fatalf("no segment %q in %q", x, text(l))
	return ""
}

// Block 6–7 shows each agent's cache lifetime: 5–10m and 10–30m as one
// span, a rate with its counts from 10 returns, the counts and "few"
// under 10, "–" for none, and the rate's colour by its size.
func TestWorkflowCacheLife(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette, Marks: map[string][2]string{"agy": {"✦", "blue"}}}
	d := tally.Dashboard{CacheLife: []tally.CacheLife{{
		Agent:  "agy",
		Gaps:   spans([2]int{6, 5}, [2]int{6, 4}, [2]int{10, 8}, [2]int{20, 9}, [2]int{3, 1}),
		Warmed: spans([2]int{}, [2]int{}, [2]int{}, [2]int{}, [2]int{}),
		Pings:  tally.Pings{Returns: 42, Kept: 40},
	}}}
	body := v.workflow(d, 120).body

	head := row(t, body, "✦ cache lifetime")
	if got, want := cells(head), []string{"✦ cache lifetime", "5–30m", "30–60m", "1–2h", ">2h"}; !slices.Equal(got, want) {
		t.Errorf("header = %q, want %q", got, want)
	}
	gaps := row(t, body, "hit, no ping")
	if got, want := cells(gaps), []string{"hit, no ping", "75% (9/12)", "80% (8/10)", "45% (9/20)", "1/3 · few"}; !slices.Equal(got, want) {
		t.Errorf("no ping = %q, want %q", got, want)
	}
	for x, want := range map[string]string{"75%": "yellow", "80%": "green", "45%": "red"} {
		if got := colourOf(t, gaps, x); got != want {
			t.Errorf("%s in %s, want %s", x, got, want)
		}
	}
	warmed := row(t, body, "hit, after ping")
	if got, want := cells(warmed), []string{"hit, after ping", "–", "–", "–", "–"}; !slices.Equal(got, want) {
		t.Errorf("after ping = %q, want %q", got, want)
	}
	pings := row(t, body, "warm pings:")
	if got, want := strings.TrimSpace(text(pings)), "warm pings: 95% (40/42)"; got != want {
		t.Errorf("pings = %q, want %q", got, want)
	}
	if got := colourOf(t, pings, "95%"); got != "green" {
		t.Errorf("95%% in %s, want green", got)
	}
}

func TestWorkflowCacheLifePings(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette}
	for _, c := range []struct {
		name  string
		pings tally.Pings
		want  string
	}{
		{"none", tally.Pings{}, "warm pings: none yet"},
		{"few", tally.Pings{Returns: 4, Kept: 3}, "warm pings: 3/4 · few"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			none := spans([2]int{}, [2]int{}, [2]int{}, [2]int{}, [2]int{1, 1})
			d := tally.Dashboard{CacheLife: []tally.CacheLife{{Agent: "agy", Gaps: none, Warmed: none, Pings: c.pings}}}
			body := v.workflow(d, 120).body
			if got := strings.TrimSpace(text(row(t, body, "warm pings:"))); got != c.want {
				t.Errorf("pings = %q, want %q", got, c.want)
			}
			if strings.Contains(text(row(t, body, "hit, no ping")), "%") {
				t.Errorf("a few returns show a rate: %q", text(row(t, body, "hit, no ping")))
			}
		})
	}
}

// With no gap returns in the period, block 6–7 has no cache lifetime.
func TestWorkflowNoCacheLife(t *testing.T) {
	t.Parallel()
	v := View{Palette: testPalette}
	for _, d := range []tally.Dashboard{{}, {CacheLife: []tally.CacheLife{}}} {
		body := v.workflow(d, 120).body
		if strings.Contains(dump(body), "cache lifetime") || strings.Contains(dump(body), "warm pings") {
			t.Errorf("cache lifetime shown without returns:\n%s", dump(body))
		}
	}
}
