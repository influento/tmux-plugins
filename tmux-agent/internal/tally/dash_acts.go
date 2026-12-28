package tally

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The dashboard's blocks, each by the number its frame shows: an Act's
// Block is one of them.
const (
	BlockRunway   = "1"
	BlockSpend    = "2"
	BlockModels   = "3"
	BlockCache    = "4"
	BlockContext  = "5"
	BlockWorkflow = "6–7"
	BlockSessions = "8"
)

// Act is what a block's numbers call for.
type Act struct {
	Block string `json:"block"`
	Text  string `json:"text"`
}

// acts are what the blocks' numbers call for, a line for each rule that
// fires, in the blocks' order.
func (d *Dashboard) acts(in DashInput) []Act {
	acts := []Act{}
	for _, b := range []struct {
		block string
		texts []string
	}{
		{BlockRunway, d.runwayActs(in)},
		{BlockSpend, d.repoActs()},
		{BlockModels, d.modelActs()},
		{BlockCache, d.missActs()},
		{BlockContext, d.contextActs(in)},
		{BlockWorkflow, d.workflowActs(in)},
		{BlockSessions, d.sessionActs(in)},
	} {
		for _, text := range b.texts {
			acts = append(acts, Act{Block: b.block, Text: text})
		}
	}
	return acts
}

const (
	paceSlow     = 90.0 // percent projected at the reset
	fiveHourHigh = 80.0
)

// runwayActs are block 1's: a plan that runs out before its reset, or is
// on pace to come near it, and a 5-hour limit that is nearly used.
func (d *Dashboard) runwayActs(in DashInput) []string {
	var acts []string
	moveAdvice := func(p Plan) string {
		if to := d.roomFor(p); to != "" {
			who := "its work"
			if len(p.Live) > 0 {
				who = strings.Join(p.Live, ", ")
			}
			return fmt.Sprintf(": move %s to %s", who, to)
		}
		return ": no other plan has room"
	}
	for _, p := range d.Plans {
		w := p.Week
		switch {
		case w == nil:
		case w.Full != nil:
			acts = append(acts, fmt.Sprintf("%s is full, resets %s%s", p.Name, w.Resets.In(in.Loc).Format("Mon 15:04"), moveAdvice(p)))
		case w.Projected == nil:
		case w.RunsOut != nil:
			acts = append(acts, fmt.Sprintf("%s runs out ~%s, %s early%s", p.Name, w.RunsOut.In(in.Loc).Format("Mon 15:04"), span(w.Resets.Sub(*w.RunsOut)), moveAdvice(p)))
		case *w.Projected >= paceSlow:
			acts = append(acts, fmt.Sprintf("%s is on pace for %d%%: slow down", p.Name, int(*w.Projected)))
		}
		if f := p.FiveHour; f != nil && f.Used > fiveHourHigh {
			acts = append(acts, fmt.Sprintf("%s 5h at %s%%, resets at %s", p.Name, num(f.Used), f.Resets.In(in.Loc).Format("15:04")))
		}
	}
	return acts
}

const (
	repoShare  = 0.40
	repoGrowth = 0.25
)

// repoActs are block 2's: a repository with a large share of the spend
// that grew since the period before.
func (d *Dashboard) repoActs() []string {
	var acts []string
	for _, r := range d.Repos {
		share := part(r.USD, d.USD)
		if share < repoShare {
			continue
		}
		switch {
		case r.Previous == 0:
			acts = append(acts, fmt.Sprintf("%s is %d%% of the period, none the period before", r.Repo, Pct(share)))
		case r.USD/r.Previous-1 >= repoGrowth:
			acts = append(acts, fmt.Sprintf("%s is %d%% of the period, up %d%%", r.Repo, Pct(share), Pct(r.USD/r.Previous-1)))
		}
	}
	return acts
}

const (
	modelMinUSD   = 10.0
	modelHitBelow = 0.90
)

