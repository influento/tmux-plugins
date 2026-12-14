package gate

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

func heavy(id string, state State, expect, waited time.Duration) Job {
	class := Long
	if expect <= ShortMax {
		class = Short
	}
	return Job{ID: id, Name: id, Kind: Heavy, State: state, Class: class, Expect: expect, Asked: t0.Add(-waited)}
}

func exclusive(id string, state State, waited time.Duration) Job {
	return Job{ID: id, Name: id, Kind: Exclusive, State: state, Asked: t0.Add(-waited)}
}

var quiet = &Load{CPUStall: 5, MemAvailable: 30 << 30, MemTotal: 60 << 30}

func TestDecideHeavy(t *testing.T) {
	t.Parallel()
	full := &Load{CPUStall: 80, MemAvailable: 30 << 30, MemTotal: 60 << 30}
	lowMem := &Load{CPUStall: 5, MemAvailable: 2 << 30, MemTotal: 60 << 30}
	short := heavy("short", Waiting, time.Minute, 0)
	long := heavy("long", Waiting, 20*time.Minute, 0)
	tests := []struct {
		name  string
		me    Job
		jobs  []Job
		load  *Load
		start bool
		why   string
	}{
		{"nothing else runs", short, nil, quiet, true, ""},
		{"beside running heavy jobs", short, []Job{heavy("a", Running, time.Minute, 0)}, quiet, true, ""},
		{"behind a running exclusive", short, []Job{exclusive("ex", Running, 0)}, quiet, false, "ex runs exclusive"},
		{"behind an exclusive that waits for running jobs", short, []Job{waitsFor(exclusive("ex", Waiting, 0), ReasonRunning)}, quiet, false, "ex waits to run exclusive"},
		{"not behind an exclusive that waits for a gap", short, []Job{waitsFor(exclusive("ex", Waiting, 0), ReasonGap)}, quiet, true, ""},
		{"not behind one that waits for another exclusive", short, []Job{waitsFor(exclusive("ex", Waiting, 0), ReasonExclusive)}, quiet, true, ""},
		{"a released exclusive holds nothing", short, []Job{exclusive("ex", Released, 0)}, quiet, true, ""},
		{"CPU stall over the limit", long, nil, full, false, "machine busy: CPU stall 80%"},
		{"memory under the floor", short, nil, lowMem, false, "memory low: 2.0 GiB free"},
		{"the machine unread", short, nil, nil, true, ""},
		{"the 1 min job before the 20 min one", short, []Job{long}, quiet, true, ""},
		{"the 20 min job after the 1 min one", long, []Job{short}, quiet, false, "1 shorter job first"},
		{
			"a 20 min job that waited 25 min still waits for the 1 min one",
			heavy("long", Waiting, 20*time.Minute, 25*time.Minute),
			[]Job{short},
			quiet, false, "1 shorter job first",
		},
		{
			"the 1 min job that just came goes first",
			short,
			[]Job{heavy("long", Waiting, 20*time.Minute, 25*time.Minute)},
			quiet, true, "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := Decide(tt.me, View{Jobs: append(tt.jobs, tt.me), Load: tt.load}, DefaultLimits, t0)
			start, why := v.Start, v.Why
			if start != tt.start || why != tt.why {
				t.Errorf("Decide = %v %q, want %v %q", start, why, tt.start, tt.why)
			}
		})
	}
}

func TestDecideFullThenShortestFirst(t *testing.T) {
	t.Parallel()
	short := heavy("short", Waiting, time.Minute, time.Minute)
	long := heavy("long", Waiting, 20*time.Minute, 2*time.Minute)
	jobs := []Job{short, long}
	full := &Load{CPUStall: 90, MemAvailable: 30 << 30, MemTotal: 60 << 30}
	if Decide(long, View{Jobs: jobs, Load: full}, DefaultLimits, t0).Start {
		t.Fatal("the 20 min job started on a full machine")
	}
	if !Decide(short, View{Jobs: jobs, Load: full}, DefaultLimits, t0).Start {
		t.Fatal("the 1 min job waited for a full CPU")
	}
	if Decide(long, View{Jobs: jobs, Load: quiet}, DefaultLimits, t0).Start {
		t.Error("the 20 min job started before the 1 min one")
	}
	if !Decide(short, View{Jobs: jobs, Load: quiet}, DefaultLimits, t0).Start {
		t.Error("the 1 min job did not start once the machine had room")
	}
}

