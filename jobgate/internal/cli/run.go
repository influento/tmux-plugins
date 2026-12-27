package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/influento/tmux-plugins/internal/agentbox"
	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

const (
	// pollEvery is how often a waiting job looks again.
	pollEvery = 200 * time.Millisecond
	// lockWait is how long a decision waits for the lock before the job
	// runs anyway: a stuck lock must not hold every job.
	lockWait = 2 * time.Second
	// callTimeout bounds each tmux and tmux-agent call.
	callTimeout = 5 * time.Second
	// heavyNice is a heavy job's priority.
	heavyNice = "19"
	// labelSource is the tmux-agent source of the wait's label.
	labelSource = "jobgate"
	// labelMax is the longest label text tmux-agent report takes
	// (attention.MaxLabelText); it refuses a longer one.
	labelMax = 64
	// exitNotFound is a shell's exit code for a command it cannot find.
	exitNotFound = 127
	// jobEnv names, in a job's command, the job it runs in: a jobgate run
	// inside it is part of it.
	jobEnv = "JOBGATE_JOB"
	// sampleMax is an exclusive run's default --max: one sample of a
	// measurement, not the whole of it.
	sampleMax = 2 * time.Minute
	// guardEvery is how often a sample's guard looks whether its holder
	// still lives.
	guardEvery = 500 * time.Millisecond
	// guardGiveUp is how long a guard's looks may fail in a row before it
	// ends: the next decision that can read the folder lifts the caps.
	guardGiveUp = 10 * time.Minute
	// detachTimeout bounds the guard's move out of its holder's box: past
	// it the guard works from inside.
	detachTimeout = 2 * time.Second
)

func (a *App) run(args []string) int {
	fs := a.flags("run")
	exclusive := fs.Bool("exclusive", false, "run alone, for a precise measurement")
	maxRun := fs.Duration("max", sampleMax, "an exclusive run (one sample) holds back other jobs at most this long")
	waitMax := fs.Duration("wait-max", 30*time.Minute, "run anyway after waiting this long")
	key := fs.String("key", "", "what the job's run times are kept under (default: the repository and the command)")
	if code, ok := a.parse(fs, args); !ok {
		return code
	}
	cmd := fs.Args()
	if len(cmd) == 0 {
		fmt.Fprintln(a.Stderr, "jobgate run: no command")
		return 2
	}
	kind := gate.Heavy
	if *exclusive {
		kind = gate.Exclusive
	}
	if *key == "" {
		*key = repoKey(cmd)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)

	nested, nestErr := a.inJob()
	if nested {
		return a.exec(gate.Job{Cmd: cmd}, nil, false, 0, sigs).code
	}
	job, boxes := a.newJob(kind, *key, cmd, *waitMax)
	a.emit(gate.Event{
		Event: gate.EventAsk, JobID: job.ID, Key: job.Key, Kind: kind, Class: job.Class,
		ExpectMS: job.Expect.Milliseconds(), Window: job.Name, Pane: job.Pane, Box: job.Box, Boxed: new(job.Box != ""),
	})
	if nestErr != nil && kind == gate.Exclusive {
		// The job it would wait for may be its own parent, and --wait-max
		// does not end that wait.
		return a.noExclusive(job.ID, nestErr)
	}
	lease, err := a.dir().Join(job)
	if err != nil && kind == gate.Exclusive {
		return a.noExclusive(job.ID, err)
	}
	if err != nil {
		a.failOpen(job.ID, err)
		a.emit(gate.Event{Event: gate.EventStart, JobID: job.ID})
		return a.ended(job, newRecord(job), job.Asked, a.exec(job, nil, true, 0, sigs))
	}
	defer lease.Leave()
	return a.runJoined(job, lease, boxes, *maxRun, sigs)
}

