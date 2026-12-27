package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/agentbox"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

const (
	// jobEnv names, in a job's command, the job it runs in: a jobgate run
	// inside it is part of it.
	jobEnv = "JOBGATE_JOB"
	// sampleMax is an exclusive run's default --max: one sample of a
	// measurement, not the whole of it.
	sampleMax = 2 * time.Minute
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
