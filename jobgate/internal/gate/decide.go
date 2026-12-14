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
)

// Verdict is a decision on one job: start it now, or why it waits. A job
// that starts Forced waited its WaitMax and runs anyway; Reason and Why
// then say what it waited for.
type Verdict struct {
	Start  bool
	Forced bool
	Reason Reason
	Why    string
}

// full says why the machine has no room; ok is false when it has.
func (l Load) full(lim Limits) (v Verdict, ok bool) {
	if l.CPUStall >= lim.CPUStall {
		return Verdict{Reason: ReasonCPUFull, Why: fmt.Sprintf("machine busy: CPU stall %.0f%%", l.CPUStall)}, true
	}
	if l.MemTotal > 0 && float64(l.MemAvailable) < lim.MemFloor*float64(l.MemTotal) {
		return Verdict{Reason: ReasonMemLow, Why: fmt.Sprintf("memory low: %.1f GiB free", float64(l.MemAvailable)/(1<<30))}, true
	}
	return Verdict{}, false
}

// Decide says whether me may start now, and why it waits. jobs are the
// live jobs, me among them or not; load is nil when the machine could not
// be read: then only the jobs decide.
func Decide(me Job, jobs []Job, load *Load, lim Limits, now time.Time) Verdict {
	others := slices.DeleteFunc(slices.Clone(jobs), func(j Job) bool { return j.ID == me.ID })
	var hard bool
	var v Verdict
	if me.Kind == Exclusive {
		hard, v = decideExclusive(me, others)
	} else {
		v = decideHeavy(me, others, load, lim, now)
	}
	switch {
	case v.Why == "":
		return Verdict{Start: true}
	case !hard && me.WaitMax > 0 && now.Sub(me.Asked) >= me.WaitMax:
		v.Start, v.Forced = true, true
		v.Why = fmt.Sprintf("waited %s: runs anyway (%s)", me.WaitMax, v.Why)
	}
	return v
}

// decideHeavy says why a heavy job waits; an empty Why lets it start.
func decideHeavy(me Job, others []Job, load *Load, lim Limits, now time.Time) Verdict {
	for _, j := range others {
		if j.Kind != Exclusive {
			continue
		}
		switch j.State {
		case Running:
			return Verdict{Reason: ReasonExclusive, Why: j.Name + " runs exclusive"}
		case Waiting:
			return Verdict{Reason: ReasonExclusive, Why: j.Name + " waits to run exclusive"}
		}
	}
	if load != nil {
		if v, ok := load.full(lim); ok {
			return v
		}
	}
	ahead := 0
	for _, j := range others {
		if j.Kind == Heavy && j.State == Waiting && before(j, me, now) {
			ahead++
		}
	}
	if ahead > 0 {
		return Verdict{Reason: ReasonQueue, Why: fmt.Sprintf("%d shorter %s first", ahead, plural(ahead, "job", "jobs"))}
	}
	return Verdict{}
}

// decideExclusive says why an exclusive job waits; an empty Why lets it
// start. hard is a wait that WaitMax does not end: another exclusive job's,
// whose command runs (released or not) or was asked first. Two exclusive
// commands never run at once.
func decideExclusive(me Job, others []Job) (hard bool, v Verdict) {
	var running []string
	for _, j := range others {
		switch {
		case j.Kind == Exclusive && (j.State == Running || j.State == Released):
			return true, Verdict{Reason: ReasonExclusive, Why: j.Name + " runs exclusive"}
		case j.Kind == Exclusive && j.State == Waiting && first(j, me):
			return true, Verdict{Reason: ReasonExclusive, Why: j.Name + " is first to run exclusive"}
		case j.Kind == Heavy && j.State == Running:
			running = append(running, j.Name)
		}
	}
	if len(running) > 0 {
		return false, Verdict{Reason: ReasonRunning, Why: fmt.Sprintf("%d running %s end first: %s",
			len(running), plural(len(running), "job", "jobs"), strings.Join(running, ", "))}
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

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
