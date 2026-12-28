package tally

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Workflow is what subagents, idle returns and moves came to.
type Workflow struct {
	Subagents struct {
		USD   float64        `json:"usd"`
		Share float64        `json:"share"`
		Runs  int            `json:"runs"`
		Types map[string]int `json:"types"` // runs by model
	} `json:"subagents"`
	// Idle are the returns to a cold cache.
	Idle struct {
		Returns int      `json:"returns"`
		USD     float64  `json:"usd"`
		Share   float64  `json:"share"` // of the spend of the agents with returns
		P90     float64  `json:"usd_p90"`
		Agents  []string `json:"agents"`
	} `json:"idle"`
	Moves struct {
		Moved   int            `json:"moved"`
		Skipped int            `json:"skipped"`
		Why     map[string]int `json:"why"` // the skips' reasons
	} `json:"moves"`
}

// CacheLife is an agent's gap returns, by the gap's length: the user's
// with no ping in the gap (Gaps), those after pings (Warmed), and the
// pings.
type CacheLife struct {
	Agent  string    `json:"agent"`
	Gaps   []GapSpan `json:"gaps"`
	Warmed []GapSpan `json:"warmed"`
	Pings  Pings     `json:"pings"`
}

// Pings is how many warm pings returned after a gap, and how many of them
// kept the cache.
type Pings struct {
	Returns int `json:"returns"`
	Kept    int `json:"kept"`
}

// GapSpan is the gap returns whose gap is from Above up to Below seconds
// (0: no bound), and how many of them kept the cache.
type GapSpan struct {
	Name    string `json:"name"`
	Above   int64  `json:"above_seconds"`
	Below   int64  `json:"below_seconds"`
	Returns int    `json:"returns"`
	Kept    int    `json:"kept"`
}

// gapBounds are the spans of CacheLife, and their names.
var (
	gapBounds = []time.Duration{store.GapMin, 10 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}
	gapNames  = []string{"5–10m", "10–30m", "30–60m", "1–2h", ">2h"}
)

// KeptShare is the share of the context before that a return read from the
// cache when the cache lived through its gap: agy's returns read 90% or
// more, or under 30% (Dec 2026).
const KeptShare = 0.5

// addSubagent counts a subagent's entry, and its cost when it has a price.
func (w *Workflow) addSubagent(e Entry, c cost, priced bool) {
	if !e.Subagent {
		return
	}
	w.Subagents.Runs++
	if !priced {
		return
	}
	w.Subagents.USD += c.total()
	if w.Subagents.Types == nil {
		w.Subagents.Types = map[string]int{}
	}
	w.Subagents.Types[e.Model]++
}

// idle adds up the returns to a cold cache in the period.
func (d *Dashboard) idle(in DashInput, since time.Time) {
	var each []float64
	agents := map[string]bool{}
	for _, c := range in.Data.Calls {
		if in.Agent != "" && c.Session.Agent != in.Agent {
			continue
		}
		for _, r := range c.Returns {
			if hourOf(r.At).Before(since) {
				continue
			}
			agents[c.Session.Agent] = true
			d.Workflow.Idle.Returns++
			if usd, ok := in.Prices.returned(c.Session.Agent, r); ok {
				d.Workflow.Idle.USD += usd
				each = append(each, usd)
			}
		}
	}
	var spent float64
	for _, a := range d.Spend {
		if agents[a.Agent] {
			spent += a.USD
		}
	}
	d.Workflow.Idle.Agents = slices.AppendSeq([]string{}, maps.Keys(agents))
	slices.Sort(d.Workflow.Idle.Agents)
	d.Workflow.Idle.Share = part(d.Workflow.Idle.USD, spent)
	d.Workflow.Idle.P90 = quantile(each, 0.9)
}

// cacheLife counts each agent's gap returns in the period by their gaps.
func (d *Dashboard) cacheLife(in DashInput, since time.Time) {
	agents := map[string]*CacheLife{}
	for _, c := range in.Data.Calls {
		ag := c.Session.Agent
		if in.Agent != "" && ag != in.Agent {
			continue
		}
		for _, g := range c.Gaps {
			if g.At.Before(since) {
				continue
			}
			l := agents[ag]
			if l == nil {
				l = &CacheLife{Agent: ag, Gaps: gapSpans(), Warmed: gapSpans()}
				agents[ag] = l
			}
			kept := float64(g.CacheRead) >= KeptShare*float64(g.Context)
			if g.Ping {
				l.Pings.Returns++
				if kept {
					l.Pings.Kept++
				}
				continue
			}
			spans := l.Gaps
			if g.Warmed {
				spans = l.Warmed
			}
			i := len(spans) - 1
			for i > 0 && g.Gap < spans[i].Above {
				i--
			}
			spans[i].Returns++
			if kept {
				spans[i].Kept++
			}
		}
	}
	d.CacheLife = []CacheLife{}
	for _, ag := range slices.Sorted(maps.Keys(agents)) {
		d.CacheLife = append(d.CacheLife, *agents[ag])
	}
}

// gapSpans are the spans of gapBounds, with no returns.
func gapSpans() []GapSpan {
	var spans []GapSpan
	for i, above := range gapBounds {
		s := GapSpan{Name: gapNames[i], Above: int64(above.Seconds())}
		if i+1 < len(gapBounds) {
			s.Below = int64(gapBounds[i+1].Seconds())
		}
		spans = append(spans, s)
	}
	return spans
}

// moves counts auto-handoff's moves and skips in the period.
func (d *Dashboard) moves(in DashInput, since time.Time) {
	m := &d.Workflow.Moves
	m.Why = map[string]int{}
	for _, h := range in.Handoffs {
		if h.At.Before(since) || in.Agent != "" && h.Agent != "" && h.Agent != in.Agent {
			continue
		}
		switch h.What {
		case store.HandoffMoved:
			m.Moved++
		case store.HandoffSkipped:
			m.Skipped++
			m.Why[skipReason(h.Why)]++
		}
	}
}

// skipReason is a skip's reason without what differs from skip to skip
// (the context's size, a duration, the limit's share), so that one reason
// counts once.
func skipReason(why string) string {
	why = skipContext.ReplaceAllString(why, "context under $1")
	why = skipShare.ReplaceAllString(why, "")
	return cmp.Or(skipDuration.ReplaceAllString(why, ""), "?")
}

var (
	skipContext  = regexp.MustCompile(`^context \d+ under (\d+)`)
	skipDuration = regexp.MustCompile(` (for|in) [0-9.hms]+$`)
	skipShare    = regexp.MustCompile(` is at [0-9.]+%$`)
)
