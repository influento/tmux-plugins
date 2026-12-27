package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// logged is what `jobgate log --json` prints.
func logged(t *testing.T, sb *tmuxtest.Sandbox) []gate.Event {
	t.Helper()
	out, err := sb.Cmd(t, "jobgate", "log", "--json").Output()
	if err != nil {
		t.Fatalf("jobgate log: %v", err)
	}
	var events []gate.Event
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var e gate.Event
		if err := dec.Decode(&e); err != nil {
			t.Fatalf("jobgate log printed %q: %v", out, err)
		}
		events = append(events, e)
	}
	return events
}

func TestRunEvents(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	if out, err := sb.Cmd(t, "jobgate", "run", "--", "true").CombinedOutput(); err != nil {
		t.Fatalf("jobgate run: %v: %s", err, out)
	}
	events := logged(t, sb)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, string(e.Event))
		if e.JobID == "" || e.JobID != events[0].JobID {
			t.Errorf("event %s has job id %q, want the ask's %q", e.Event, e.JobID, events[0].JobID)
		}
	}
	if got := strings.Join(kinds, " "); got != "ask start end" {
		t.Errorf("events = %s, want ask start end", got)
	}
}

func TestWaitEventOnce(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began, end := filepath.Join(sb.Dir, "began"), filepath.Join(sb.Dir, "end")
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1.5; touch "+end)
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := start(t, sb, "run", "--", "true")
	h.wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	var asked string
	var waits []gate.Event
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventAsk && e.Kind == gate.Heavy {
			asked = e.JobID
		}
		if e.Event == gate.EventWait && e.JobID == asked {
			waits = append(waits, e)
		}
	}
	if len(waits) != 1 || waits[0].Reason != gate.ReasonExclusive {
		t.Errorf("the heavy job's wait events = %+v, want one with reason_code exclusive", waits)
	}
}

func TestErrorEvent(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.RuntimeDir, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, _ = sb.Cmd(t, "jobgate", "run", "--", "true").CombinedOutput()
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventError && e.Err != "" {
			return
		}
	}
	t.Error("an unreadable jobs folder wrote no error event")
}

