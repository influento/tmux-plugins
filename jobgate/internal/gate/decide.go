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

// full says why the machine has no room, or "".
func (l Load) full(lim Limits) string {
	if l.CPUStall >= lim.CPUStall {
		return fmt.Sprintf("machine busy: CPU stall %.0f%%", l.CPUStall)
	}
	if l.MemTotal > 0 && float64(l.MemAvailable) < lim.MemFloor*float64(l.MemTotal) {
		return fmt.Sprintf("memory low: %.1f GiB free", float64(l.MemAvailable)/(1<<30))
	}
	return ""
}

// Decide says whether me may start now, and why it waits; a job that
// starts with a why waited its WaitMax and runs anyway. jobs are the live
// jobs, me among them or not; load is nil when the machine could not be
// read: then only the jobs decide.
func Decide(me Job, jobs []Job, load *Load, lim Limits, now time.Time) (start bool, why string) {
	others := slices.DeleteFunc(slices.Clone(jobs), func(j Job) bool { return j.ID == me.ID })
	var hard bool
	if me.Kind == Exclusive {
		hard, why = decideExclusive(me, others)
	} else {
		why = decideHeavy(me, others, load, lim, now)
	}
	switch {
	case why == "":
		return true, ""
	case !hard && me.WaitMax > 0 && now.Sub(me.Asked) >= me.WaitMax:
		return true, fmt.Sprintf("waited %s: runs anyway (%s)", me.WaitMax, why)
	}
	return false, why
}

// decideHeavy says why a heavy job waits, or "".
func decideHeavy(me Job, others []Job, load *Load, lim Limits, now time.Time) string {
	for _, j := range others {
		if j.Kind != Exclusive {
			continue
		}
		switch j.State {
		case Running:
			return j.Name + " runs exclusive"
		case Waiting:
			return j.Name + " waits to run exclusive"
		}
	}
	if load != nil {
		if why := load.full(lim); why != "" {
			return why
		}
	}
	ahead := 0
	for _, j := range others {
		if j.Kind == Heavy && j.State == Waiting && before(j, me, now) {
			ahead++
		}
	}
	if ahead > 0 {
		return fmt.Sprintf("%d shorter %s first", ahead, plural(ahead, "job", "jobs"))
	}
	return ""
}

// decideExclusive says why an exclusive job waits, or "". hard is a wait
// that WaitMax does not end: another exclusive job's, whose command runs
// (released or not) or was asked first. Two exclusive commands never run
// at once.
func decideExclusive(me Job, others []Job) (hard bool, why string) {
	var running []string
	for _, j := range others {
		switch {
		case j.Kind == Exclusive && (j.State == Running || j.State == Released):
			return true, j.Name + " runs exclusive"
		case j.Kind == Exclusive && j.State == Waiting && first(j, me):
			return true, j.Name + " is first to run exclusive"
		case j.Kind == Heavy && j.State == Running:
			running = append(running, j.Name)
		}
	}
	if len(running) > 0 {
		return false, fmt.Sprintf("%d running %s end first: %s",
			len(running), plural(len(running), "job", "jobs"), strings.Join(running, ", "))
	}
	return false, ""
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
