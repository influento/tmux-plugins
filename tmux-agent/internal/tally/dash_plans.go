package tally

import (
	"math"
	"slices"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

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
	// reading is projectWait into the window and the week is not Full;
	// RunsOut when that is past 100%.
	Projected *float64   `json:"projected,omitempty"`
	RunsOut   *time.Time `json:"runs_out,omitempty"`
	// Full is when a reading first said the week is used up (fullAt).
	Full *time.Time `json:"full,omitempty"`
}

const (
	weekLength  = 7 * 24 * time.Hour
	projectWait = 12 * time.Hour // a projection before it is noise
	roomBelow   = 90.0           // a plan has room below it, projected or used
	// fullAt is the use that says a limit is used up: Claude Code's status
	// line said 99 for a week, never 100, from its lockout to the reset
	// (Dec 2026).
	fullAt    = 99.0
	sameReset = time.Hour // resets this close are one: agy's move by seconds
	pastWeeks = 2
)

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
// projectWait into the window and the week is not already full: the pace
// so far, to the reset.
func (w *Window) project() {
	last := w.Points[len(w.Points)-1]
	in := time.Duration(last[0] * float64(time.Hour))
	if w.Full != nil || in < projectWait || last[1] <= 0 || last[1] >= fullAt {
		return
	}
	p := last[1] * float64(weekLength) / float64(in)
	w.Projected = &p
	if p > 100 {
		out := w.Start.Add(time.Duration(float64(in) * 100 / last[1]))
		w.RunsOut = &out
	}
}

// room reports whether the plan can take more work now: not one whose
// 5-hour limit or week is full, or that is told to slow down. A week with
// no reading says neither.
func (p Plan) room() bool {
	if p.FiveHour != nil && p.FiveHour.Used >= fullAt {
		return false
	}
	if p.Week == nil {
		return true
	}
	if p.Week.Full != nil {
		return false
	}
	if p.Week.Projected != nil {
		return *p.Week.Projected < roomBelow
	}
	return p.Week.Used < roomBelow
}

// roomFor is the plan with room that work on p can move to: the one with
// the least use, and one whose week has no reading, its use unknown, only
// when no other has room; "" for none.
func (d *Dashboard) roomFor(p Plan) string {
	best, used := "", math.Inf(1)
	for _, o := range d.all {
		if o.Agent == p.Agent && o.Group == p.Group || !o.room() {
			continue
		}
		u := math.MaxFloat64
		if o.Week != nil {
			u = o.Week.Used
		}
		if u < used {
			best, used = o.Name, u
		}
	}
	return best
}
