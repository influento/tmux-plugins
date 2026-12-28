package tally

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// ContextSlice is the spend of the sessions whose p90 context is in a
// range; Below 0 is the sessions whose contexts are unknown.
type ContextSlice struct {
	Above   int64              `json:"above"`
	Below   int64              `json:"below"` // 0: no bound
	Name    string             `json:"name"`
	USD     float64            `json:"usd"`
	Share   float64            `json:"share"`
	ByAgent map[string]float64 `json:"by_agent"`
}

// SessionSpend is a session with its subagents and runs.
type SessionSpend struct {
	Key   string  `json:"key"`
	Agent string  `json:"agent"`
	USD   float64 `json:"usd"`
	Share float64 `json:"share"` // of its agent's spend
	// Most names the part with most of its dollars, MostShare its share.
	Most      string  `json:"most"`
	MostShare float64 `json:"most_share"`
	P90       *int64  `json:"context_p90"`
}

// HugeContext is the p90 context threshold above which a session is counted
// as huge in block 5 and its act.
const HugeContext int64 = 300_000

const (
	shownSessions   = 30
	unknownSessions = "?"
)

// contextBounds are the ranges of block 5, by p90 context.
var contextBounds = []int64{0, 100_000, 200_000, HugeContext}

// contextSlices sorts the sessions' own spend by their p90 context.
func contextSlices(in DashInput, since time.Time, sessions map[string]*flatSession, all float64) []ContextSlice {
	out := make([]ContextSlice, 0, len(contextBounds)+1)
	for i, above := range contextBounds {
		s := ContextSlice{Above: above, ByAgent: map[string]float64{}}
		if i+1 < len(contextBounds) {
			s.Below = contextBounds[i+1]
			s.Name = fmt.Sprintf("%s–%s", kilo(above), kilo(s.Below))
		} else {
			s.Name = ">" + kilo(above)
		}
		if above == 0 {
			s.Name = "<" + kilo(s.Below)
		}
		out = append(out, s)
	}
	out = append(out, ContextSlice{Above: -1, Name: unknownSessions, ByAgent: map[string]float64{}})
	p90s := map[string]int64{}
	for _, c := range in.Data.Calls {
		if !c.Known {
			continue
		}
		if n, _, p90 := c.context(since); n > 0 {
			p90s[c.Session.Agent+"/"+c.Session.Session] = p90
		}
	}
	for id, s := range sessions {
		i := len(out) - 1
		if p90, ok := p90s[id]; ok {
			i = 0
			for i+1 < len(contextBounds) && p90 > contextBounds[i+1] {
				i++
			}
		}
		out[i].USD += s.usd
		out[i].ByAgent[s.agent] += s.usd
	}
	for i := range out {
		out[i].Share = part(out[i].USD, all)
	}
	return out
}

// HugeSpend is the spend of the sessions whose p90 context is over
// HugeContext: the slices from that bound up, as one.
func HugeSpend(context []ContextSlice) ContextSlice {
	huge := ContextSlice{Above: HugeContext, Name: ">" + kilo(HugeContext), ByAgent: map[string]float64{}}
	for _, c := range context {
		if c.Above < HugeContext {
			continue
		}
		huge.USD += c.USD
		huge.Share += c.Share
		for agent, usd := range c.ByAgent {
			huge.ByAgent[agent] += usd
		}
	}
	return huge
}

func kilo(n int64) string { return fmt.Sprintf("%dk", n/1000) }

// topSessions are the sessions that cost most, with their subagents and
// runs; a share is of its agent's spend.
func topSessions(in DashInput, since time.Time, keep func(string) bool, spend map[string]*AgentSpend) []SessionSpend {
	data := Data{}
	for _, e := range in.Data.Entries {
		if keep(e.Agent) {
			data.Entries = append(data.Entries, e)
		}
	}
	for _, c := range in.Data.Calls {
		if keep(c.Session.Agent) {
			data.Calls = append(data.Calls, c)
		}
	}
	r := Spenders(data, Options{Since: since, Loc: in.Loc}, in.Prices)
	out := []SessionSpend{}
	for _, s := range r.Rows {
		if s.USD == 0 || len(out) == shownSessions {
			continue
		}
		parts := []struct {
			name  string
			share float64
		}{
			{"cache reads", s.Parts.Reads},
			{"cache writes", s.Parts.Writes},
			{"output", s.Parts.Output},
			{"input", s.Parts.Input},
			{"subagents", s.Parts.Subagents},
			{"runs", s.Parts.Runs},
		}
		most := slices.MaxFunc(parts, func(a, b struct {
			name  string
			share float64
		},
		) int {
			return cmp.Compare(a.share, b.share)
		})
		key := repoName(s.Path, in.Home)
		if s.Title != "" {
			key += " · " + s.Title
		}
		var agentUSD float64
		if a := spend[s.Agent]; a != nil {
			agentUSD = a.USD
		}
		out = append(out, SessionSpend{
			Key: key, Agent: s.Agent, USD: s.USD, Share: part(s.USD, agentUSD),
			Most: most.name, MostShare: most.share, P90: s.ContextP90,
		})
	}
	return out
}