// newJob is the waiting job of a command asked for now, with the agents'
// boxes around it. What it cannot read is logged and holds no job back.
func (a *App) newJob(kind gate.Kind, key string, cmd []string, waitMax time.Duration) (gate.Job, gate.Boxes) {
	runs, err := a.runs()
	if err != nil {
		a.fail("", "read runs", err)
	}
	class, expect := gate.Classify(runs, key)
	now := time.Now()
	self, err := agentbox.CgroupOf(a.Proc, "self")
	if err != nil {
		a.logf("read the box: %v", err)
	}
	return gate.Job{
		ID: fmt.Sprintf("%d-%d", os.Getpid(), now.UnixNano()), PID: os.Getpid(),
		Kind: kind, State: gate.Waiting, Key: key, Cmd: cmd,
		Name: a.name(cmd), Pane: a.Getenv("TMUX_PANE"), Asked: now,
		Expect: expect, Class: class, WaitMax: waitMax, Box: agentbox.InCgroup(self),
	}, gate.FindBoxes(a.Cgroup, self)
}

// newRecord is the job's run record before its wait and its run.
func newRecord(job gate.Job) gate.Run {
	return gate.Run{Key: job.Key, Kind: job.Kind, Asked: job.Asked, Class: job.Class, ExpectMS: job.Expect.Milliseconds()}
}

// runJoined waits until the job may start, runs its command and returns
// the exit code.
func (a *App) runJoined(job gate.Job, lease *gate.Lease, boxes gate.Boxes, maxRun time.Duration, sigs <-chan os.Signal) int {
	w := a.wait(&job, lease, boxes, sigs)
	if w.err != nil {
		return a.noExclusive(job.ID, w.err)
	}
	if w.sig != 0 {
		code := 128 + int(w.sig)
		a.emit(gate.Event{Event: gate.EventEnd, JobID: job.ID, Exit: new(code), WaitedMS: time.Since(job.Asked).Milliseconds()})
		return code
	}
	start := time.Now()
	rec := newRecord(job)
	rec.Why, rec.Forced = w.verdict.Why, w.verdict.Forced
	rec.WaitMS = start.Sub(job.Asked).Milliseconds()
	ev := gate.Event{
		Event: gate.EventStart, JobID: job.ID, WaitedMS: rec.WaitMS,
		Load: gate.Seen(w.load), Running: new(w.running), Forced: w.verdict.Forced,
	}
	if w.verdict.Forced {
		ev.Reason, ev.Why = w.verdict.Reason, w.verdict.Why
	}
	a.emit(ev)
	return a.ended(job, rec, start, a.exec(job, lease, job.Kind == gate.Heavy, maxRun, sigs))
}

// ended writes the run's record and its end event, and returns its exit
// code.
func (a *App) ended(job gate.Job, rec gate.Run, start time.Time, x execResult) int {
	rec.RunMS = time.Since(start).Milliseconds()
	rec.Exit, rec.Released = x.code, x.released
	if b, err := json.Marshal(rec); err == nil {
		a.appendState(runsName, runsLimit, string(b))
	}
	a.emit(gate.Event{
		Event: gate.EventEnd, JobID: job.ID, RunMS: rec.RunMS, Exit: new(x.code),
		CPUMS: x.cpu.Milliseconds(), Released: x.released, Forced: rec.Forced,
	})
	return x.code
}

// exitNoExclusive is an exclusive run's exit when it cannot see the other
// jobs: run beside them, a measurement would give wrong times and exit 0.
const exitNoExclusive = 1

func (a *App) noExclusive(id string, err error) int {
	fmt.Fprintf(a.Stderr, "jobgate: %v; an exclusive run needs the other jobs, so it does not run\n", err)
	a.fail(id, "exclusive without the other jobs", err)
	a.emit(gate.Event{Event: gate.EventEnd, JobID: id, Exit: new(exitNoExclusive)})
	return exitNoExclusive
}

// failOpen tells why the job runs without a place among the others.
func (a *App) failOpen(id string, err error) {
	fmt.Fprintf(a.Stderr, "jobgate: %v; running now\n", err)
	a.fail(id, "run without a place", err)
}

