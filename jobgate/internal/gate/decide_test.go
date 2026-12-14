package gate

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

func heavy(id string, state State, expect, waited time.Duration) Job {
	return Job{ID: id, Name: id, Kind: Heavy, State: state, Expect: expect, Asked: t0.Add(-waited)}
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
		{"behind a waiting exclusive", short, []Job{exclusive("ex", Waiting, 0)}, quiet, false, "ex waits to run exclusive"},
		{"a released exclusive holds nothing", short, []Job{exclusive("ex", Released, 0)}, quiet, true, ""},
		{"CPU stall over the limit", short, nil, full, false, "machine busy: CPU stall 80%"},
		{"memory under the floor", short, nil, lowMem, false, "memory low: 2.0 GiB free"},
		{"the machine unread", short, nil, nil, true, ""},
		{"the 1 min job before the 20 min one", short, []Job{long}, quiet, true, ""},
		{"the 20 min job after the 1 min one", long, []Job{short}, quiet, false, "1 shorter job first"},
		{
			"a 20 min job that waited 25 min goes first",
			heavy("long", Waiting, 20*time.Minute, 25*time.Minute),
			[]Job{short},
			quiet, true, "",
		},
		{
			"the 1 min job that just came waits for it",
			short,
			[]Job{heavy("long", Waiting, 20*time.Minute, 25*time.Minute)},
			quiet, false, "1 shorter job first",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := Decide(tt.me, append(tt.jobs, tt.me), tt.load, DefaultLimits, t0)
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
	for _, j := range jobs {
		if Decide(j, jobs, full, DefaultLimits, t0).Start {
			t.Fatalf("%s started on a full machine", j.ID)
		}
	}
	if Decide(long, jobs, quiet, DefaultLimits, t0).Start {
		t.Error("the 20 min job started before the 1 min one")
	}
	if !Decide(short, jobs, quiet, DefaultLimits, t0).Start {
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
			v := Decide(me, append(tt.jobs, me), &Load{CPUStall: 99}, DefaultLimits, t0)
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
			v := Decide(tt.me, append(tt.jobs, tt.me), quiet, DefaultLimits, t0)
			start, why := v.Start, v.Why
			if start != tt.start || why != tt.why {
				t.Errorf("Decide = %v %q, want %v %q", start, why, tt.start, tt.why)
			}
		})
	}
}
