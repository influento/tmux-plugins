package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// userService is the user's systemd service in the fake cgroup tree.
const userService = "/user.slice/user-1000.slice/user@1000.service"

// uncapped is a box's cpu.max with no cap: systemd's default.
const uncapped = "max 100000"

// boxTree is a fake cgroup tree with the agents' boxes, and a proc folder
// for each box that a jobgate run in it reads as its own.
type boxTree struct {
	root  string            // the cgroup root
	slice string            // agents.slice in it
	procs map[string]string // by box: a proc folder whose self is in it
}

func newBoxTree(t *testing.T, sb *tmuxtest.Sandbox, boxes ...string) boxTree {
	t.Helper()
	b := boxTree{root: filepath.Join(sb.Dir, "cgroup"), procs: map[string]string{}}
	b.slice = filepath.Join(b.root, userService, "agents.slice")
	for _, box := range boxes {
		dir := filepath.Join(b.slice, box)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			"cpu.max":  uncapped + "\n",
			"cpu.stat": "usage_usec 100\nnr_periods 0\nnr_throttled 0\nthrottled_usec 0\n",
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		proc := quietProc(t, filepath.Join(sb.Dir, "in-"+box))
		self := filepath.Join(proc, "self")
		if err := os.MkdirAll(self, 0o700); err != nil {
			t.Fatal(err)
		}
		cg := "0::" + userService + "/agents.slice/" + box + "\n"
		if err := os.WriteFile(filepath.Join(self, "cgroup"), []byte(cg), 0o600); err != nil {
			t.Fatal(err)
		}
		b.procs[box] = proc
	}
	sb.Setenv(cgroupEnv, b.root)
	return b
}

// in starts jobgate with args as a run in box.
func (b boxTree) in(t *testing.T, sb *tmuxtest.Sandbox, box string, args ...string) *job {
	t.Helper()
	c := sb.Cmd(t, "jobgate", args...)
	c.Env = append(without(c, procEnv).Env, procEnv+"="+b.procs[box])
	return startCmd(t, c)
}

func (b boxTree) cpuMax(t *testing.T, box string) string {
	t.Helper()
	v, err := os.ReadFile(filepath.Join(b.slice, box, "cpu.max"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(v))
}

// An exclusive run starts at once beside a running heavy job in another
// box, caps every other agent's box and not its own, and removes the caps
// at its end.
func TestSampleCapsOtherBoxes(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope", "agent-3.scope")
	hBegan, xBegan, seen := filepath.Join(sb.Dir, "h"), filepath.Join(sb.Dir, "x"), filepath.Join(sb.Dir, "seen")
	h := b.in(t, sb, "agent-2.scope", "run", "--", "sh", "-c", "touch "+hBegan+"; sleep 2")
	tmuxtest.WaitFor(t, 3*time.Second, "the heavy command", exists(hBegan))
	asked := time.Now()
	read := "cat " + strings.Join([]string{
		filepath.Join(b.slice, "agent-1.scope", "cpu.max"),
		filepath.Join(b.slice, "agent-2.scope", "cpu.max"),
		filepath.Join(b.slice, "agent-3.scope", "cpu.max"),
	}, " ") + " > " + seen
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c", "touch "+xBegan+"; "+read)
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(xBegan))
	if d := time.Since(asked); d > time.Second {
		t.Errorf("the exclusive run began %v after it was asked, beside a heavy job in another box: want at once", d)
	}
	if h.ended() {
		t.Fatal("the heavy job ended before the exclusive began: the test shows nothing")
	}
	x.wait(t, 5*time.Second)
	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{uncapped, gate.CapValue, gate.CapValue}
	if lines := strings.Split(strings.TrimSpace(string(got)), "\n"); !slices.Equal(lines, want) {
		t.Errorf("cpu.max of agent-1 (its own), 2 and 3 during the sample: %q, want %q", lines, want)
	}
	for _, box := range []string{"agent-1.scope", "agent-2.scope", "agent-3.scope"} {
		if v := b.cpuMax(t, box); v != uncapped {
			t.Errorf("%s's cpu.max after the sample: %q, want %q", box, v, uncapped)
		}
	}
	h.wait(t, 5*time.Second)
}