// waited is how a wait ended: a signal, an error (an exclusive job's), or
// the job running, with the decision that let it and what it saw.
type waited struct {
	sig syscall.Signal
	err error
	// verdict is the last reason it waited for; Forced when it ran anyway.
	verdict gate.Verdict
	load    *gate.Load
	running int
}

// wait waits until the job may start, its longest wait is over, or a
// signal comes. The job is running in its file when wait returns without a
// signal or an error. Each change of the reason it waits for is an event.
func (a *App) wait(job *gate.Job, lease *gate.Lease, boxes gate.Boxes, sigs <-chan os.Signal) waited {
	shown := false
	defer func() {
		if shown {
			a.report(job.ID, job.Pane, "--clear")
		}
	}()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	labelTTL := max(job.WaitMax, 0) + time.Minute
	var labelled time.Time
	var last gate.Verdict
	var lastMachineErr, lastUnread string
	for {
		v, seen, err := a.decide(job, lease, boxes)
		if err != nil {
			return waited{err: err}
		}
		if seen.machineErr != nil && seen.machineErr.Error() != lastMachineErr {
			lastMachineErr = seen.machineErr.Error()
			a.fail(job.ID, "read the machine", seen.machineErr)
		}
		if seen.unread != nil && seen.unread.Error() != lastUnread {
			lastUnread = seen.unread.Error()
			a.fail(job.ID, "read the jobs", seen.unread)
		}
		if v.Start {
			if v.Forced {
				a.logf("%s %s", job.Name, v.Why)
			} else {
				v.Reason, v.Why = last.Reason, last.Why
			}
			return waited{verdict: v, load: seen.load, running: seen.running}
		}
		reasonChanged := v.Reason != job.Reason
		holderChanged := v.Why != job.Why && (v.Reason == gate.ReasonExclusive || v.Reason == gate.ReasonRunning)
		if reasonChanged || holderChanged {
			job.Why, job.Reason = v.Why, v.Reason
			if err := lease.Update(*job); err != nil {
				a.fail(job.ID, "update the job", err)
			}
		}
		// WaitMax does not end every wait, so the label is renewed before
		// its time is over.
		if reasonChanged || holderChanged || time.Since(labelled) >= labelTTL/2 {
			labelled = time.Now()
			shown = a.report(job.ID, job.Pane, "--text", fit("waiting for resources: "+job.Why, labelMax),
				"--ttl", labelTTL.String()) || shown
		}
		if reasonChanged {
			a.emit(gate.Event{Event: gate.EventWait, JobID: job.ID, Reason: v.Reason, Why: v.Why})
		}
		last = v
		select {
		case s := <-sigs:
			sig, ok := s.(syscall.Signal)
			if !ok {
				sig = syscall.SIGTERM
			}
			return waited{sig: sig, verdict: last}
		case <-tick.C:
		}
	}
}

// seen is what a decision read: the machine, and how many jobs ran;
// machineErr is why it could not read the machine, unread why it could not
// read some of the jobs.
type seen struct {
	load       *gate.Load
	running    int
	machineErr error
	unread     error
}

