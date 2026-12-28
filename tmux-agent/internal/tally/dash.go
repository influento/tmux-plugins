package tally

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

// AgentSpend is an agent's spend.
type AgentSpend struct {
	Agent    string  `json:"agent"`
	USD      float64 `json:"usd"`
	Unpriced int64   `json:"unpriced_tokens"`
}

// Plan is a set of limits of an agent's account, and the agents on it.
type Plan struct {
	Agent string `json:"agent"`
	Group string `json:"group,omitempty"`
	Name  string `json:"name"`
	// Week is the weekly window under way; nil when no reading is of it.
	Week *Window  `json:"week"`
	Past []Window `json:"past,omitempty"` // the last weeks before, oldest first
	// FiveHour is the 5-hour limit's last reading, while its window lasts.
	FiveHour *store.Limit `json:"five_hour"`
	Live     []string     `json:"live"` // the windows of the agents on it
}

// Window is a weekly window's readings: hours since its start against
// percent used.
type Window struct {
	Start  time.Time    `json:"start"`
	Resets time.Time    `json:"resets"`
	Points [][2]float64 `json:"points"`
	Used   float64      `json:"used"` // the last reading's
	// Projected is the use at the reset at the pace so far, once the last
	// reading is projectWait into the window; RunsOut when that is past
	// 100%.
	Projected *float64   `json:"projected,omitempty"`
	RunsOut   *time.Time `json:"runs_out,omitempty"`
	// Full is when a reading first said the week is used up (fullAt).
	Full *time.Time `json:"full,omitempty"`
}

// Slot is the spend in a day or an hour, by agent.
type Slot struct {
	Start time.Time          `json:"start"`
	USD   map[string]float64 `json:"usd"`
}

// RepoSpend is a repository's spend, by agent, and what of it went where.
type RepoSpend struct {
	Repo      string             `json:"repo"`
	USD       float64            `json:"usd"`
	ByAgent   map[string]float64 `json:"by_agent"`
	Previous  float64            `json:"previous_usd"` // in the period before
	Misses    float64            `json:"misses_usd"`   // input and cache writes
	Hit       *float64           `json:"cache_hit"`
	Subagents float64            `json:"subagents_usd"`

	hit store.Tokens
}

// ModelSpend is a model at an effort: its spend, and its main agent's
// calls' hit rate.
type ModelSpend struct {
	Agent     string   `json:"agent"`
	Model     string   `json:"model"`
	Effort    string   `json:"effort,omitempty"`
	USD       float64  `json:"usd"`
	Share     float64  `json:"share"`
	MainUSD   float64  `json:"main_usd"`
	MainHit   *float64 `json:"main_cache_hit"`
	Subagents int      `json:"subagent_runs"`

	main store.Tokens
}

// CacheSpend is the hit rate of all input, and what the misses cost.
type CacheSpend struct {
	Hit    *float64 `json:"cache_hit"`
	Misses float64  `json:"misses_usd"`
	Share  float64  `json:"misses_share"`
}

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

// Act is what a block's numbers call for.
type Act struct {
	Block string `json:"block"`
	Text  string `json:"text"`
}

// The thresholds of the acts' rules.
const (
	projectWait    = 12 * time.Hour // a projection before it is noise
	paceSlow       = 90.0           // percent projected at the reset
	fiveHourHigh   = 80.0
	roomBelow      = 90.0 // a plan has room below it, projected or used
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
	weekLength     = 7 * 24 * time.Hour
	// fullAt is the use that says a week is used up: Claude Code's status
	// line said 99, never 100, from its lockout to the reset (Dec 2026).
	fullAt          = 99.0
	sameReset       = time.Hour // resets this close are one: agy's move by seconds
	pastWeeks       = 2
	shownSessions   = 30
	unknownSessions = "?"
)

// gapBounds are the spans of CacheLife, and their names.
var (
	gapBounds = []time.Duration{store.GapMin, 10 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}
	gapNames  = []string{"5–10m", "10–30m", "30–60m", "1–2h", ">2h"}
)