func TestDecideExclusive(t *testing.T) {
	t.Parallel()
	me := exclusive("me", Waiting, time.Second)
	tests := []struct {
		name  string
		jobs  []Job
		start bool
		why   string
	}{
		{"nothing else runs", nil, true, ""},
		{"heavy jobs run", []Job{heavy("a", Running, 0, 0), heavy("b", Running, 0, 0)}, false, "2 running jobs end first: a, b"},
		{"waiting heavy jobs wait for it", []Job{heavy("a", Waiting, 0, time.Hour)}, true, ""},
		{"another exclusive runs", []Job{exclusive("ex", Running, 0)}, false, "ex runs exclusive"},
		{"another exclusive asked first", []Job{exclusive("ex", Waiting, time.Minute)}, false, "ex is first to run exclusive"},
		{"another exclusive asked later", []Job{exclusive("ex", Waiting, 0)}, true, ""},
		{"a released exclusive still runs", []Job{exclusive("ex", Released, time.Minute)}, false, "ex runs exclusive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := Decide(me, View{Jobs: append(tt.jobs, me), Load: &Load{CPUStall: 99}}, DefaultLimits, t0)
			start, why := v.Start, v.Why
			if start != tt.start || why != tt.why {
				t.Errorf("Decide = %v %q, want %v %q", start, why, tt.start, tt.why)
			}
		})
	}
}

func TestDecideWaitMax(t *testing.T) {
	t.Parallel()
	over := func(j Job) Job { j.WaitMax = time.Minute; j.Asked = t0.Add(-2 * time.Minute); return j }
	tests := []struct {
		name  string
		me    Job
		jobs  []Job
		start bool
		why   string
	}{
		{
			"a heavy job past a running exclusive", over(heavy("me", Waiting, 0, 0)),
			[]Job{exclusive("ex", Running, 0)},
			true, "waited 1m0s: runs anyway (ex runs exclusive)",
		},
		{
			"an exclusive past running heavy jobs", over(exclusive("me", Waiting, 0)),
			[]Job{heavy("a", Running, 0, 0)},
			true, "waited 1m0s: runs anyway (1 running job end first: a)",
		},
		{
			"an exclusive never past a running one", over(exclusive("me", Waiting, 0)),
			[]Job{exclusive("ex", Running, 0)},
			false, "ex runs exclusive",
		},
		{
			"an exclusive never past a released one", over(exclusive("me", Waiting, 0)),
			[]Job{exclusive("ex", Released, 0)},
			false, "ex runs exclusive",
		},
		{
			"an exclusive never past one asked first", over(exclusive("me", Waiting, 0)),
			[]Job{exclusive("ex", Waiting, time.Hour)},
			false, "ex is first to run exclusive",
		},
		{"not yet past its wait", heavy("me", Waiting, 0, 0), []Job{exclusive("ex", Running, 0)}, false, "ex runs exclusive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := Decide(tt.me, View{Jobs: append(tt.jobs, tt.me), Load: quiet}, DefaultLimits, t0)
			start, why := v.Start, v.Why
			if start != tt.start || why != tt.why {
				t.Errorf("Decide = %v %q, want %v %q", start, why, tt.start, tt.why)
			}
		})
	}
}

