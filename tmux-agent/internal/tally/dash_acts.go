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

// Act is what a block's numbers call for.
type Act struct {
	Block string `json:"block"`
	Text  string `json:"text"`
}

// The thresholds of the acts' rules.
const (
	paceSlow       = 90.0 // percent projected at the reset
	fiveHourHigh   = 80.0
	repoShare      = 0.40
	repoGrowth     = 0.25
	modelMinUSD    = 10.0
	modelHitBelow  = 0.90
	cacheMinUSD    = 20.0
	missShare      = 0.50
	hugeShare      = 0.50
	idleShare      = 0.10
	subagentShare  = 0.30
	subagentMinUSD = 20.0
	sessionShare   = 0.10
	sessionMinUSD  = 25.0
)

// acts are what the blocks' numbers call for, a line for each rule that
// fires.
func (d *Dashboard) acts(in DashInput) []Act {
	acts := []Act{}
	add := func(block, format string, args ...any) {
		acts = append(acts, Act{Block: block, Text: fmt.Sprintf(format, args...)})
	}
	for _, p := range d.Plans {
		w := p.Week
		switch {
		case w == nil || w.Projected == nil:
		case w.RunsOut != nil:
			text := fmt.Sprintf("%s runs out ~%s, %s early", p.Name, w.RunsOut.In(in.Loc).Format("Mon 15:04"), span(w.Resets.Sub(*w.RunsOut)))
			if to := d.roomFor(p); to != "" {
				who := "its work"
				if len(p.Live) > 0 {
					who = strings.Join(p.Live, ", ")
				}
				text += fmt.Sprintf(": move %s to %s", who, to)
			} else {
				text += ": no other plan has room"
			}
			add("1", "%s", text)
		case *w.Projected >= paceSlow:
			add("1", "%s is on pace for %d%%: slow down", p.Name, int(*w.Projected))
		}
		if f := p.FiveHour; f != nil && f.Used > fiveHourHigh {
			add("1", "%s 5h at %s%%, resets at %s", p.Name, num(f.Used), f.Resets.In(in.Loc).Format("15:04"))
		}
	}
	for _, r := range d.Repos {
		share := part(r.USD, d.USD)
		if share < repoShare {
			continue
		}
		switch {
		case r.Previous == 0:
			add("2", "%s is %d%% of the period, none the period before", r.Repo, Pct(share))
		case r.USD/r.Previous-1 >= repoGrowth:
			add("2", "%s is %d%% of the period, up %d%%", r.Repo, Pct(share), Pct(r.USD/r.Previous-1))
		}
	}
	type main struct {
		agent, model string
		usd          float64
		tokens       store.Tokens
	}
	var mains []*main
	byModel := map[string]*main{}
	for _, m := range d.Models {
		k := m.Agent + "\x00" + m.Model
		if byModel[k] == nil {
			byModel[k] = &main{agent: m.Agent, model: m.Model}
			mains = append(mains, byModel[k])
		}
		byModel[k].usd += m.MainUSD
		byModel[k].tokens = byModel[k].tokens.Plus(m.main)
	}
	for _, m := range mains {
		hit := hitRate(m.tokens.Input, m.tokens.CacheWrite, m.tokens.CacheRead)
		if m.usd >= modelMinUSD && hit != nil && *hit < modelHitBelow {
			add("3", "%s hits %d%%: its calls start cold", strings.TrimPrefix(cmp.Or(m.model, "?"), m.agent+"-"), Pct(*hit))
		}
	}
	for _, r := range d.Repos {
		if r.USD >= cacheMinUSD && part(r.Misses, r.USD) >= missShare {
			add("4", "%s pays %d%% on misses", r.Repo, Pct(part(r.Misses, r.USD)))
		}
	}
	if huge := d.Context[len(contextBounds)-1]; huge.Share >= hugeShare {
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
		add("5", "%s", text)
	}
	if w := d.Workflow.Idle; w.Share >= idleShare {
		var names []string
		for _, a := range w.Agents {
			names = append(names, in.PlanName(a, ""))
		}
		add("6–7", "cold returns are %d%% of %s spend", Pct(w.Share), strings.Join(names, " and ")+"'s")
	}
	for _, r := range d.Repos {
		if r.USD >= subagentMinUSD && part(r.Subagents, r.USD) >= subagentShare {
			add("6–7", "%s's subagents are %d%% of its spend", r.Repo, Pct(part(r.Subagents, r.USD)))
		}
	}
	for _, s := range d.Sessions {
		if s.USD >= sessionMinUSD && s.Share >= sessionShare {
			add("8", "%s is %d%% of %s spend, %s", s.Key, Pct(s.Share), in.PlanName(s.Agent, "")+"'s", Money(s.USD))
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
