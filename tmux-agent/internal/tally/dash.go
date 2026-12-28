package tally

import (
	"fmt"
	"io"
	"math"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The dashboard (`tmux-agent dashboard`) shows where the agents' spend
// goes and when each plan runs out, and ends each block with the act its
// numbers call for, when a rule of the block fires.

// DashInput is what the dashboard is made of.
type DashInput struct {
	Data     Data
	Readings []store.Reading
	Handoffs []store.Handoff
	Prices   Prices
	Now      time.Time
	// Period is how far back the spend counts (24h, 7d, 30d); the period
	// before it, of the same length, is what growth is against.
	Period time.Duration
	// Agent keeps one agent's spend and plans; all for "".
	Agent string
	Loc   *time.Location
	Home  string
	// Live are the agents that run now.
	Live []Live
	// Group names the set of limits an agent's model uses (store.Reading's
	// Group), PlanName a set of limits.
	Group    func(agent, model string) string
	PlanName func(agent, group string) string
	// Advice is what an agent's sessions with huge contexts should do.
	Advice map[string]string
}

// Live is an agent that runs now: its window, agent and model.
type Live struct {
	Window, Agent, Model string
}

// Dashboard is every number the dashboard shows, and its acts.
type Dashboard struct {
	At     time.Time `json:"at"`
	Since  time.Time `json:"since"`
	Period string    `json:"period"`
	Agent  string    `json:"agent,omitempty"`
	// Spend is each agent's at list price; Unpriced its tokens without one.
	Spend    []AgentSpend `json:"spend"`
	USD      float64      `json:"usd"`
	Unpriced int64        `json:"unpriced_tokens"`
	Plans    []Plan       `json:"plans"`
	// Days are the spend by day (by hour for a period of a day).
	Days     []Slot         `json:"days"`
	Repos    []RepoSpend    `json:"repos"`
	Models   []ModelSpend   `json:"models"`
	Cache    CacheSpend     `json:"cache"`
	Context  []ContextSlice `json:"context"`
	Workflow Workflow       `json:"workflow"`
	// CacheLife is, for each agent with gap returns in the period, how
	// often its cache lived through a gap, by the gap's length.
	CacheLife []CacheLife    `json:"cache_life"`
	Sessions  []SessionSpend `json:"sessions"`
	Acts      []Act          `json:"acts"`

	all []Plan // every agent's plans, where work can move to
}

// BuildDashboard adds up what the dashboard shows.
func BuildDashboard(in DashInput) Dashboard {
	if in.Loc == nil {
		in.Loc = time.Local
	}
	if in.Group == nil {
		in.Group = func(string, string) string { return "" }
	}
	if in.PlanName == nil {
		in.PlanName = func(agent, group string) string {
			if group != "" {
				return agent + "/" + group
			}
			return agent
		}
	}
	since := in.Now.Add(-in.Period).Truncate(time.Hour)
	d := Dashboard{At: in.Now, Since: since, Period: periodName(in.Period), Agent: in.Agent}
	in = in.forAgent()

	sums := d.spend(in, since)
	d.Context = contextSlices(in, since, sums.sessions, sums.usd)
	d.idle(in, since)
	d.cacheLife(in, since)
	d.moves(in, since)
	d.Sessions = topSessions(in, since, sums.agents)
	d.all = plans(in)
	d.Plans = []Plan{}
	for _, p := range d.all {
		if (in.Agent == "" || p.Agent == in.Agent) && p.used() {
			d.Plans = append(d.Plans, p)
		}
	}
	d.Acts = d.acts(in)
	return d
}

// forAgent returns in with its entries, calls and handoffs narrowed to
// in.Agent (all when empty). Readings and Live stay whole so runway acts
// still see other agents' plans with room.
func (in DashInput) forAgent() DashInput {
	if in.Agent == "" {
		return in
	}
	var entries []Entry
	for _, e := range in.Data.Entries {
		if e.Agent == in.Agent {
			entries = append(entries, e)
		}
	}
	var calls []Calls
	for _, c := range in.Data.Calls {
		if c.Session.Agent == in.Agent {
			calls = append(calls, c)
		}
	}
	var handoffs []store.Handoff
	for _, h := range in.Handoffs {
		if h.Agent == "" || h.Agent == in.Agent {
			handoffs = append(handoffs, h)
		}
	}
	in.Data = Data{Entries: entries, Calls: calls}
	in.Handoffs = handoffs
	return in
}

func periodName(p time.Duration) string {
	if p >= 48*time.Hour && p%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", int(p/(24*time.Hour)))
	}
	return fmt.Sprintf("%dh", int(p/time.Hour))
}

// Pct is a share in whole percent, rounded down: 0.999 is not 100%.
// Every whole percent the dashboard shows is one.
func Pct(share float64) int { return int(math.Floor(share*100 + 1e-9)) }

// Money shows dollars, whole and with thousands' commas.
func Money(usd float64) string {
	n := int64(math.Round(usd))
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return "$" + s
}

// WriteJSON prints the dashboard as JSON.
func (d *Dashboard) WriteJSON(w io.Writer) error { return writeIndented(w, d) }