// decide says whether the job may start now, and if so marks it running
// before the lock goes, so the next decision counts it. What it cannot
// read holds no heavy job back. An exclusive job gets the error, also for
// one job it cannot read: that one may run, and spoil the measurement. It
// also gets the error when it cannot be marked running: the others would
// start beside it, and lift its caps as a dead holder's.
func (a *App) decide(job *gate.Job, lease *gate.Lease, boxes gate.Boxes) (gate.Verdict, seen, error) {
	d := a.dir()
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, d.LockPath())
	if err == nil {
		defer unlock()
	}
	var jobs []gate.Job
	var unread []gate.Unread
	if err == nil {
		jobs, unread, err = d.Jobs()
	}
	if err == nil && job.Kind == gate.Exclusive {
		err = unreadErr(unread)
	}
	if err != nil {
		if job.Kind == gate.Exclusive {
			return gate.Verdict{}, seen{}, err
		}
		a.fail(job.ID, "decide", err)
		if err := a.started(job, lease); err != nil {
			a.fail(job.ID, "update the job", err)
		}
		return gate.Verdict{Start: true}, seen{}, nil
	}
	s := seen{unread: unreadErr(unread)}
	l, err := (gate.Machine{Proc: a.Proc}).Read()
	var viewLoad *gate.Load
	if err != nil {
		s.machineErr = err
		if l != (gate.Load{}) {
			// Enforce whichever half was read, but leave load out of the
			// start event so the unread half is not logged as 0.
			viewLoad = &l
		}
	} else {
		s.load = &l
		viewLoad = &l
	}
	for _, j := range jobs {
		if j.ID != job.ID && j.State != gate.Waiting {
			s.running++
		}
	}
	if err := a.recoverCaps(jobs, unread, boxes); err != nil {
		a.fail("", "read the caps", err)
	}
	view := gate.View{Jobs: jobs, Load: viewLoad, Boxed: boxes.Slice != ""}
	if last, ok, err := d.LastSample(); err != nil {
		a.fail(job.ID, "read the last sample", err)
	} else if ok {
		view.Last = &last
	}
	now := time.Now()
	v := gate.Decide(*job, view, a.Limits, now)
	if !v.Start && v.By != "" {
		if err := d.MarkHeld(v.By); err != nil {
			a.fail(job.ID, "mark the sample held", err)
		}
	}
	if v.Start {
		if err := a.started(job, lease); err != nil {
			if job.Kind == gate.Exclusive {
				return gate.Verdict{}, seen{}, err
			}
			a.fail(job.ID, "update the job", err)
		}
		if job.Kind == gate.Exclusive && view.Boxed {
			a.capOthers(*job, boxes, now)
		}
	}
	return v, s, nil
}

// capOthers caps every other agent's box for the job's sample, and starts
// the guard that lifts the caps if the job dies. Run it under the
// decision lock.
func (a *App) capOthers(job gate.Job, boxes gate.Boxes, now time.Time) {
	caps, err := a.dir().Cap(boxes, job, job.Box, now)
	if err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: cap the other agents' boxes: %v; the measurement may be off\n", err)
		a.fail(job.ID, "cap the boxes", err)
	}
	if caps.Holder == "" {
		return // no record, so no cap went on: nothing to log or guard
	}
	a.emit(gate.Event{Event: gate.EventCapOn, JobID: job.ID, Boxes: caps.BoxNames()})
	exe, err := os.Executable()
	if err != nil {
		a.fail(job.ID, "start the guard", err)
		return
	}
	g := exec.CommandContext(context.Background(), exe, "guard", job.ID)
	g.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // a kill of the holder's process group must not reach it
	if err := g.Start(); err != nil {
		a.fail(job.ID, "start the guard", err)
		return
	}
	_ = g.Process.Release() // it outlives the holder; nothing waits on it
}

// endSample lifts the caps of the holder's own sample, if they are still
// its own, under the decision lock, and logs the sample's end. Without the
// lock it changes nothing: it would race the decisions that write the same
// files. The caps are then the guard's to lift, or the next decision's, as
// they are when their record cannot be read.
func (a *App) endSample(holder string, why gate.OffReason) {
	d := a.dir()
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, d.LockPath())
	if err != nil {
		a.fail(holder, "uncap", err)
		return
	}
	defer unlock()
	caps, ok, err := d.ReadCaps()
	if err != nil {
		a.fail(holder, "uncap", err)
		return
	}
	if ok && caps.Holder == holder {
		a.uncapNow(caps, why)
	}
}