// modelActs are block 3's: a model whose main agents' calls, at all its
// efforts together, hit the cache too seldom.
func (d *Dashboard) modelActs() []string {
	type mainCalls struct {
		agent, model string
		usd          float64
		tokens       store.Tokens
	}
	var models []*mainCalls
	byModel := map[string]*mainCalls{}
	for _, m := range d.Models {
		k := m.Agent + "\x00" + m.Model
		if byModel[k] == nil {
			byModel[k] = &mainCalls{agent: m.Agent, model: m.Model}
			models = append(models, byModel[k])
		}
		byModel[k].usd += m.MainUSD
		byModel[k].tokens = byModel[k].tokens.Plus(m.main)
	}
	var acts []string
	for _, m := range models {
		hit := hitRate(m.tokens.Input, m.tokens.CacheWrite, m.tokens.CacheRead)
		if m.usd >= modelMinUSD && hit != nil && *hit < modelHitBelow {
			acts = append(acts, fmt.Sprintf("%s hits %d%%: its calls start cold", strings.TrimPrefix(cmp.Or(m.model, "?"), m.agent+"-"), Pct(*hit)))
		}
	}
	return acts
}

const (
	cacheMinUSD = 20.0
	missShare   = 0.50
)

// missActs are block 4's: a repository that pays much of its spend on
// cache misses.
func (d *Dashboard) missActs() []string {
	var acts []string
	for _, r := range d.Repos {
		if r.USD >= cacheMinUSD && part(r.Misses, r.USD) >= missShare {
			acts = append(acts, fmt.Sprintf("%s pays %d%% on misses", r.Repo, Pct(part(r.Misses, r.USD))))
		}
	}
	return acts
}

const hugeShare = 0.50

// contextActs are block 5's: much of the spend in sessions with a huge
// context, with each of their agents' advice.
func (d *Dashboard) contextActs(in DashInput) []string {
	huge := d.Context[len(contextBounds)-1]
	if huge.Share < hugeShare {
		return nil
	}
	var advice []string
	for _, a := range slices.Sorted(maps.Keys(huge.ByAgent)) {
		if huge.ByAgent[a] > 0 && in.Advice[a] != "" {
			advice = append(advice, in.PlanName(a, "")+": "+in.Advice[a])
		}
	}
	text := fmt.Sprintf("%d%% of spend is in sessions whose p90 context is over %s", Pct(huge.Share), kilo(HugeContext))
	if len(advice) > 0 {
		text += "; " + strings.Join(advice, "; ")
	}
	return []string{text}
}

const (
	idleShare      = 0.10
	subagentShare  = 0.30
	subagentMinUSD = 20.0
)

// workflowActs are block 6–7's: cold returns that cost much of their
// agents' spend, then each repository whose subagents cost much of its.
func (d *Dashboard) workflowActs(in DashInput) []string {
	var acts []string
	if w := d.Workflow.Idle; w.Share >= idleShare {
		var names []string
		for _, a := range w.Agents {
			names = append(names, in.PlanName(a, ""))
		}
		acts = append(acts, fmt.Sprintf("cold returns are %d%% of %s spend", Pct(w.Share), strings.Join(names, " and ")+"'s"))
	}
	for _, r := range d.Repos {
		if r.USD >= subagentMinUSD && part(r.Subagents, r.USD) >= subagentShare {
			acts = append(acts, fmt.Sprintf("%s's subagents are %d%% of its spend", r.Repo, Pct(part(r.Subagents, r.USD))))
		}
	}
	return acts
}

const (
	sessionShare  = 0.10
	sessionMinUSD = 25.0
)

// sessionActs are block 8's: a session that is a large share of its
// agent's spend.
func (d *Dashboard) sessionActs(in DashInput) []string {
	var acts []string
	for _, s := range d.Sessions {
		if s.USD >= sessionMinUSD && s.Share >= sessionShare {
			acts = append(acts, fmt.Sprintf("%s is %d%% of %s spend, %s", s.Key, Pct(s.Share), in.PlanName(s.Agent, "")+"'s", Money(s.USD)))
		}
	}
	return acts
}

// num shows a percent without a needless decimal.
func num(x float64) string {
	if x == math.Trunc(x) {
		return fmt.Sprintf("%.0f", x)
	}
	return fmt.Sprintf("%.1f", x)
}

// span shows a time span in days and hours, hours, or minutes under an
// hour.
func span(d time.Duration) string {
	h := int(d.Round(time.Hour) / time.Hour)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Round(time.Minute)/time.Minute))
	case h >= 24:
		return fmt.Sprintf("%dd%dh", h/24, h%24)
	}
	return fmt.Sprintf("%dh", h)
}