// A heavy job asked during a sample starts at the sample's end, and at
// most --max after its ask.
func TestHeavyStartsAtSampleEnd(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	xBegan, xEnd := filepath.Join(sb.Dir, "x"), filepath.Join(sb.Dir, "xend")
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c", "touch "+xBegan+"; sleep 1; touch "+xEnd)
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(xBegan))
	h := b.in(t, sb, "agent-2.scope", "run", "--", "sh", "-c", "test -e "+xEnd+" && echo after")
	if out, _ := h.wait(t, 5*time.Second); out != "after" {
		t.Errorf("heavy job printed %q, want after: it ran during the sample", out)
	}
	x.wait(t, 5*time.Second)

	// A sample past its --max lets the heavy job go.
	xBegan2 := filepath.Join(sb.Dir, "x2")
	x2 := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--max", "1s", "--", "sh", "-c", "touch "+xBegan2+"; sleep 3")
	tmuxtest.WaitFor(t, 3*time.Second, "the second exclusive command", exists(xBegan2))
	asked := time.Now()
	b.in(t, sb, "agent-2.scope", "run", "--", "true").wait(t, 5*time.Second)
	if d := time.Since(asked); d > 1500*time.Millisecond {
		t.Errorf("heavy job ended %v after its ask, during a sample with --max 1s: want at most --max", d)
	}
	if x2.ended() {
		t.Error("the sample's command ended before its --max: the test shows nothing")
	}
	if v := b.cpuMax(t, "agent-2.scope"); v != uncapped {
		t.Errorf("agent-2's cpu.max after the sample's --max: %q, want %q", v, uncapped)
	}
	x2.wait(t, 5*time.Second)
}

// After a sample that held a job, the next exclusive run waits a gap as
// long as that sample; after one that held and throttled nothing, it
// starts at once.
func TestGapAfterSample(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	sample := func(name string) {
		began := filepath.Join(sb.Dir, name)
		b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1").wait(t, 5*time.Second)
	}
	// A sample that held nothing and throttled nothing: no gap.
	sample("s1")
	asked := time.Now()
	b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "true").wait(t, 5*time.Second)
	if d := time.Since(asked); d > 700*time.Millisecond {
		t.Errorf("an exclusive run after a sample that held nothing took %v: want at once", d)
	}
	// A sample that held a job: a gap of its length, 1 s.
	began := filepath.Join(sb.Dir, "s2")
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1")
	tmuxtest.WaitFor(t, 3*time.Second, "the second sample", exists(began))
	b.in(t, sb, "agent-2.scope", "run", "--", "true").wait(t, 5*time.Second)
	x.wait(t, 5*time.Second)
	asked = time.Now()
	b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "true").wait(t, 5*time.Second)
	if d := time.Since(asked); d < 700*time.Millisecond {
		t.Errorf("an exclusive run after a 1 s sample that held a job took %v: want a gap of about 1 s", d)
	}
	var gaps int
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventWait && e.Reason == gate.ReasonGap {
			gaps++
		}
	}
	if gaps != 1 {
		t.Errorf("%d waits for a gap, want 1", gaps)
	}
}

// After the holder of a sample is killed with SIGKILL, the caps are gone
// within 10 s, and the cap_off line says recovered.
func TestKilledSampleUncaps(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	began := filepath.Join(sb.Dir, "began")
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	if v := b.cpuMax(t, "agent-2.scope"); v != gate.CapValue {
		t.Fatalf("agent-2's cpu.max during the sample: %q, want %q", v, gate.CapValue)
	}
	if err := x.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	// The caps are lifted before the line is written.
	var off gate.Event
	tmuxtest.WaitFor(t, 10*time.Second, "the cap_off line", func() bool {
		events := logged(t, sb)
		i := slices.IndexFunc(events, func(e gate.Event) bool { return e.Event == gate.EventCapOff })
		if i >= 0 {
			off = events[i]
		}
		return i >= 0
	})
	if off.OffReason != gate.OffRecovered {
		t.Errorf("cap_off says %q, want %q", off.OffReason, gate.OffRecovered)
	}
	if v := b.cpuMax(t, "agent-2.scope"); v != uncapped {
		t.Errorf("agent-2's cpu.max after cap_off: %q, want %q", v, uncapped)
	}
}

