package gate

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Load is what the machine is doing now.
type Load struct {
	// CPUStall is the share of the last 10 s in which some task waited for
	// a CPU, in percent (/proc/pressure/cpu, some avg10).
	CPUStall               float64
	MemAvailable, MemTotal uint64 // bytes
}

// Limits say when the machine is full. The spike that logs every run's
// wait and the machine's load sets them.
type Limits struct {
	CPUStall float64 // percent
	MemFloor float64 // share of MemTotal that must stay available
}

// DefaultLimits are the limits until the log of runs says better.
var DefaultLimits = Limits{CPUStall: 50, MemFloor: 0.10}

// Reason is why a job waits, in a word the log's readers count by.
type Reason string

const (
	// ReasonExclusive: an exclusive job runs, or waits to.
	ReasonExclusive Reason = "exclusive"
	// ReasonRunning: an exclusive job waits for running heavy jobs.
	ReasonRunning Reason = "running"
	// ReasonCPUFull: the CPU stall is over the limit.
	ReasonCPUFull Reason = "cpu_full"
	// ReasonMemLow: available memory is under the floor.
	ReasonMemLow Reason = "mem_low"
	// ReasonQueue: shorter jobs wait to go first.
	ReasonQueue Reason = "queue"
	// ReasonGap: the last sample held a job or throttled a box, and the
	// others get as long again before the next one.
	ReasonGap Reason = "gap"
)

// View is what a decision sees: the live jobs, the machine's load (nil
// when it could not be read), the last sample, and whether the agents run
// in boxes that a sample caps.
type View struct {
	Jobs  []Job
	Load  *Load
	Last  *Sample
	Boxed bool
}

// Verdict is a decision on one job: start it now, or why it waits. A job
// that starts Forced waited its WaitMax and runs anyway; Reason and Why
// then say what it waited for.
type Verdict struct {
	Start  bool
	Forced bool
	Reason Reason
	Why    string
	// By is the exclusive job a heavy job waits for.
	By string
}

// ShortMemWait is how long low memory holds a short job: past it the job
// runs, as a short job costs little memory for long.
const ShortMemWait = 5 * time.Minute

// short says whether j goes before the long jobs: short, or new, whose
// time no run tells yet.
func (j Job) short() bool { return j.Class != Long }

// cpuFull says why the CPU has no room for a long job; ok is false when it
// has.
func (l Load) cpuFull(lim Limits) (v Verdict, ok bool) {
	if l.CPUStall >= lim.CPUStall {
		return Verdict{Reason: ReasonCPUFull, Why: fmt.Sprintf("machine busy: CPU stall %.0f%%", l.CPUStall)}, true
	}
	return Verdict{}, false
}

// memLow says why memory has no room for a new job; ok is false when it
// has.
func (l Load) memLow(lim Limits) (v Verdict, ok bool) {
	if l.MemTotal > 0 && float64(l.MemAvailable) < lim.MemFloor*float64(l.MemTotal) {
		return Verdict{Reason: ReasonMemLow, Why: fmt.Sprintf("memory low: %.1f GiB free", float64(l.MemAvailable)/(1<<30))}, true
	}
	return Verdict{}, false
}

// Decide says whether me may start now, and why it waits. The view's jobs
// are the live jobs, me among them or not; a load not read leaves the
// decision to the jobs.
func Decide(me Job, view View, lim Limits, now time.Time) Verdict {
	others := slices.DeleteFunc(slices.Clone(view.Jobs), func(j Job) bool { return j.ID == me.ID })
	var hard bool
	var v Verdict
	if me.Kind == Exclusive {
		hard, v = decideExclusive(me, others, view, now)
	} else {
		v = decideHeavy(me, others, view.Load, lim, now)
	}
	waitMax := me.WaitMax
	if me.Kind == Heavy && me.short() && v.Reason == ReasonMemLow && waitMax > ShortMemWait {
		waitMax = ShortMemWait
	}
	switch {
	case v.Why == "":
		return Verdict{Start: true}
	case !hard && waitMax > 0 && now.Sub(me.Asked) >= waitMax:
		v.Start, v.Forced = true, true
		v.Why = fmt.Sprintf("waited %s: runs anyway (%s)", waitMax, v.Why)
	}
	return v
}