// KeptShare is the share of the context before that a return read from the
// cache when the cache lived through its gap: agy's returns read 90% or
// more, or under 30% (Dec 2026).
const KeptShare = 0.5

// HugeContext is the p90 context token count above which a session's
// context is huge.
const HugeContext = 300_000

// contextBounds are the ranges of block 5, by p90 context.
var contextBounds = []int64{0, 100_000, 200_000, HugeContext}

// BuildDashboard adds up what the dashboard shows.
func BuildDashboard(in DashInput) Dashboard {
	since := in.Now.Add(-in.Period).Truncate(time.Hour)
	before := since.Add(-in.Period)
	d := Dashboard{At: in.Now, Since: since, Period: periodName(in.Period), Agent: in.Agent}
	keep := func(agent string) bool { return in.Agent == "" || agent == in.Agent }

	spend := map[string]*AgentSpend{}
	repos := map[string]*RepoSpend{}
	models := map[string]*ModelSpend{}
	slots := map[time.Time]*Slot{}
	sessions := map[string]*flatSession{}
	var all, misses float64
	var tokens store.Tokens
	slotOf := func(t time.Time) time.Time {
		if in.Period <= 24*time.Hour {
			return t.Truncate(time.Hour).In(in.Loc) // a map key: one location for all
		}
		y, m, day := t.In(in.Loc).Date()
		return time.Date(y, m, day, 0, 0, 0, 0, in.Loc)
	}
	for _, e := range in.Data.Entries {
		if !keep(e.Agent) || e.At.Before(before) {
			continue
		}
		repo := repoName(e.PPath, in.Home)
		c, priced := in.Prices.cost(e)
		if e.At.Before(since) {
			if priced {
				repoRow(repos, repo).Previous += c.total()
			}
			continue
		}
		a := spend[e.Agent]
		if a == nil {
			a = &AgentSpend{Agent: e.Agent}
			spend[e.Agent] = a
		}
		tokens = tokens.Plus(e.Tokens)
		r := repoRow(repos, repo)
		r.hit = r.hit.Plus(e.Tokens)
		mk := e.Agent + "\x00" + e.Model + "\x00" + e.Effort
		m := models[mk]
		if m == nil {
			m = &ModelSpend{Agent: e.Agent, Model: e.Model, Effort: e.Effort}
			models[mk] = m
		}
		if e.Subagent {
			m.Subagents++
			d.Workflow.Subagents.Runs++
		} else {
			m.main = m.main.Plus(e.Tokens)
		}
		s := sessions[e.Agent+"/"+e.Session]
		if s == nil {
			s = &flatSession{agent: e.Agent}
			sessions[e.Agent+"/"+e.Session] = s
		}
		if !priced {
			a.Unpriced += e.Tokens.Total()
			d.Unpriced += e.Tokens.Total()
			continue
		}
		usd := c.total()
		a.USD += usd
		all += usd
		misses += c.input + c.writes
		r.USD += usd
		r.Misses += c.input + c.writes
		if r.ByAgent == nil {
			r.ByAgent = map[string]float64{}
		}
		r.ByAgent[e.Agent] += usd
		m.USD += usd
		if e.Subagent {
			r.Subagents += usd
			d.Workflow.Subagents.USD += usd
			if d.Workflow.Subagents.Types == nil {
				d.Workflow.Subagents.Types = map[string]int{}
			}
			d.Workflow.Subagents.Types[e.Model]++
		} else {
			m.MainUSD += usd
		}
		s.usd += usd
		slot := slots[slotOf(e.At)]
		if slot == nil {
			slot = &Slot{Start: slotOf(e.At), USD: map[string]float64{}}
			slots[slot.Start] = slot
		}
		slot.USD[e.Agent] += usd
	}
	d.USD = all
	for _, a := range spend {
		d.Spend = append(d.Spend, *a)
	}
	slices.SortFunc(d.Spend, func(a, b AgentSpend) int { return cmp.Compare(a.Agent, b.Agent) })
	d.Cache = CacheSpend{Hit: hitRate(tokens.Input, tokens.CacheWrite, tokens.CacheRead), Misses: misses, Share: part(misses, all)}
	d.Days = fillSlots(slots, since, in, slotOf)
	for _, r := range repos {
		if r.USD == 0 && r.hit.Total() == 0 {
			continue // only the period before
		}
		r.Hit = hitRate(r.hit.Input, r.hit.CacheWrite, r.hit.CacheRead)
		d.Repos = append(d.Repos, *r)
	}
	slices.SortFunc(d.Repos, func(a, b RepoSpend) int { return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(a.Repo, b.Repo)) })
	for _, m := range models {
		m.Share = part(m.USD, all)
		m.MainHit = hitRate(m.main.Input, m.main.CacheWrite, m.main.CacheRead)
		d.Models = append(d.Models, *m)
	}
	slices.SortFunc(d.Models, func(a, b ModelSpend) int {
		return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(a.Model, b.Model), cmp.Compare(a.Effort, b.Effort))
	})
	d.Context = contextSlices(in, since, sessions, all)
	d.Workflow.Subagents.Share = part(d.Workflow.Subagents.USD, all)
	d.idle(in, since)
	d.cacheLife(in, since)
	d.moves(in, since)
	d.Sessions = topSessions(in, since, keep, spend)
	d.all = plans(in)
	for _, p := range d.all {
		if keep(p.Agent) && p.used() {
			d.Plans = append(d.Plans, p)
		}
	}
	if d.Plans == nil {
		d.Plans = []Plan{}
	}
	d.Acts = d.acts(in)
	if d.Spend == nil {
		d.Spend = []AgentSpend{}
	}
	return d
}