// A short job (1 min or less, or new) never waits for a full CPU or a long
// job; a long one queues behind every short one, aging only among the
// long ones. Low memory holds every new job: a short one 5 min at most.
func TestDecideShortAndLong(t *testing.T) {
	t.Parallel()
	cpuFull := &Load{CPUStall: 60, MemAvailable: 30 << 30, MemTotal: 60 << 30}
	lowMem := &Load{CPUStall: 5, MemAvailable: 2 << 30, MemTotal: 60 << 30}
	fresh := Job{ID: "new", Name: "new", Kind: Heavy, State: Waiting, Class: Unknown, Expect: ShortMax, Asked: t0, WaitMax: 30 * time.Minute}
	ten := heavy("ten", Waiting, 10*time.Minute, 0)
	ten.WaitMax = 30 * time.Minute
	gate := heavy("gate", Waiting, 20*time.Second, 0)
	gate.WaitMax = 30 * time.Minute
	oldLong := heavy("old", Waiting, 20*time.Minute, 25*time.Minute)
	oldLong.WaitMax = 30 * time.Minute
	tests := []struct {
		name   string
		me     Job
		jobs   []Job
		load   *Load
		start  bool
		forced bool
		reason Reason
	}{
		{"a new job at 60% CPU stall", fresh, nil, cpuFull, true, false, ""},
		{"a short job at 60% CPU stall", gate, nil, cpuFull, true, false, ""},
		{"a 10 min job at 60% CPU stall", ten, nil, cpuFull, false, false, ReasonCPUFull},
		{"a long job that waited 25 min, beside a waiting short one", oldLong, []Job{gate}, quiet, false, false, ReasonQueue},
		{"the short one beside it", gate, []Job{oldLong}, quiet, true, false, ""},
		{"a long job that waited long, before a newer long one", oldLong, []Job{ten}, quiet, true, false, ""},
		{"a short job, memory low", gate, nil, lowMem, false, false, ReasonMemLow},
		{"a short job, memory low for 5 min", waited(gate, 5*time.Minute), nil, lowMem, true, true, ReasonMemLow},
		{"a long job, memory low for 5 min", waited(ten, 5*time.Minute), nil, lowMem, false, false, ReasonMemLow},
		{"a short job with no wait cap, memory low for 5 min", noCap(waited(gate, 5*time.Minute)), nil, lowMem, false, false, ReasonMemLow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := Decide(tt.me, View{Jobs: append(tt.jobs, tt.me), Load: tt.load}, DefaultLimits, t0)
			if v.Start != tt.start || v.Forced != tt.forced || v.Reason != tt.reason {
				t.Errorf("Decide = start %v forced %v reason %q (%s), want %v %v %q",
					v.Start, v.Forced, v.Reason, v.Why, tt.start, tt.forced, tt.reason)
			}
		})
	}
}

func waited(j Job, d time.Duration) Job { j.Asked = t0.Add(-d); return j }

func noCap(j Job) Job { j.WaitMax = 0; return j }

func waitsFor(j Job, r Reason) Job { j.Reason = r; return j }

// With boxes, a sample waits only for the running heavy jobs its caps do
// not reach: outside a box, or in its own. After a sample that cost the
// others, it waits a gap as long.
func TestDecideSample(t *testing.T) {
	t.Parallel()
	me := exclusive("me", Waiting, 0)
	me.Box = "agent-1.scope"
	in := func(j Job, box string) Job { j.Box = box; return j }
	ended := t0.Add(-30 * time.Second)
	tests := []struct {
		name   string
		view   View
		start  bool
		reason Reason
	}{
		{"a heavy job in another box", View{Jobs: []Job{in(heavy("a", Running, 0, 0), "agent-2.scope")}, Boxed: true}, true, ""},
		{"a heavy job in its own box", View{Jobs: []Job{in(heavy("a", Running, 0, 0), "agent-1.scope")}, Boxed: true}, false, ReasonRunning},
		{"a heavy job outside a box", View{Jobs: []Job{heavy("a", Running, 0, 0)}, Boxed: true}, false, ReasonRunning},
		{"no boxes", View{Jobs: []Job{in(heavy("a", Running, 0, 0), "agent-2.scope")}}, false, ReasonRunning},
		{"a 1 min sample that held a job ended 30 s ago", View{Boxed: true, Last: &Sample{Ended: ended, Length: time.Minute, Held: true}}, false, ReasonGap},
		{"one that throttled a box", View{Boxed: true, Last: &Sample{Ended: ended, Length: time.Minute, Throttled: time.Second}}, false, ReasonGap},
		{"one that cost nothing", View{Boxed: true, Last: &Sample{Ended: ended, Length: time.Minute}}, true, ""},
		{"a 20 s one that held a job", View{Boxed: true, Last: &Sample{Ended: ended, Length: 20 * time.Second, Held: true}}, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.view.Jobs = append(tt.view.Jobs, me)
			v := Decide(me, tt.view, DefaultLimits, t0)
			if v.Start != tt.start || v.Reason != tt.reason {
				t.Errorf("Decide = %v %q (%s), want %v %q", v.Start, v.Reason, v.Why, tt.start, tt.reason)
			}
		})
	}
}