// uncapNow lifts caps and logs it. Run it under the decision lock.
func (a *App) uncapNow(caps gate.Caps, why gate.OffReason) {
	s, err := a.dir().Uncap(caps, time.Now())
	if err != nil {
		if !caps.Ended || err.Error() != a.lastUncapErr {
			a.lastUncapErr = err.Error()
			a.fail(caps.Holder, "uncap", err)
		}
	} else {
		a.lastUncapErr = ""
	}
	if caps.Ended {
		return
	}
	a.emit(gate.Event{
		Event: gate.EventCapOff, JobID: caps.Holder, OffReason: why, Boxes: caps.BoxNames(),
		LengthMS: s.Length.Milliseconds(), ThrottledMS: s.Throttled.Milliseconds(), Held: s.Held,
	})
}

// recoverCaps lifts the caps of a sample whose holder no longer runs it: it
// died, or it was released and died before it lifted them. Caps whose
// record cannot be read name no holder: they go once no sample may run.
// Run it under the decision lock, with what Jobs read. Its error says that
// the record cannot be read and the caps stay.
func (a *App) recoverCaps(jobs []gate.Job, unread []gate.Unread, boxes gate.Boxes) error {
	d := a.dir()
	caps, ok, err := d.ReadCaps()
	if err != nil {
		sampling := slices.ContainsFunc(jobs, func(j gate.Job) bool {
			return j.Kind == gate.Exclusive && j.State == gate.Running
		})
		if sampling || len(unread) > 0 {
			return err
		}
		if uerr := d.UncapLost(boxes); uerr != nil {
			return errors.Join(err, uerr)
		}
		a.fail("", "read the caps", err)
		return nil
	}
	if ok && !mayRun(caps.Holder, jobs, unread) {
		a.uncapNow(caps, gate.OffRecovered)
	}
	return nil
}

// recoverCapsLocked takes the decision lock and recovers caps.
func (a *App) recoverCapsLocked(boxes gate.Boxes) error {
	d := a.dir()
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, d.LockPath())
	if err != nil {
		return err
	}
	defer unlock()
	jobs, unread, err := d.Jobs()
	if err != nil {
		return err
	}
	return a.recoverCaps(jobs, unread, boxes)
}

// mayRun says whether job id runs, or may: its file could not be read.
func mayRun(id string, jobs []gate.Job, unread []gate.Unread) bool {
	return slices.ContainsFunc(jobs, func(j gate.Job) bool { return j.ID == id && j.State == gate.Running }) ||
		isUnread(id, unread)
}

func isUnread(id string, unread []gate.Unread) bool {
	return slices.ContainsFunc(unread, func(u gate.Unread) bool { return u.ID == id })
}

// unreadErr is the errors of unread as one; nil for none.
func unreadErr(unread []gate.Unread) error {
	var errs []error
	for _, u := range unread {
		errs = append(errs, u.Err)
	}
	return errors.Join(errs...)
}

// guard lifts the caps of the sample of job id once its holder dies, and
// ends when the caps are gone or another sample's, or its looks failed for
// guardGiveUp. The holder's kill
// leaves it: it runs in a session of its own, and outside the holder's box,
// as a kill of the box stops every process in it.
func (a *App) guard(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(a.Stderr, "jobgate guard: one job id")
		return 2
	}
	id := args[0]
	self, err := agentbox.CgroupOf(a.Proc, "self")
	if err != nil {
		a.logf("guard: read the box: %v", err)
	}
	boxes := gate.FindBoxes(a.Cgroup, self)
	if agentbox.InCgroup(self) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), detachTimeout)
		pid := os.Getpid()
		if err := agentbox.Detach(ctx, a.Proc, pid, fmt.Sprintf("jobgate-guard-%d.scope", pid)); err != nil {
			a.fail(id, "move the guard out of the box", err)
		}
		cancel()
	}
	d := a.dir()
	tick := time.NewTicker(guardEvery)
	defer tick.Stop()
	var lastErr string
	lastGood := time.Now()
	for range tick.C {
		jobs, unread, err := d.Jobs()
		if err == nil && !mayRun(id, jobs, unread) {
			// Lifts nothing when the caps are gone or a live sample's.
			if err = a.recoverCapsLocked(boxes); err == nil {
				return 0
			}
		}
		if err == nil {
			lastGood = time.Now()
		} else if time.Since(lastGood) >= guardGiveUp {
			a.fail(id, "guard gives up", err)
			return 1
		}
		caps, ok, cerr := d.ReadCaps()
		if cerr == nil && (!ok || caps.Holder != id || caps.Ended) {
			return 0
		}
		if err = errors.Join(err, unreadErr(unread), cerr); err != nil && err.Error() != lastErr {
			lastErr = err.Error()
			a.fail(id, "guard", err)
		}
	}
	return 0
}