// systemdMoves is a busctl that answers as systemd does, and shows the
// process it was asked to move ($14) in its new scope ($8).
const systemdMoves = "#!/bin/sh\n" + tmuxtest.RecordCall + `
mkdir -p "$` + procEnv + `/${14}"
echo "0::/app.slice/$8" > "$` + procEnv + `/${14}/cgroup"
echo 'o "/org/freedesktop/systemd1/job/1"'
`

// A sample's guard leaves the box of its holder, whose kill stops every
// process in it, and then still lifts the caps of a holder that died.
func TestGuardLeavesTheBox(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	sb.Stub(t, "busctl", systemdMoves)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	began := filepath.Join(sb.Dir, "began")
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	tmuxtest.WaitFor(t, 3*time.Second, "a call to systemd", func() bool { return len(sb.Calls("busctl")) > 0 })
	args := sb.Calls("busctl")[0].Args
	i := slices.Index(args, "PIDs")
	if i < 0 || len(args) < i+7 {
		t.Fatalf("busctl got %q, want a scope with a process in it", args)
	}
	pid, slice := args[i+3], args[i+6]
	cmdline, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cmdline), "\x00guard\x00") || slice != "app.slice" {
		t.Errorf("moved %q to %s, want the guard to app.slice", cmdline, slice)
	}
	if err := x.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the caps to go", func() bool {
		return b.cpuMax(t, "agent-2.scope") == uncapped
	})
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventError {
			t.Errorf("error at %q: %s", e.Where, e.Err)
		}
	}
}

// stats counts the samples: their lengths, the boxes they capped and how
// long those waited under the caps, the gaps waited, and the caps lifted
// for a holder that died.
func TestStatsSamples(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	events := `{"event":"cap_off","job_id":"a","off_reason":"end","boxes":["agent-2.scope","agent-3.scope"],"length_ms":60000,"throttled_ms":4000,"held":true}
{"event":"cap_off","job_id":"b","off_reason":"released","boxes":["agent-2.scope"],"length_ms":120000}
{"event":"cap_off","job_id":"c","off_reason":"recovered","boxes":["agent-2.scope"],"length_ms":30000,"throttled_ms":1000}
{"event":"wait","job_id":"d","reason_code":"gap","why":"a gap"}
`
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := sb.Cmd(t, "jobgate", "stats").Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "SAMPLES: 3, length p50 1m0s, worst 2m0s; 4 boxes capped, throttled 5s; 1 held a job; 1 gap waited; 1 recovered"
	if !strings.Contains(string(out), want) {
		t.Errorf("stats printed:\n%s\nwant the line %q", out, want)
	}
}

// A sample whose command cannot start lifts its caps at once, as an end.
func TestMissingCommandUncaps(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	if _, code := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "no-such-command-here").wait(t, 5*time.Second); code != 127 {
		t.Errorf("exit %d, want 127", code)
	}
	if v := b.cpuMax(t, "agent-2.scope"); v != uncapped {
		t.Errorf("agent-2's cpu.max once the run exited: %q, want %q", v, uncapped)
	}
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventCapOff && e.OffReason != gate.OffEnd {
			t.Errorf("cap_off says %q, want %q", e.OffReason, gate.OffEnd)
		}
	}
}

// A sample past its --max lifts its caps before it says it is released: a
// decision in between would take the released holder for a dead one, and
// log the caps' end as recovered.
func TestReleaseUncapsFirst(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	jobs := filepath.Join(sb.RuntimeDir, "jobgate")
	began := filepath.Join(sb.Dir, "began")
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--max", "300ms", "--", "sh", "-c", "touch "+began+"; sleep 2")
	tmuxtest.WaitFor(t, 3*time.Second, "the sample", exists(began))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, filepath.Join(jobs, "gate.lock"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond) // past the --max, with the lock held: the release waits for it
	_, capped := os.Stat(filepath.Join(jobs, "gate.caps"))
	var state gate.State
	for _, j := range status(t, sb) {
		if j.Kind == gate.Exclusive {
			state = j.State
		}
	}
	unlock()
	if capped == nil && state != gate.Running {
		t.Errorf("the holder is %s while its caps are on: want running until they are off", state)
	}
	x.wait(t, 5*time.Second)
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventCapOff && e.OffReason != gate.OffReleased {
			t.Errorf("cap_off says %q, want %q", e.OffReason, gate.OffReleased)
		}
	}
}