func TestEventsMoveToOld(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(path, bytes.Repeat([]byte("{}\n"), (16<<20)/3+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := sb.Cmd(t, "jobgate", "run", "--", "true").CombinedOutput(); err != nil {
		t.Fatalf("jobgate run: %v: %s", err, out)
	}
	if _, err := os.Stat(path + ".old"); err != nil {
		t.Errorf("events.jsonl past 16 MiB did not move to events.jsonl.old: %v", err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() >= 1<<20 {
		t.Errorf("events.jsonl after the move: %v, %v; want a new small file", fi, err)
	}
}

func TestStatsShortTarget(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var runs strings.Builder
	for _, w := range []string{"0", "1000", "30000", "90000"} {
		runs.WriteString(`{"key":"repo gate","kind":"heavy","class":"short","wait_ms":` + w + `,"run_ms":20000}` + "\n")
	}
	runs.WriteString(`{"key":"repo suite","kind":"heavy","class":"long","wait_ms":600000,"run_ms":1500000}` + "\n")
	runs.WriteString(`{"key":"repo bench","kind":"exclusive","class":"short","wait_ms":900000,"run_ms":30000}` + "\n")
	if err := os.WriteFile(filepath.Join(dir, "runs.jsonl"), []byte(runs.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := sb.Cmd(t, "jobgate", "stats").Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "SHORT JOBS (expected 1m0s or less, or new): 4 runs, wait p50 1s, p90 1m30s, worst 1m30s, target 2m0s"
	if !strings.Contains(string(out), want) {
		t.Errorf("stats printed:\n%s\nwant the line %q", out, want)
	}
}

func TestMachineErrorOncePerWait(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	sb.Setenv(procEnv, filepath.Join(sb.Dir, "no-proc"))
	began := filepath.Join(sb.Dir, "began")
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1.5")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	start(t, sb, "run", "--", "true").wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	n := 0
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventError && e.Where == "read the machine" {
			n++
		}
	}
	if n > 2 {
		t.Errorf("one machine that could not be read wrote %d error events over two jobs, want one per job at most", n)
	}
}

func TestSignalledEndShowsWait(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began := filepath.Join(sb.Dir, "began")
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 2")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := start(t, sb, "run", "--", "true")
	waiting(t, sb, gate.Heavy)
	if err := h.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	h.wait(t, 5*time.Second)
	ex.wait(t, 5*time.Second)
	out, err := sb.Cmd(t, "jobgate", "log").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "exit 143, waited") {
		t.Errorf("log of a job ended while it waited:\n%s\nwant its end to say how long it waited", out)
	}
}

// A job outside an agent's box says so in its ask.
func TestAskWithoutBox(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	if out, err := sb.Cmd(t, "jobgate", "run", "--", "true").CombinedOutput(); err != nil {
		t.Fatalf("jobgate run: %v: %s", err, out)
	}
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventAsk {
			if e.Boxed == nil || *e.Boxed {
				t.Errorf("ask outside a box has boxed %v, want false", e.Boxed)
			}
			return
		}
	}
	t.Error("no ask event")
}

// busyProc is a proc folder of a machine whose CPU stall is 60%.
func busyProc(tb testing.TB, dir string) string {
	tb.Helper()
	proc := quietProc(tb, dir)
	body := "some avg10=60.00 avg60=60.00 avg300=60.00 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
	if err := os.WriteFile(filepath.Join(proc, "pressure", "cpu"), []byte(body), 0o600); err != nil {
		tb.Fatal(err)
	}
	return proc
}

// With the CPU stall at 60%, a job with no runs starts at once, and a job
// whose key's median is 10 min waits for room, with reason cpu_full.
func TestFullCPUShortStartsLongWaits(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	sb.Setenv(procEnv, busyProc(t, sb.Dir))
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var runs strings.Builder
	for range 3 {
		runs.WriteString(`{"key":"repo suite","kind":"heavy","run_ms":600000,"exit":0}` + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "runs.jsonl"), []byte(runs.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	start(t, sb, "run", "--key", "repo new", "--", "true").wait(t, 5*time.Second)
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("the new job took %s to run at 60%% CPU stall, want at once", d)
	}
	start(t, sb, "run", "--key", "repo suite", "--wait-max", "1s", "--", "true").wait(t, 5*time.Second)
	var waits []gate.Reason
	key := map[string]string{} // by job id
	for _, e := range logged(t, sb) {
		switch e.Event {
		case gate.EventAsk:
			key[e.JobID] = e.Key
		case gate.EventWait:
			waits = append(waits, e.Reason)
			if key[e.JobID] != "repo suite" {
				t.Errorf("%s waited (%s), want only the 10 min job to", key[e.JobID], e.Why)
			}
		}
	}
	if !slices.Equal(waits, []gate.Reason{gate.ReasonCPUFull}) {
		t.Errorf("wait reasons %v, want [cpu_full] for the 10 min job", waits)
	}
}

// stats counts the jobs that counted as short and ran over 1 min, apart
// from the new ones.
func TestStatsRanLong(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	runs := `{"key":"repo gate","kind":"heavy","class":"short","run_ms":90000}
{"key":"repo gate","kind":"heavy","class":"short","run_ms":70000}
{"key":"repo gate","kind":"heavy","class":"short","run_ms":20000}
{"key":"repo new","kind":"heavy","class":"unknown","run_ms":300000}
{"key":"repo suite","kind":"heavy","class":"long","run_ms":1500000}
`
	if err := os.WriteFile(filepath.Join(dir, "runs.jsonl"), []byte(runs), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := sb.Cmd(t, "jobgate", "stats").Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "RAN LONG: 2 short jobs and 1 new job ran over 1m0s"
	if !strings.Contains(string(out), want) {
		t.Errorf("stats printed:\n%s\nwant the line %q", out, want)
	}
	var s gate.Summary
	jout, err := sb.Cmd(t, "jobgate", "stats", "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(jout, &s); err != nil {
		t.Fatal(err)
	}
	if s.ShortRanLong != 2 || s.NewRanLong != 1 {
		t.Errorf("stats --json: short_ran_long %d, new_ran_long %d, want 2 and 1", s.ShortRanLong, s.NewRanLong)
	}
}

func TestRunsOldReadByStatsAndRun(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Historical runs live in runs.jsonl.old after rotation; newer runs in runs.jsonl.
	oldRuns := `{"key":"proj-a suite","kind":"heavy","class":"long","wait_ms":10000,"run_ms":600000}
{"key":"proj-a suite","kind":"heavy","class":"long","wait_ms":20000,"run_ms":600000}
` + strings.Repeat(`{"key":"proj-a fast","kind":"heavy","class":"long","wait_ms":1000,"run_ms":600000}`+"\n", 5)
	curRuns := `{"key":"proj-a gate","kind":"heavy","class":"short","wait_ms":1000,"run_ms":15000}
` + strings.Repeat(`{"key":"proj-a fast","kind":"heavy","class":"short","wait_ms":1000,"run_ms":10000}`+"\n", 20)
	if err := os.WriteFile(filepath.Join(dir, "runs.jsonl.old"), []byte(oldRuns), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runs.jsonl"), []byte(curRuns), 0o600); err != nil {
		t.Fatal(err)
	}

	// stats includes runs from both runs.jsonl.old and runs.jsonl, with .old first.
	jout, err := sb.Cmd(t, "jobgate", "stats", "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var sum gate.Summary
	if err := json.Unmarshal(jout, &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Long.Runs != 7 || sum.Short.Runs != 21 {
		t.Errorf("stats runs: long %d, short %d; want 7 and 21", sum.Long.Runs, sum.Short.Runs)
	}
	if len(sum.Keys) != 3 || sum.Keys[0].Key != "proj-a suite" || sum.Keys[0].Runs != 2 ||
		sum.Keys[1].Key != "proj-a fast" || sum.Keys[1].Runs != 25 ||
		sum.Keys[2].Key != "proj-a gate" || sum.Keys[2].Runs != 1 {
		t.Errorf("stats keys = %+v, want proj-a suite (2), proj-a fast (25), proj-a gate (1)", sum.Keys)
	}

	// run classifies a key whose history is only in runs.jsonl.old as long,
	// and a key with 20 newer short runs in runs.jsonl as short (.old is older).
	for _, tc := range []struct {
		key      string
		class    gate.Class
		expectMS int64
	}{
		{"proj-a suite", gate.Long, 600000},
		{"proj-a fast", gate.Short, 10000},
	} {
		if out, err := sb.Cmd(t, "jobgate", "run", "--key", tc.key, "--", "true").CombinedOutput(); err != nil {
			t.Fatalf("jobgate run %s: %v: %s", tc.key, err, out)
		}
	}
	got := map[string]gate.Event{}
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventAsk {
			got[e.Key] = e
		}
	}
	if e := got["proj-a suite"]; e.Class != gate.Long || e.ExpectMS != 600000 {
		t.Errorf("proj-a suite ask = (%s, %dms), want (long, 600000ms)", e.Class, e.ExpectMS)
	}
	if e := got["proj-a fast"]; e.Class != gate.Short || e.ExpectMS != 10000 {
		t.Errorf("proj-a fast ask = (%s, %dms), want (short, 10000ms)", e.Class, e.ExpectMS)
	}
}

// Without /proc/pressure/cpu, low memory in /proc/meminfo still holds a job.
// Without MemAvailable in /proc/meminfo, a job does not stall on low memory.
// In both cases the start event and jobgate log leave load out rather than
// reporting the unread half as 0.
func TestPartialProcRead(t *testing.T) {
	t.Parallel()
	assertNoStartLoad := func(t *testing.T, sb *tmuxtest.Sandbox, events []gate.Event) {
		t.Helper()
		var sawStart bool
		for _, e := range events {
			if e.Event == gate.EventStart {
				sawStart = true
				if e.Load != nil {
					t.Errorf("start event logged partial load %+v, want nil", e.Load)
				}
			}
		}
		if !sawStart {
			t.Error("no start event logged")
		}
		out, err := sb.Cmd(t, "jobgate", "log").Output()
		if err != nil {
			t.Fatalf("jobgate log: %v", err)
		}
		if strings.Contains(string(out), "CPU stall") || strings.Contains(string(out), "MiB free") {
			t.Errorf("jobgate log printed partial load:\n%s", out)
		}
	}

	t.Run("low memory still holds without PSI", func(t *testing.T) {
		t.Parallel()
		sb := sandbox(t)
		proc := filepath.Join(sb.Dir, "proc-no-psi")
		if err := os.MkdirAll(proc, 0o700); err != nil {
			t.Fatal(err)
		}
		meminfo := "MemTotal: 60000000 kB\nMemAvailable: 2000000 kB\n"
		if err := os.WriteFile(filepath.Join(proc, "meminfo"), []byte(meminfo), 0o600); err != nil {
			t.Fatal(err)
		}
		sb.Setenv(procEnv, proc)
		start(t, sb, "run", "--wait-max", "1s", "--", "true").wait(t, 5*time.Second)
		events := logged(t, sb)
		var waits []gate.Reason
		for _, e := range events {
			if e.Event == gate.EventWait {
				waits = append(waits, e.Reason)
			}
		}
		if !slices.Equal(waits, []gate.Reason{gate.ReasonMemLow}) {
			t.Errorf("wait reasons %v, want [mem_low]", waits)
		}
		assertNoStartLoad(t, sb, events)
	})

	t.Run("missing MemAvailable does not stall on low memory", func(t *testing.T) {
		t.Parallel()
		sb := sandbox(t)
		proc := quietProc(t, sb.Dir)
		meminfo := "MemTotal: 60000000 kB\nMemFree: 30000000 kB\n"
		if err := os.WriteFile(filepath.Join(proc, "meminfo"), []byte(meminfo), 0o600); err != nil {
			t.Fatal(err)
		}
		sb.Setenv(procEnv, proc)
		start(t, sb, "run", "--wait-max", "2s", "--", "true").wait(t, 5*time.Second)
		events := logged(t, sb)
		for _, e := range events {
			if e.Event == gate.EventWait {
				t.Errorf("job waited (%s: %s), want immediate start when MemAvailable is missing", e.Reason, e.Why)
			}
		}
		assertNoStartLoad(t, sb, events)
	})
}

func TestCapOffDetailRoundsToSeconds(t *testing.T) {
	t.Parallel()
	got := detail(gate.Event{
		Event: gate.EventCapOff, OffReason: gate.OffEnd,
		Boxes: []string{"agent-2.scope"}, LengthMS: 61_600, ThrottledMS: 1_400,
	})
	if want := "end after 1m2s, 1 box throttled 1s"; got != want {
		t.Errorf("detail = %q, want %q", got, want)
	}
}