// inJob says whether this run is inside a live job's command: then it is
// part of that job, which already has its place, and runs at once, as it
// is. A job that ended leaves its name to nothing. A command can clear its
// environment, so a job's process above this one tells too. The error says
// that a job could not be read, so false may be wrong.
func (a *App) inJob() (bool, error) {
	jobs, unread, err := a.dir().Jobs()
	if err != nil {
		return false, err
	}
	id := a.Getenv(jobEnv)
	if id != "" && isUnread(id, unread) {
		return true, nil
	}
	if len(jobs) > 0 {
		above := a.ancestors()
		if slices.ContainsFunc(jobs, func(j gate.Job) bool {
			return j.ID == id || slices.Contains(above, j.PID)
		}) {
			return true, nil
		}
	}
	return false, unreadErr(unread)
}

// ancestors are the processes above this one, the nearest first, up to the
// first one that cannot be read.
func (a *App) ancestors() []int {
	var pids []int
	for pid := os.Getppid(); pid > 0; {
		pids = append(pids, pid)
		b, err := os.ReadFile(filepath.Join(a.Proc, strconv.Itoa(pid), "stat"))
		if err != nil {
			break // it ended meanwhile
		}
		// "PID (COMM) STATE PPID ...", and COMM can hold spaces and ")".
		f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
		if len(f) < 2 {
			break
		}
		if pid, err = strconv.Atoi(f[1]); err != nil {
			break
		}
	}
	return pids
}

// started marks the job running in its file.
func (a *App) started(job *gate.Job, lease *gate.Lease) error {
	job.State, job.Started, job.Why = gate.Running, time.Now(), ""
	return lease.Update(*job)
}

// execResult is how a command ended: its exit code, whether an exclusive
// run was released, and the CPU time it and its children took.
type execResult struct {
	code     int
	released bool
	cpu      time.Duration
}

// exec runs the command, at low priority when nice. lease is nil when the
// job has no place among the others; else the command's jobgate runs are
// part of the job. An exclusive job's lease turns released after maxRun.
func (a *App) exec(job gate.Job, lease *gate.Lease, nice bool, maxRun time.Duration, sigs <-chan os.Signal) execResult {
	if job.Kind == gate.Exclusive && lease != nil {
		// A command that never started ends the sample too; one released
		// at its --max lifted the caps then, and this finds none.
		defer a.endSample(job.ID, gate.OffEnd)
	}
	argv := job.Cmd
	if nice {
		argv = append([]string{"nice", "-n", heavyNice}, argv...)
	}
	c := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, a.Stdout, a.Stderr
	if lease != nil {
		c.Env = append(os.Environ(), jobEnv+"="+job.ID)
	}
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	// A signal from before the command started reached jobgate alone.
	var early os.Signal
	select {
	case early = <-sigs:
	default:
	}
	if err := c.Start(); err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return execResult{code: exitNotFound}
		}
		return execResult{code: 1}
	}
	if early != nil {
		_ = c.Process.Signal(early) // gone already is fine
	}
	done := make(chan struct{})
	var release <-chan time.Time
	if job.Kind == gate.Exclusive && lease != nil && maxRun > 0 {
		t := time.NewTimer(maxRun)
		defer t.Stop()
		release = t.C
	}
	released := make(chan bool, 1)
	go func() {
		rel := false
		defer func() { released <- rel }()
		for {
			select {
			case s := <-sigs:
				if s == syscall.SIGINT && sharesTerminal(c.Process.Pid) {
					continue
				}
				_ = c.Process.Signal(s) // gone already is fine
			case <-release:
				// Caps first: a decision that saw it released with its
				// caps on would take it for dead.
				a.endSample(job.ID, gate.OffReleased)
				job.State = gate.Released
				if err := lease.Update(job); err != nil {
					a.fail(job.ID, "update the job", err)
				}
				a.logf("%s ran exclusive for %s: the others go on", job.Name, maxRun)
				rel, release = true, nil
			case <-done:
				return
			}
		}
	}()
	err := c.Wait()
	close(done)
	r := execResult{released: <-released}
	if ps := c.ProcessState; ps != nil {
		r.cpu = ps.UserTime() + ps.SystemTime()
	}
	if err == nil {
		return r
	}
	r.code = 1
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		r.code = ee.ExitCode()
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			r.code = 128 + int(ws.Signal())
		}
		return r
	}
	fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
	return r
}