// flatSession is one session's own spend, with its subagents.
type flatSession struct {
	agent string
	usd   float64
}

func repoRow(repos map[string]*RepoSpend, name string) *RepoSpend {
	r := repos[name]
	if r == nil {
		r = &RepoSpend{Repo: name}
		repos[name] = r
	}
	return r
}

// repoName is a folder's last name: a session's folder is its repo's
// (Attribution); ~ for the home folder, ? for none.
func repoName(path, home string) string {
	switch {
	case path == "":
		return "?"
	case home != "" && filepath.Clean(path) == filepath.Clean(home):
		return "~"
	}
	return filepath.Base(path)
}

func periodName(p time.Duration) string {
	if p >= 48*time.Hour && p%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", int(p/(24*time.Hour)))
	}
	return fmt.Sprintf("%dh", int(p/time.Hour))
}

// fillSlots are the slots from since to now, none left out.
func fillSlots(slots map[time.Time]*Slot, since time.Time, in DashInput, slotOf func(time.Time) time.Time) []Slot {
	var out []Slot
	for t := slotOf(since); !t.After(in.Now); {
		s := slots[t]
		if s == nil {
			s = &Slot{Start: t, USD: map[string]float64{}}
		}
		out = append(out, *s)
		if in.Period <= 24*time.Hour {
			t = t.Add(time.Hour)
		} else {
			t = slotOf(t.AddDate(0, 0, 1).Add(time.Hour)) // a day of 23 or 25 hours
		}
	}
	return out
}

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
		var contexts []int64
		for hour, cs := range c.Contexts {
			if !hour.Before(since) {
				contexts = append(contexts, cs...)
			}
		}
		if c.Known && len(contexts) > 0 {
			p90s[c.Session.Agent+"/"+c.Session.Session] = quantile(contexts, 0.9)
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

func kilo(n int64) string { return fmt.Sprintf("%dk", n/1000) }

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
	d.Workflow.Idle.Agents = slices.Sorted(maps.Keys(agents))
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
// (the context's size, a duration), so that one reason counts once.
func skipReason(why string) string {
	why = skipContext.ReplaceAllString(why, "context under $1")
	return cmp.Or(skipDuration.ReplaceAllString(why, ""), "?")
}

var (
	skipContext  = regexp.MustCompile(`^context \d+ under (\d+)`)
	skipDuration = regexp.MustCompile(` (for|in) [0-9.hms]+$`)
)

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

// plans are the agents' sets of limits with their weekly windows, in the
// readings' order.
func plans(in DashInput) []Plan {
	type key struct{ agent, group string }
	var order []key
	readings := map[key][]store.Reading{}
	for _, r := range in.Readings {
		k := key{r.Agent, r.Group}
		if _, ok := readings[k]; !ok {
			order = append(order, k)
		}
		readings[k] = append(readings[k], r)
	}
	out := []Plan{}
	for _, k := range order {
		p := Plan{Agent: k.agent, Group: k.group, Name: in.PlanName(k.agent, k.group), Live: []string{}}
		rs := readings[k]
		slices.SortStableFunc(rs, func(a, b store.Reading) int { return a.At.Compare(b.At) })
		windows := weeks(rs)
		if n := len(windows); n > 0 && windows[n-1].Resets.After(in.Now) {
			w := windows[n-1]
			w.project()
			p.Week = &w
			windows = windows[:n-1]
		}
		p.Past = windows[max(0, len(windows)-pastWeeks):]
		for _, r := range slices.Backward(rs) {
			if l := r.FiveHour; l != nil {
				if l.Resets != nil && l.Resets.After(in.Now) {
					p.FiveHour = l
				}
				break
			}
		}
		for _, l := range in.Live {
			if l.Agent == k.agent && in.Group(l.Agent, l.Model) == k.group {
				p.Live = append(p.Live, l.Window)
			}
		}
		out = append(out, p)
	}
	return out
}

// used reports whether a reading of the plan says any use.
func (p Plan) used() bool {
	if p.Week != nil && p.Week.Used > 0 || p.FiveHour != nil && p.FiveHour.Used > 0 {
		return true
	}
	for _, w := range p.Past {
		if w.Used > 0 {
			return true
		}
	}
	return false
}

// weeks are the weekly windows the readings tell, oldest first.
func weeks(rs []store.Reading) []Window {
	var out []Window
	for _, r := range rs {
		l := r.SevenDay
		if l == nil || l.Resets == nil {
			continue
		}
		resets := *l.Resets
		if n := len(out); n == 0 || out[n-1].Resets.Sub(resets).Abs() >= sameReset {
			out = append(out, Window{Start: resets.Add(-weekLength), Resets: resets})
		}
		w := &out[len(out)-1]
		w.Points = append(w.Points, [2]float64{r.At.Sub(w.Start).Hours(), l.Used})
		w.Used = l.Used
		if l.Used >= fullAt && w.Full == nil {
			at := r.At
			w.Full = &at
		}
	}
	return out
}

// project sets the projection from the last reading, once it is
// projectWait into the window: the pace so far, to the reset.
func (w *Window) project() {
	last := w.Points[len(w.Points)-1]
	in := time.Duration(last[0] * float64(time.Hour))
	if in < projectWait || last[1] <= 0 {
		return
	}
	p := last[1] * float64(weekLength) / float64(in)
	w.Projected = &p
	if p > 100 {
		out := w.Start.Add(time.Duration(float64(in) * 100 / last[1]))
		w.RunsOut = &out
	}
}

// room reports whether the plan can take more work this week: not one
// that is told to slow down.
func (p Plan) room() bool {
	if p.Week == nil {
		return true
	}
	if p.Week.Projected != nil {
		return *p.Week.Projected < roomBelow
	}
	return p.Week.Used < roomBelow
}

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

// roomFor is the plan with room that work on p can move to: the one with
// the least use; "" for none.
func (d *Dashboard) roomFor(p Plan) string {
	best, used := "", math.Inf(1)
	for _, o := range d.all {
		if o.Agent == p.Agent && o.Group == p.Group || !o.room() {
			continue
		}
		u := 0.0
		if o.Week != nil {
			u = o.Week.Used
		}
		if u < used {
			best, used = o.Name, u
		}
	}
	return best
}

// Pct is a share in whole percent, rounded down: 0.999 is not 100%.
// Every whole percent the dashboard shows is one.
func Pct(share float64) int { return int(math.Floor(share*100 + 1e-9)) }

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
