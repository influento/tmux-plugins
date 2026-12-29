package tally

import (
	"cmp"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Load reads the store's tallies, subagent records, and each session's
// calls of the agents. A subagent is counted at its start.
func Load(st *store.Store, agents []string, at Attribution) (Data, error) {
	var out []Entry
	var calls []Calls
	for _, ag := range agents {
		// One read after the other: each one reads as many records at once
		// as parallel.Map allows, and two at once would read twice that.
		tallies, err := st.AllUsage(ag)
		if err != nil {
			return Data{}, err
		}
		subs, err := st.AllSubagents(ag)
		if err != nil {
			return Data{}, err
		}
		r := newResolver(ag, tallies, at)
		entry := func(session string) Entry {
			top := r.top(session)
			own, ppath := r.path(session), r.path(top)
			if ppath == "" {
				ppath = own // the parent's tally is gone
			}
			return Entry{
				Agent:   ag,
				Session: session, Path: own, Where: r.short(own), Title: r.tallies[session].Title,
				Parent: top, PPath: ppath, PWhere: r.short(ppath), PTitle: r.tallies[top].Title,
			}
		}
		for _, u := range tallies {
			known := u.Version >= store.UsageCalls
			session := entry(u.Session)
			c := Calls{Session: session, Contexts: map[time.Time][]int64{}, Returns: u.Returns, Gaps: u.Gaps, Known: known}
			for hour, contexts := range u.Contexts {
				if t, err := time.Parse(store.HourLayout, hour); err == nil {
					c.Contexts[t] = contexts
				}
			}
			calls = append(calls, c)
			for hour, models := range u.Hours {
				t, err := time.Parse(store.HourLayout, hour)
				if err != nil {
					continue
				}
				for model, efforts := range models {
					for effort, tok := range efforts {
						e := session
						e.Model, e.Effort, e.Type, e.At, e.Tokens = model, effort, mainType, t, tok
						e.Unsplit = !known
						out = append(out, e)
					}
				}
			}
		}
		for _, s := range subs {
			if s.Tokens == nil {
				continue
			}
			e := entry(s.Session)
			e.Model, e.Effort, e.Type, e.At = s.Model, s.Effort, cmp.Or(s.Type, "?"), time.Unix(cmp.Or(s.Started, s.Ended, s.Updated), 0)
			e.Tokens, e.Subagent = *s.Tokens, true
			out = append(out, e)
		}
	}
	return Data{Entries: out, Calls: calls}, nil
}