// sharesTerminal says whether process pid gets the terminal's Ctrl-C along
// with jobgate: both are in the terminal's foreground process group. Some
// tools take a second SIGINT for a forced quit. A SIGINT sent to jobgate
// alone looks the same there, and does not reach the command.
func sharesTerminal(pid int) bool {
	pgrp, err := syscall.Getpgid(pid)
	if err != nil || pgrp != syscall.Getpgrp() {
		return false
	}
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return false // no terminal
	}
	defer func() { _ = tty.Close() }()
	var foreground int32
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), syscall.TIOCGPGRP, uintptr(unsafe.Pointer(&foreground)))
	return errno == 0 && int(foreground) == pgrp
}

// report sets or clears the wait's label on the agent's pane through
// tmux-agent. Without a pane or tmux-agent it shows nothing.
func (a *App) report(id, pane string, args ...string) bool {
	if pane == "" {
		return false
	}
	path, err := exec.LookPath("tmux-agent")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	argv := append([]string{"report", "--source", labelSource, "--pane", pane}, args...)
	if out, err := exec.CommandContext(ctx, path, argv...).CombinedOutput(); err != nil {
		a.fail(id, "tmux-agent report", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out))))
		return false
	}
	return true
}

// fit cuts s to at most n characters, its last one an ellipsis.
func fit(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// name is what a wait behind this job calls it: its tmux window's name,
// else its command's.
func (a *App) name(cmd []string) string {
	if pane := a.Getenv("TMUX_PANE"); pane != "" && a.Getenv("TMUX") != "" {
		c := &tmux.Client{Timeout: callTimeout}
		if n, err := c.Display(context.Background(), pane, "#{window_name}"); err == nil && n != "" {
			return n
		}
	}
	return filepath.Base(cmd[0])
}

// repoKey is the default key of a job: the main checkout of the git
// repository it runs in (a linked worktree counts as its repository), else
// the folder, then the command.
func repoKey(cmd []string) string {
	dir, err := os.Getwd()
	if err != nil {
		return strings.Join(cmd, " ")
	}
	return repoRoot(dir) + " " + strings.Join(cmd, " ")
}

func repoRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		git := filepath.Join(d, ".git")
		fi, err := os.Stat(git)
		if err == nil && fi.IsDir() {
			return d
		}
		if err == nil {
			// A linked worktree's .git names its gitdir in the main
			// checkout's .git/worktrees; a submodule's is a repository of
			// its own.
			b, err := os.ReadFile(git)
			if err == nil {
				gitdir := strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir:"))
				if !filepath.IsAbs(gitdir) {
					gitdir = filepath.Join(d, gitdir)
				}
				sep := string(filepath.Separator)
				if main, _, ok := strings.Cut(gitdir, sep+".git"+sep+"worktrees"+sep); ok {
					return main
				}
			}
			return d
		}
		if d == filepath.Dir(d) {
			return dir
		}
	}
}