// A sample that ends while another process holds the decision lock past the
// lock's timeout changes nothing without it: its caps and their record stay,
// and the guard tries again until it gets the lock and lifts them, once.
func TestStuckLockLeavesCapsToGuard(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	jobs := filepath.Join(sb.RuntimeDir, "jobgate")
	began, end := filepath.Join(sb.Dir, "began"), filepath.Join(sb.Dir, "end")
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c",
		"touch "+began+"; until test -e "+end+"; do sleep 0.05; done")
	tmuxtest.WaitFor(t, 3*time.Second, "the sample", exists(began))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, filepath.Join(jobs, "gate.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { unlock() }()
	if err := os.WriteFile(end, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	failed := func(where string) func() bool {
		return func() bool {
			return slices.ContainsFunc(logged(t, sb), func(e gate.Event) bool {
				return e.Event == gate.EventError && e.Where == where
			})
		}
	}
	x.wait(t, 5*time.Second)
	if !failed("uncap")() {
		t.Error("the holder logged no error for the lock it did not get")
	}
	if v := b.cpuMax(t, "agent-2.scope"); v != gate.CapValue {
		t.Errorf("agent-2's cpu.max with the lock held by another: %q, want %q", v, gate.CapValue)
	}
	if !exists(filepath.Join(jobs, "gate.caps"))() {
		t.Error("the caps' record went with the lock held by another")
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the guard's first try to time out", failed("guard"))
	unlock()
	unlock = func() {}
	var offs []gate.OffReason
	tmuxtest.WaitFor(t, 5*time.Second, "the cap_off line", func() bool {
		offs = nil
		for _, e := range logged(t, sb) {
			if e.Event == gate.EventCapOff {
				offs = append(offs, e.OffReason)
			}
		}
		return len(offs) > 0
	})
	if want := []gate.OffReason{gate.OffRecovered}; !slices.Equal(offs, want) {
		t.Errorf("cap_off lines say %q, want %q", offs, want)
	}
	if v := b.cpuMax(t, "agent-2.scope"); v != uncapped {
		t.Errorf("agent-2's cpu.max once the lock was free: %q, want %q", v, uncapped)
	}
}

// An exclusive run that cannot mark itself running does not run and caps
// nothing: the other jobs would start beside it, and take its caps for a
// dead holder's.
func TestExclusiveRefusesUnmarked(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	began, end := filepath.Join(sb.Dir, "began"), filepath.Join(sb.Dir, "end")
	h := b.in(t, sb, "agent-1.scope", "run", "--", "sh", "-c",
		"touch "+began+"; until test -e "+end+"; do sleep 0.05; done")
	tmuxtest.WaitFor(t, 3*time.Second, "the heavy command", exists(began))
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "echo", "RAN")
	id := waiting(t, sb, gate.Exclusive).ID
	// A folder where the job's next write goes makes that write fail.
	if err := os.Mkdir(filepath.Join(sb.RuntimeDir, "jobgate", id+".json.tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(end, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h.wait(t, 5*time.Second)
	out, code := x.wait(t, 5*time.Second)
	if code != exitNoExclusive || strings.Contains(out, "RAN") || !strings.Contains(out, id+".json") {
		t.Errorf("exclusive: %q, exit %d; want exit %d naming its file, the command not run", out, code, exitNoExclusive)
	}
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventCapOn {
			t.Errorf("capped %q for a job not marked running", e.Boxes)
		}
	}
}

// A sample that cannot cap a box runs, caps the others, and says on stderr
// that its times may be off.
func TestSampleWarnsOfUncappedBox(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope", "agent-3.scope")
	bad := filepath.Join(b.slice, "agent-2.scope", "cpu.max")
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(bad, 0o700); err != nil { // a folder: neither read nor written
		t.Fatal(err)
	}
	out, code := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--",
		"cat", filepath.Join(b.slice, "agent-3.scope", "cpu.max")).wait(t, 5*time.Second)
	if code != 0 || !strings.Contains(out, gate.CapValue) {
		t.Errorf("sample: %q, exit %d; want exit 0 with agent-3 at %q", out, code, gate.CapValue)
	}
	if !strings.Contains(out, "jobgate: ") || !strings.Contains(out, bad) {
		t.Errorf("sample printed %q, want a warning that names %s", out, bad)
	}
}

// Retrying a kept gate.caps record while cpu.max remains unwritable emits
// cap_off only once (when first ended) and does not log the same retry
// error on every poll.
func TestUncapRetryEmitsCapOffOnceAndDedupsError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt := filepath.Join(dir, "runtime")
	state := filepath.Join(dir, "state")
	slice := filepath.Join(dir, "cgroup", userService, "agents.slice")
	box := filepath.Join(slice, "agent-2.scope")
	if err := os.MkdirAll(box, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"cpu.max":  uncapped + "\n",
		"cpu.stat": "throttled_usec 0\n",
	} {
		if err := os.WriteFile(filepath.Join(box, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	newApp := func() *App {
		return &App{
			Getenv: func(k string) string {
				switch k {
				case "XDG_RUNTIME_DIR":
					return rt
				case "XDG_STATE_HOME":
					return state
				}
				return ""
			},
		}
	}
	a := newApp()
	if err := os.MkdirAll(a.dir().Path, 0o700); err != nil {
		t.Fatal(err)
	}
	caps, err := a.dir().Cap(gate.Boxes{Slice: slice}, gate.Job{ID: "j1", Name: "bench"}, "agent-1.scope", time.Now())
	if err != nil {
		t.Fatalf("Cap: %v", err)
	}
	cpuMax := filepath.Join(box, "cpu.max")
	if err := os.Chmod(cpuMax, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cpuMax, 0o600) })

	// First uncap fails, records sample, emits cap_off once, and logs the error.
	a.uncapNow(caps, gate.OffEnd)

	// Repeated recoverCaps polls on the same App and on a separate waiting App
	// must not emit extra cap_off events or repeat the same retry error.
	for range 5 {
		_ = a.recoverCaps(nil, nil, gate.Boxes{Slice: slice})
	}
	waiter := newApp()
	for range 5 {
		_ = waiter.recoverCaps(nil, nil, gate.Boxes{Slice: slice})
	}

	// Once writable again, recoverCaps restores cpu.max and removes gate.caps
	// without emitting another cap_off.
	if err := os.Chmod(cpuMax, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := waiter.recoverCaps(nil, nil, gate.Boxes{Slice: slice}); err != nil {
		t.Fatalf("recoverCaps after chmod: %v", err)
	}

	got, err := os.ReadFile(cpuMax)
	if err != nil {
		t.Fatal(err)
	}
	if v := strings.TrimSpace(string(got)); v != uncapped {
		t.Errorf("cpu.max after recovery = %q, want %q", v, uncapped)
	}
	if _, ok, err := a.dir().ReadCaps(); err != nil || ok {
		t.Errorf("ReadCaps after recovery: ok=%v err=%v, want ok=false", ok, err)
	}

	events, err := gate.ReadEvents(filepath.Join(state, "jobgate", "events.jsonl"))
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	var capOffs, uncapErrs int
	for _, e := range events {
		if e.Event == gate.EventCapOff {
			capOffs++
			if e.OffReason != gate.OffEnd {
				t.Errorf("cap_off reason = %q, want %q", e.OffReason, gate.OffEnd)
			}
		}
		if e.Event == gate.EventError && e.Where == "uncap" {
			uncapErrs++
		}
	}
	if capOffs != 1 {
		t.Errorf("cap_off events = %d, want 1", capOffs)
	}
	// One from the initial uncap on a, one from the first retry on waiter;
	// none from the 9 repeated retry polls.
	if uncapErrs != 2 {
		t.Errorf("uncap error events = %d, want 2 (initial + first waiter retry)", uncapErrs)
	}
}