// decideHeavy says why a heavy job waits; an empty Why lets it start. A
// short job waits only for an exclusive one and for memory: beside a long
// job on a full CPU it costs that job little, and waiting behind it costs
// the short job its whole run. A long job waits for room on the CPU, then
// behind every waiting short job, and among the long ones the shortest
// goes first, less the time each waited.
func decideHeavy(me Job, others []Job, load *Load, lim Limits, now time.Time) Verdict {
	for _, j := range others {
		if j.Kind != Exclusive {
			continue
		}
		switch {
		case j.State == Running:
			return Verdict{Reason: ReasonExclusive, Why: j.Name + " runs exclusive", By: j.ID}
		case j.State == Waiting && j.Reason == ReasonRunning:
			// It waits for running jobs no cap reaches: new ones would
			// keep it waiting without end.
			return Verdict{Reason: ReasonExclusive, Why: j.Name + " waits to run exclusive", By: j.ID}
		}
	}
	if load != nil {
		if v, ok := load.memLow(lim); ok {
			return v
		}
		if v, ok := load.cpuFull(lim); ok && !me.short() {
			return v
		}
	}
	if me.short() {
		return Verdict{}
	}
	ahead := 0
	for _, j := range others {
		if j.Kind == Heavy && j.State == Waiting && (j.short() || before(j, me, now)) {
			ahead++
		}
	}
	if ahead > 0 {
		return Verdict{Reason: ReasonQueue, Why: fmt.Sprintf("%d shorter %s first", ahead, Plural(ahead, "job", "jobs"))}
	}
	return Verdict{}
}

// decideExclusive says why an exclusive job waits; an empty Why lets it
// start. hard is a wait that WaitMax does not end: another exclusive job's,
// whose command runs (released or not) or was asked first. Two exclusive
// commands never run at once. A running heavy job in another agent's box
// is capped for the sample and holds nothing; one outside a box, or in
// the sample's own, runs on as it is, so the sample waits for it. After a
// sample that cost the others, the next waits a gap as long.
func decideExclusive(me Job, others []Job, view View, now time.Time) (hard bool, v Verdict) {
	var running []string
	for _, j := range others {
		switch {
		case j.Kind == Exclusive && (j.State == Running || j.State == Released):
			return true, Verdict{Reason: ReasonExclusive, Why: j.Name + " runs exclusive"}
		case j.Kind == Exclusive && j.State == Waiting && first(j, me):
			return true, Verdict{Reason: ReasonExclusive, Why: j.Name + " is first to run exclusive"}
		case j.Kind == Heavy && j.State == Running && !(view.Boxed && j.Box != "" && j.Box != me.Box):
			running = append(running, j.Name)
		}
	}
	if l := view.Last; l != nil && l.costly() {
		if until := l.Ended.Add(l.Length); now.Before(until) {
			return false, Verdict{Reason: ReasonGap, Why: fmt.Sprintf("a gap after %s's sample: %s",
				l.Name, until.Sub(now).Round(time.Second))}
		}
	}
	if len(running) > 0 {
		return false, Verdict{Reason: ReasonRunning, Why: fmt.Sprintf("%d running %s end first: %s",
			len(running), Plural(len(running), "job", "jobs"), strings.Join(running, ", "))}
	}
	return false, Verdict{}
}

// before says whether a starts before b: shortest expected run first, less
// the time each has waited, so a long job that waits long enough moves up.
func before(a, b Job, now time.Time) bool {
	sa := a.Expect - now.Sub(a.Asked)
	sb := b.Expect - now.Sub(b.Asked)
	if sa != sb {
		return sa < sb
	}
	return first(a, b)
}

// first says whether a was asked for before b.
func first(a, b Job) bool {
	if c := a.Asked.Compare(b.Asked); c != 0 {
		return c < 0
	}
	return cmp.Less(a.ID, b.ID)
}

// Plural is one when n is 1, else many.
func Plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
