package tally

import (
	"cmp"
	"path/filepath"
	"slices"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// AgentSpend is an agent's spend.
type AgentSpend struct {
	Agent    string  `json:"agent"`
	USD      float64 `json:"usd"`
	Unpriced int64   `json:"unpriced_tokens"`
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

// spendSums are the period's entries added up by agent, repository, model,
// session and slot; a repository's row also has the period before.
type spendSums struct {
	in       DashInput
	agents   map[string]*AgentSpend
	repos    map[string]*RepoSpend
	models   map[string]*ModelSpend
	sessions map[string]*flatSession
	slots    map[time.Time]*Slot
	// usd is all the spend with a price, misses its input and cache writes;
	// tokens count the entries without a price too.
	usd, misses float64
	tokens      store.Tokens
}

// flatSession is one session's own spend, with its subagents.
type flatSession struct {
	agent string
	usd   float64
}

// spend adds up the entries of the agents that keep keeps, for the spend's
// blocks and the workflow's subagents, and returns the sums that the later
// blocks count from.
func (d *Dashboard) spend(in DashInput, since time.Time, keep func(string) bool) *spendSums {
	s := &spendSums{
		in: in, agents: map[string]*AgentSpend{}, repos: map[string]*RepoSpend{}, models: map[string]*ModelSpend{},
		sessions: map[string]*flatSession{}, slots: map[time.Time]*Slot{},
	}
	before := since.Add(-in.Period)
	for _, e := range in.Data.Entries {
		if !keep(e.Agent) || e.At.Before(before) {
			continue
		}
		c, priced := in.Prices.cost(e)
		if e.At.Before(since) {
			if priced {
				s.repo(e).Previous += c.total()
			}
			continue
		}
		s.tokens = s.tokens.Plus(e.Tokens)
		s.addAgent(e, c, priced)
		s.addRepo(e, c, priced)
		s.addModel(e, c, priced)
		s.addSession(e, c, priced)
		d.Workflow.addSubagent(e, c, priced)
		if !priced {
			d.Unpriced += e.Tokens.Total()
			continue
		}
		s.usd += c.total()
		s.misses += c.input + c.writes
		s.addSlot(e, c.total())
	}
	d.USD = s.usd
	d.Spend = s.agentRows()
	d.Cache = CacheSpend{Hit: hitRate(s.tokens.Input, s.tokens.CacheWrite, s.tokens.CacheRead), Misses: s.misses, Share: part(s.misses, s.usd)}
	d.Days = s.days(since)
	d.Repos = s.repoRows()
	d.Models = s.modelRows()
	d.Workflow.Subagents.Share = part(d.Workflow.Subagents.USD, s.usd)
	return s
}

func (s *spendSums) addAgent(e Entry, c cost, priced bool) {
	a := s.agents[e.Agent]
	if a == nil {
		a = &AgentSpend{Agent: e.Agent}
		s.agents[e.Agent] = a
	}
	if !priced {
		a.Unpriced += e.Tokens.Total()
		return
	}
	a.USD += c.total()
}

func (s *spendSums) agentRows() []AgentSpend {
	rows := make([]AgentSpend, 0, len(s.agents))
	for _, a := range s.agents {
		rows = append(rows, *a)
	}
	slices.SortFunc(rows, func(a, b AgentSpend) int { return cmp.Compare(a.Agent, b.Agent) })
	return rows
}

// repo is the row of the entry's repository.
func (s *spendSums) repo(e Entry) *RepoSpend {
	name := repoName(e.PPath, s.in.Home)
	r := s.repos[name]
	if r == nil {
		r = &RepoSpend{Repo: name}
		s.repos[name] = r
	}
	return r
}

func (s *spendSums) addRepo(e Entry, c cost, priced bool) {
	r := s.repo(e)
	r.hit = r.hit.Plus(e.Tokens)
	if !priced {
		return
	}
	usd := c.total()
	r.USD += usd
	r.Misses += c.input + c.writes
	if r.ByAgent == nil {
		r.ByAgent = map[string]float64{}
	}
	r.ByAgent[e.Agent] += usd
	if e.Subagent {
		r.Subagents += usd
	}
}

// repoRows are the repositories with entries in the period, the one that
// spent most first.
func (s *spendSums) repoRows() []RepoSpend {
	rows := []RepoSpend{}
	for _, r := range s.repos {
		if r.USD == 0 && r.hit.Total() == 0 {
			continue // only the period before
		}
		r.Hit = hitRate(r.hit.Input, r.hit.CacheWrite, r.hit.CacheRead)
		rows = append(rows, *r)
	}
	slices.SortFunc(rows, func(a, b RepoSpend) int { return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(a.Repo, b.Repo)) })
	return rows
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

func (s *spendSums) addModel(e Entry, c cost, priced bool) {
	key := e.Agent + "\x00" + e.Model + "\x00" + e.Effort
	m := s.models[key]
	if m == nil {
		m = &ModelSpend{Agent: e.Agent, Model: e.Model, Effort: e.Effort}
		s.models[key] = m
	}
	if e.Subagent {
		m.Subagents++
	} else {
		m.main = m.main.Plus(e.Tokens)
	}
	if !priced {
		return
	}
	m.USD += c.total()
	if !e.Subagent {
		m.MainUSD += c.total()
	}
}

// modelRows are the models, the one that spent most first.
func (s *spendSums) modelRows() []ModelSpend {
	rows := []ModelSpend{}
	for _, m := range s.models {
		m.Share = part(m.USD, s.usd)
		m.MainHit = hitRate(m.main.Input, m.main.CacheWrite, m.main.CacheRead)
		rows = append(rows, *m)
	}
	slices.SortFunc(rows, func(a, b ModelSpend) int {
		return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(a.Model, b.Model), cmp.Compare(a.Effort, b.Effort))
	})
	return rows
}

func (s *spendSums) addSession(e Entry, c cost, priced bool) {
	id := e.Agent + "/" + e.Session
	ses := s.sessions[id]
	if ses == nil {
		ses = &flatSession{agent: e.Agent}
		s.sessions[id] = ses
	}
	if priced {
		ses.usd += c.total()
	}
}

func (s *spendSums) addSlot(e Entry, usd float64) {
	start := s.slotOf(e.At)
	slot := s.slots[start]
	if slot == nil {
		slot = &Slot{Start: start, USD: map[string]float64{}}
		s.slots[start] = slot
	}
	slot.USD[e.Agent] += usd
}

// slotOf is the start of t's slot: its hour for a period of a day, else
// its day.
func (s *spendSums) slotOf(t time.Time) time.Time {
	loc := s.in.Loc
	if s.in.Period <= 24*time.Hour {
		return t.Truncate(time.Hour).In(loc) // a map key: one location for all
	}
	y, m, day := t.In(loc).Date()
	return time.Date(y, m, day, 0, 0, 0, 0, loc)
}

// days are the slots from since to now, none left out.
func (s *spendSums) days(since time.Time) []Slot {
	var out []Slot
	for t := s.slotOf(since); !t.After(s.in.Now); {
		slot := s.slots[t]
		if slot == nil {
			slot = &Slot{Start: t, USD: map[string]float64{}}
		}
		out = append(out, *slot)
		if s.in.Period <= 24*time.Hour {
			t = t.Add(time.Hour)
		} else {
			t = s.slotOf(t.AddDate(0, 0, 1).Add(time.Hour)) // a day of 23 or 25 hours
		}
	}
	return out
}
