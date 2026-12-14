package cli

import (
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
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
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
)

func (a *App) run(args []string) int {
	fs := a.flags("run")
	exclusive := fs.Bool("exclusive", false, "run alone, for a precise measurement")
	maxRun := fs.Duration("max", 20*time.Minute, "an exclusive run holds back other jobs at most this long")
	waitMax := fs.Duration("wait-max", 30*time.Minute, "run anyway after waiting this long")
	key := fs.String("key", "", "what the job's run times are kept under (default: the repository and the command)")
	if fs.Parse(args) != nil {
		return 2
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

	if a.inJob() {
		code, _ := a.exec(gate.Job{Cmd: cmd}, nil, false, 0, sigs)
		return code
	}
	runs, err := gate.ReadRuns(a.runsPath())
	if err != nil {
		a.logf("read runs: %v", err)
	}
	now := time.Now()
	job := gate.Job{
		ID: fmt.Sprintf("%d-%d", os.Getpid(), now.UnixNano()), PID: os.Getpid(),
		Kind: kind, State: gate.Waiting, Key: *key, Cmd: cmd,
		Name: a.name(cmd), Pane: a.Getenv("TMUX_PANE"), Asked: now,
		Expect: gate.Expect(runs, *key), WaitMax: *waitMax,
	}
	rec := gate.Run{Key: job.Key, Kind: kind, Asked: now}
	lease, err := a.dir().Join(job)
	if err != nil && kind == gate.Exclusive {
		return a.noExclusive(err)
	}
	if err != nil {
		a.failOpen(err)
		code, _ := a.exec(job, nil, true, 0, sigs)
		return code
	}
	defer lease.Leave()

	sig, why, forced, err := a.wait(&job, lease, sigs)
	if err != nil {
		return a.noExclusive(err)
	}
	rec.Why, rec.Forced = why, forced
	if sig != 0 {
		return 128 + int(sig)
	}
	start := time.Now()
	rec.WaitMS = start.Sub(now).Milliseconds()
	code, released := a.exec(job, lease, kind == gate.Heavy, *maxRun, sigs)
	rec.RunMS = time.Since(start).Milliseconds()
	rec.Exit, rec.Released = code, released
	if b, err := json.Marshal(rec); err == nil {
		applog.Append(a.runsPath(), runsLimit, string(b))
	}
	return code
}

// exitNoExclusive is an exclusive run's exit when it cannot see the other
// jobs: run beside them, a measurement would give wrong times and exit 0.
const exitNoExclusive = 1

func (a *App) noExclusive(err error) int {
	fmt.Fprintf(a.Stderr, "jobgate: %v; an exclusive run needs the other jobs, so it does not run\n", err)
	a.logf("exclusive without the other jobs: %v", err)
	return exitNoExclusive
}

// failOpen tells why the job runs without a place among the others.
func (a *App) failOpen(err error) {
	fmt.Fprintf(a.Stderr, "jobgate: %v; running now\n", err)
	a.logf("run without a place: %v", err)
}

// wait waits until the job may start, its longest wait is over, or a
// signal comes, which it returns. The job is running in its file when wait
// returns without a signal. why is the last reason it waited for.
func (a *App) wait(job *gate.Job, lease *gate.Lease, sigs <-chan os.Signal) (sig syscall.Signal, why string, forced bool, err error) {
	shown := false
	defer func() {
		if shown {
			a.report(job.Pane, "--clear")
		}
	}()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		last := job.Why
		start, why, err := a.decide(job, lease)
		if err != nil {
			return 0, "", false, err
		}
		if start {
			if why != "" {
				a.logf("%s %s", job.Name, why)
				return 0, why, true, nil
			}
			return 0, last, false, nil
		} else if why != job.Why {
			job.Why = why
			if err := lease.Update(*job); err != nil {
				a.logf("job %s: %v", job.ID, err)
			}
			shown = a.report(job.Pane, "--text", fit("waiting for resources: "+why, labelMax),
				"--ttl", (job.WaitMax+time.Minute).String()) || shown
		}
		select {
		case s := <-sigs:
			if sig, ok := s.(syscall.Signal); ok {
				return sig, job.Why, false, nil
			}
			return syscall.SIGTERM, job.Why, false, nil
		case <-tick.C:
		}
	}
}

// decide says whether the job may start now, and if so marks it running
// before the lock goes, so the next decision counts it. What it cannot
// read lets a heavy job start: no failure holds one back. An exclusive job
// gets the error.
func (a *App) decide(job *gate.Job, lease *gate.Lease) (bool, string, error) {
	d := a.dir()
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	unlock, err := lockfile.Lock(ctx, d.LockPath())
	if err == nil {
		defer unlock()
	}
	var jobs []gate.Job
	if err == nil {
		jobs, err = d.Jobs()
	}
	if err != nil {
		if job.Kind == gate.Exclusive {
			return false, "", err
		}
		a.logf("decide: %v", err)
		a.started(job, lease)
		return true, "", nil
	}
	var load *gate.Load
	if l, err := (gate.Machine{Proc: a.Proc}).Read(); err != nil {
		a.logf("read the machine: %v", err)
	} else {
		load = &l
	}
	start, why := gate.Decide(*job, jobs, load, a.Limits, time.Now())
	if start {
		a.started(job, lease)
	}
	return start, why, nil
}

// inJob says whether this run is inside a live job's command: then it is
// part of that job, which already has its place, and runs at once, as it
// is. A job that ended leaves its name to nothing.
func (a *App) inJob() bool {
	id := a.Getenv(jobEnv)
	if id == "" {
		return false
	}
	jobs, err := a.dir().Jobs()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(jobs, func(j gate.Job) bool { return j.ID == id })
}

// started marks the job running in its file.
func (a *App) started(job *gate.Job, lease *gate.Lease) {
	job.State, job.Started, job.Why = gate.Running, time.Now(), ""
	if err := lease.Update(*job); err != nil {
		a.logf("job %s: %v", job.ID, err)
	}
}

// exec runs the command, at low priority when nice. lease is nil when the
// job has no place among the others; else the command's jobgate runs are
// part of the job. An exclusive job's lease turns released after maxRun.
// It returns the exit code, and whether the exclusive run was released.
func (a *App) exec(job gate.Job, lease *gate.Lease, nice bool, maxRun time.Duration, sigs <-chan os.Signal) (int, bool) {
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
	if err := c.Start(); err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return exitNotFound, false
		}
		return 1, false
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
				_ = c.Process.Signal(s) // gone already is fine
			case <-release:
				job.State = gate.Released
				if err := lease.Update(job); err != nil {
					a.logf("job %s: %v", job.ID, err)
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
	rel := <-released
	if err == nil {
		return 0, rel
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), rel
		}
		return ee.ExitCode(), rel
	}
	fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
	return 1, rel
}

// report sets or clears the wait's label on the agent's pane through
// tmux-agent. Without a pane or tmux-agent it shows nothing.
func (a *App) report(pane string, args ...string) bool {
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
		a.logf("tmux-agent report: %v: %s", err, strings.TrimSpace(string(out)))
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
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		c := &tmux.Client{Timeout: callTimeout}
		if n, err := c.Display(ctx, pane, "#{window_name}"); err == nil && n != "" {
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
