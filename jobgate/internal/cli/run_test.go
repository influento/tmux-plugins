package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// selfEnv marks a run of the test binary as jobgate; procEnv names the
// proc folder it reads, so the tests never depend on the machine's load.
const (
	selfEnv    = "JOBGATE_SELFTEST"
	procEnv    = "JOBGATE_TEST_PROC"
	runBaseEnv = "JOBGATE_TEST_RUNBASE"
	cgroupEnv  = "JOBGATE_TEST_CGROUP"
	homeEnv    = "JOBGATE_TEST_HOME"
)

func TestMain(m *testing.M) {
	tmuxtest.SelfMain(m, selfEnv, func() int {
		a := &App{
			Version: "selftest", Stdout: os.Stdout, Stderr: os.Stderr,
			Getenv: os.Getenv, Proc: os.Getenv(procEnv), RuntimeBase: os.Getenv(runBaseEnv), Cgroup: os.Getenv(cgroupEnv),
			Limits: gate.DefaultLimits,
			UserHome: func() (string, error) {
				if home := os.Getenv(homeEnv); home != "" {
					return home, nil
				}
				return "", errors.New("no home")
			},
		}
		return a.Main(os.Args[1:])
	})
}

// quietProc is a proc folder of a machine with room to spare.
func quietProc(tb testing.TB, dir string) string {
	tb.Helper()
	proc := filepath.Join(dir, "proc")
	if err := os.MkdirAll(filepath.Join(proc, "pressure"), 0o700); err != nil {
		tb.Fatal(err)
	}
	files := map[string]string{
		"pressure/cpu": "some avg10=1.00 avg60=1.00 avg300=1.00 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
		"meminfo":      "MemTotal: 60000000 kB\nMemAvailable: 30000000 kB\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(proc, name), []byte(body), 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	return proc
}

// sandbox holds the test binary as jobgate on a quiet machine.
func sandbox(t *testing.T) *tmuxtest.Sandbox {
	t.Helper()
	sb := tmuxtest.NewSandbox(t)
	sb.InstallSelf(t, "jobgate", selfEnv)
	sb.Setenv(procEnv, quietProc(t, sb.Dir))
	sb.Setenv(runBaseEnv, filepath.Join(sb.Dir, "run"))
	sb.Setenv(cgroupEnv, filepath.Join(sb.Dir, "no-cgroup")) // no boxes, and never the machine's
	return sb
}

// job is a jobgate run in the background.
type job struct {
	cmd  *exec.Cmd
	out  bytes.Buffer
	done chan struct{}
	err  error
}

func start(t *testing.T, sb *tmuxtest.Sandbox, args ...string) *job {
	t.Helper()
	return startCmd(t, sb.Cmd(t, "jobgate", args...))
}

func startCmd(t *testing.T, cmd *exec.Cmd) *job {
	t.Helper()
	j := &job{cmd: cmd, done: make(chan struct{})}
	j.cmd.Stdout, j.cmd.Stderr = &j.out, &j.out
	if err := j.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { j.err = j.cmd.Wait(); close(j.done) }()
	t.Cleanup(func() {
		_ = j.cmd.Process.Kill() // ended already is fine
		<-j.done
	})
	return j
}

// wait waits for the job's end and returns its output and exit code.
func (j *job) wait(t *testing.T, timeout time.Duration) (string, int) {
	t.Helper()
	select {
	case <-j.done:
	case <-time.After(timeout):
		t.Fatalf("job %v still runs after %v", j.cmd.Args, timeout) // its output is still being written
	}
	code := 0
	ee := &exec.ExitError{}
	if errors.As(j.err, &ee) {
		code = ee.ExitCode()
	}
	return strings.TrimSpace(j.out.String()), code
}

func (j *job) ended() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

func exists(path string) func() bool {
	return func() bool { _, err := os.Stat(path); return err == nil }
}

// status is jobgate status --json.
func status(t *testing.T, sb *tmuxtest.Sandbox) []gate.Job {
	t.Helper()
	out, err := sb.Cmd(t, "jobgate", "status", "--json").Output()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	var jobs []gate.Job
	if err := json.Unmarshal(out, &jobs); err != nil {
		t.Fatalf("status: %v: %s", err, out)
	}
	return jobs
}

// waiting waits until a job of kind waits.
func waiting(t *testing.T, sb *tmuxtest.Sandbox, kind gate.Kind) gate.Job {
	t.Helper()
	var w gate.Job
	tmuxtest.WaitFor(t, 3*time.Second, "a waiting "+string(kind)+" job", func() bool {
		for _, j := range status(t, sb) {
			if j.Kind == kind && j.State == gate.Waiting && j.Why != "" {
				w = j
				return true
			}
		}
		return false
	})
	return w
}

const niceCmd = "ps -o ni= -p $$"

func TestHeavyRunsNiced(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	if out, code := start(t, sb, "run", "--", "sh", "-c", niceCmd).wait(t, 5*time.Second); out != "19" || code != 0 {
		t.Errorf("niceness %q, exit %d; want 19, 0", out, code)
	}
	if _, code := start(t, sb, "run", "--", "sh", "-c", "exit 3").wait(t, 5*time.Second); code != 3 {
		t.Errorf("exit %d, want 3", code)
	}
}

func TestExclusiveNotNiced(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	own, err := syscall.Getpriority(syscall.PRIO_PROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Linux's getpriority returns 20 - nice.
	want := strconv.Itoa(20 - own)
	if out, code := start(t, sb, "run", "--exclusive", "--", "sh", "-c", niceCmd).wait(t, 5*time.Second); out != want || code != 0 {
		t.Errorf("niceness %q, exit %d; want %s, 0", out, code, want)
	}
}

func TestHeavyJobsOverlap(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	a, b := filepath.Join(sb.Dir, "a"), filepath.Join(sb.Dir, "b")
	// Each ends only once the other has started.
	ja := start(t, sb, "run", "--", "sh", "-c", "touch "+a+"; while [ ! -e "+b+" ]; do sleep 0.05; done")
	jb := start(t, sb, "run", "--", "sh", "-c", "touch "+b+"; while [ ! -e "+a+" ]; do sleep 0.05; done")
	for _, j := range []*job{ja, jb} {
		if out, code := j.wait(t, 5*time.Second); code != 0 {
			t.Errorf("exit %d: %s", code, out)
		}
	}
}

func TestHeavyWaitsForExclusive(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began, end := filepath.Join(sb.Dir, "began"), filepath.Join(sb.Dir, "end")
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1; touch "+end)
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := start(t, sb, "run", "--", "sh", "-c", "test -e "+end+" && echo after")
	if out, _ := h.wait(t, 5*time.Second); out != "after" {
		t.Errorf("heavy job printed %q, want after: it ran during the exclusive one", out)
	}
	ex.wait(t, 5*time.Second)
}

func TestExclusiveWaitsForRunningHeavy(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	hBegan, hEnd, xEnd := filepath.Join(sb.Dir, "h"), filepath.Join(sb.Dir, "hend"), filepath.Join(sb.Dir, "xend")
	h := start(t, sb, "run", "--", "sh", "-c", "touch "+hBegan+"; sleep 1; touch "+hEnd)
	tmuxtest.WaitFor(t, 3*time.Second, "the heavy command", exists(hBegan))
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "test -e "+hEnd+" && echo ok; sleep 0.3; touch "+xEnd)
	waiting(t, sb, gate.Exclusive)
	later := start(t, sb, "run", "--", "sh", "-c", "test -e "+xEnd+" && echo after")
	if out, _ := ex.wait(t, 5*time.Second); out != "ok" {
		t.Errorf("exclusive printed %q, want ok: it ran beside the heavy job", out)
	}
	if out, _ := later.wait(t, 5*time.Second); out != "after" {
		t.Errorf("later heavy job printed %q, want after: it ran during the exclusive one", out)
	}
	h.wait(t, 5*time.Second)
}

func TestExclusivesNeverOverlap(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began, end := filepath.Join(sb.Dir, "s1"), filepath.Join(sb.Dir, "e1")
	first := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 1; touch "+end)
	tmuxtest.WaitFor(t, 3*time.Second, "the first exclusive command", exists(began))
	second := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "test -e "+end+" && echo after")
	if out, _ := second.wait(t, 5*time.Second); out != "after" {
		t.Errorf("second exclusive printed %q, want after", out)
	}
	first.wait(t, 5*time.Second)
}

func TestKilledHolderFreesWaiters(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began := filepath.Join(sb.Dir, "began")
	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := start(t, sb, "run", "--", "echo", "ran")
	waiting(t, sb, gate.Heavy)
	if err := ex.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	killed := time.Now()
	if out, _ := h.wait(t, 3*time.Second); out != "ran" {
		t.Errorf("heavy job printed %q, want ran", out)
	}
	if d := time.Since(killed); d > time.Second {
		t.Errorf("heavy job ended %v after the holder's kill, want within 1s", d)
	}
}

func TestExclusiveReleasedAfterMax(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began, ran := filepath.Join(sb.Dir, "began"), filepath.Join(sb.Dir, "ran")
	ex := start(t, sb, "run", "--exclusive", "--max", "1s", "--", "sh", "-c", "touch "+began+"; sleep 3; exit 4")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	start(t, sb, "run", "--", "touch", ran)
	tmuxtest.WaitFor(t, 2*time.Second, "the heavy job past the exclusive's --max", exists(ran))
	if ex.ended() {
		t.Error("the exclusive command ended before its time")
	}
	if _, code := ex.wait(t, 5*time.Second); code != 4 {
		t.Errorf("exclusive exit %d, want 4", code)
	}
}

func TestWaitMax(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began := filepath.Join(sb.Dir, "began")
	start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 5")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	asked := time.Now()
	out, _ := start(t, sb, "run", "--wait-max", "1s", "--", "echo", "ran").wait(t, 3*time.Second)
	if out != "ran" {
		t.Errorf("heavy job printed %q, want ran", out)
	}
	if d := time.Since(asked); d < time.Second {
		t.Errorf("heavy job ended %v after it was asked: it did not wait", d)
	}
}

func TestFailOpen(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	ro := filepath.Join(sb.Dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	sb.Setenv("XDG_RUNTIME_DIR", ro)
	out, code := start(t, sb, "run", "--", "sh", "-c", niceCmd).wait(t, 5*time.Second)
	if lines := strings.Split(out, "\n"); strings.TrimSpace(lines[len(lines)-1]) != "19" || code != 0 {
		t.Errorf("output %q, exit %d; want niceness 19 last, exit 0", out, code)
	}
	var kinds []string
	for _, e := range logged(t, sb) {
		kinds = append(kinds, string(e.Event))
	}
	if got := strings.Join(kinds, " "); got != "ask error start end" {
		t.Errorf("events = %s, want ask error start end", got)
	}
}

func TestStatus(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began := filepath.Join(sb.Dir, "began")
	start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	start(t, sb, "run", "--", "true")
	w := waiting(t, sb, gate.Heavy)
	if w.Why != "sh runs exclusive" {
		t.Errorf("waiting job's reason %q, want %q", w.Why, "sh runs exclusive")
	}
	var running int
	for _, j := range status(t, sb) {
		if j.Kind == gate.Exclusive && j.State == gate.Running {
			running++
		}
	}
	if running != 1 {
		t.Errorf("%d running exclusive jobs, want 1", running)
	}
}

func TestStats(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.StateHome, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	for _, ms := range []int{1000, 2000, 3000, 4000} {
		log.WriteString(`{"key":"repo make gate","wait_ms":` + strconv.Itoa(ms) + `,"run_ms":` + strconv.Itoa(ms*60) + "}\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "runs.jsonl"), []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := sb.Cmd(t, "jobgate", "stats", "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var sum gate.Summary
	if err := json.Unmarshal(out, &sum); err != nil {
		t.Fatal(err)
	}
	st := sum.Keys
	want := gate.KeyStats{
		Key: "repo make gate", Runs: 4,
		Wait: gate.Spread{P50: 2000, P90: 4000, Max: 4000}, Run: gate.Spread{P50: 120000, P90: 240000, Max: 240000},
	}
	if len(st) != 1 || st[0] != want {
		t.Errorf("stats = %+v, want %+v", st, want)
	}
}

func TestExclusiveWaitMaxNeverOverlaps(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began, end := filepath.Join(sb.Dir, "s1"), filepath.Join(sb.Dir, "e1")
	first := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 2; touch "+end)
	tmuxtest.WaitFor(t, 3*time.Second, "the first exclusive command", exists(began))
	second := start(t, sb, "run", "--exclusive", "--wait-max", "500ms", "--", "sh", "-c", "test -e "+end+" && echo after")
	if out, _ := second.wait(t, 5*time.Second); out != "after" {
		t.Errorf("second exclusive printed %q, want after: it ran beside the first", out)
	}
	first.wait(t, 5*time.Second)
}

func TestReleasedExclusiveHoldsExclusives(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began, end := filepath.Join(sb.Dir, "s1"), filepath.Join(sb.Dir, "e1")
	first := start(t, sb, "run", "--exclusive", "--max", "500ms", "--", "sh", "-c", "touch "+began+"; sleep 2; touch "+end)
	tmuxtest.WaitFor(t, 3*time.Second, "the first exclusive command", exists(began))
	second := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "test -e "+end+" && echo after")
	if out, _ := second.wait(t, 5*time.Second); out != "after" {
		t.Errorf("second exclusive printed %q, want after: it ran beside the released first", out)
	}
	first.wait(t, 5*time.Second)
}

func TestNestedRunStartsAtOnce(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	for _, outer := range [][]string{{"run", "--"}, {"run", "--exclusive", "--"}} {
		for _, inner := range []string{"jobgate run -- echo inner", "jobgate run --exclusive -- echo inner"} {
			began := time.Now()
			out, code := start(t, sb, append(outer, "sh", "-c", inner)...).wait(t, 5*time.Second)
			if out != "inner" || code != 0 || time.Since(began) > 2*time.Second {
				t.Errorf("%v %q: %q, exit %d after %v; want inner at once", outer, inner, out, code, time.Since(began))
			}
		}
	}
}

// A command that clears its environment is still part of the job.
func TestNestedRunWithClearedEnvironment(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	// The tests' proc folder has no processes: the shell between the two
	// runs adds its own.
	inner := `ln -s /proc/$$ "$` + procEnv + `/$$"; env -u ` + jobEnv + ` jobgate run --exclusive -- echo inner; exit $?`
	for _, outer := range [][]string{{"run", "--"}, {"run", "--exclusive", "--"}} {
		out, code := start(t, sb, append(outer, "sh", "-c", inner)...).wait(t, 5*time.Second)
		if out != "inner" || code != 0 {
			t.Errorf("%v: %q, exit %d; want inner, 0", outer, out, code)
		}
	}
}

// An exclusive run that could not read whether it is nested does not wait:
// the job it would wait for may be its own parent.
func TestExclusiveRefusesWhenNestingUnread(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := gate.Dir{Path: filepath.Join(dir, "runtime", "jobgate")}
	parent := gate.Job{ID: "0-parent", Kind: gate.Exclusive, State: gate.Running, Name: "parent"}
	l, err := d.Join(parent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Leave)
	if err := os.Chmod(d.Path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d.Path, 0o700) }) // so the folder can go
	env := map[string]string{
		"XDG_RUNTIME_DIR": filepath.Dir(d.Path),
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
		jobEnv:            parent.ID,
	}
	var out bytes.Buffer
	a := &App{
		Stdout: &out, Stderr: &out,
		Getenv: func(k string) string {
			if k == "TMUX_PANE" { // read after the nesting: the folder is back
				_ = os.Chmod(d.Path, 0o700)
			}
			return env[k]
		},
		Proc: quietProc(t, dir), Cgroup: filepath.Join(dir, "no-cgroup"), Limits: gate.DefaultLimits,
	}
	done := make(chan int, 1)
	go func() { done <- a.Main([]string{"run", "--exclusive", "--", "echo", "RAN"}) }()
	select {
	case code := <-done:
		if code != exitNoExclusive || strings.Contains(out.String(), "RAN") {
			t.Errorf("%q, exit %d; want exit %d, the command not run", out.String(), code, exitNoExclusive)
		}
	case <-time.After(3 * time.Second):
		t.Error("the exclusive run waits for its own parent")
	}
}

func TestNestedRunBesideWaitingExclusive(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began := filepath.Join(sb.Dir, "began")
	outer := start(t, sb, "run", "--", "sh", "-c", "touch "+began+"; sleep 1; jobgate run -- echo inner")
	tmuxtest.WaitFor(t, 3*time.Second, "the outer command", exists(began))
	ex := start(t, sb, "run", "--exclusive", "--", "true")
	asked := time.Now()
	if out, _ := outer.wait(t, 5*time.Second); out != "inner" {
		t.Errorf("outer printed %q, want inner", out)
	}
	ex.wait(t, 5*time.Second)
	if d := time.Since(asked); d > 3*time.Second {
		t.Errorf("the exclusive ended %v after it was asked: the inner run waited on it", d)
	}
}

func TestStartedJobShowsNoWait(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began := filepath.Join(sb.Dir, "began")
	release := filepath.Join(sb.Dir, "release")
	ran := filepath.Join(sb.Dir, "ran")
	done := filepath.Join(sb.Dir, "done")

	ex := start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; while [ ! -e "+release+" ]; do sleep 0.05; done")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))

	h := start(t, sb, "run", "--", "sh", "-c", "touch "+ran+"; while [ ! -e "+done+" ]; do sleep 0.05; done")
	waiting(t, sb, gate.Heavy)

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 3*time.Second, "the heavy command", exists(ran))

	var running int
	for _, j := range status(t, sb) {
		if j.Kind == gate.Heavy && j.State == gate.Running {
			running++
			if j.Why != "" {
				t.Errorf("running job %v still says it waits: %q", j.Cmd, j.Why)
			}
		}
	}
	if running != 1 {
		t.Errorf("%d running heavy jobs, want 1", running)
	}

	if err := os.WriteFile(done, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ex.wait(t, 5*time.Second)
	h.wait(t, 5*time.Second)
}

func TestRepoRoot(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	write := func(path, body string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	repo := filepath.Join(d, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git", "modules", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(repo, "sub", ".git"), "gitdir: ../.git/modules/sub\n")
	write(filepath.Join(repo, ".worktrees", "w", ".git"), "gitdir: ../../.git/worktrees/w\n")
	write(filepath.Join(d, "abs", ".git"), "gitdir: "+repo+"/.git/worktrees/a\n")
	tests := map[string]string{
		filepath.Join(repo, "sub"):             filepath.Join(repo, "sub"),
		filepath.Join(repo, ".worktrees", "w"): repo,
		filepath.Join(d, "abs"):                repo,
		repo:                                   repo,
	}
	for dir, want := range tests {
		if got := repoRoot(dir); got != want {
			t.Errorf("repoRoot(%s) = %s, want %s", dir, got, want)
		}
	}
}

// without drops the variable name from a command's environment.
func without(cmd *exec.Cmd, name string) *exec.Cmd {
	cmd.Env = slices.DeleteFunc(cmd.Env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
	return cmd
}

func TestNoRuntimeDirSeesOthers(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	own := filepath.Join(sb.Dir, "run", strconv.Itoa(os.Getuid()))
	if err := os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	sb.Setenv("XDG_RUNTIME_DIR", own)
	began := filepath.Join(sb.Dir, "began")
	start(t, sb, "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	h := startCmd(t, without(sb.Cmd(t, "jobgate", "run", "--", "echo", "ran"), "XDG_RUNTIME_DIR"))
	time.Sleep(time.Second)
	if h.ended() {
		out, _ := h.wait(t, time.Second)
		t.Errorf("a job without XDG_RUNTIME_DIR ran beside the exclusive one: %q", out)
	}
}

func TestStatusUnreadable(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	dir := filepath.Join(sb.RuntimeDir, "jobgate")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // so the sandbox can go
	out, err := sb.Cmd(t, "jobgate", "status").CombinedOutput()
	if err == nil {
		t.Errorf("status of an unreadable jobs folder exited 0: %s", out)
	}
}

func TestExclusiveWithoutFolderFails(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	ro := filepath.Join(sb.Dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	sb.Setenv("XDG_RUNTIME_DIR", ro)
	out, code := start(t, sb, "run", "--exclusive", "--", "echo", "ran").wait(t, 5*time.Second)
	if code != 1 || strings.Contains(out, "ran") {
		t.Errorf("exclusive without its folder: %q, exit %d; want exit 1, the command not run", out, code)
	}
}

func TestAppConcurrentRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	env := map[string]string{
		"XDG_RUNTIME_DIR": filepath.Join(dir, "runtime"),
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
	}
	a := &App{
		Version:     "test",
		Stdout:      io.Discard,
		Stderr:      io.Discard,
		Getenv:      func(k string) string { return env[k] },
		Proc:        quietProc(t, dir),
		RuntimeBase: filepath.Join(dir, "run"),
		Cgroup:      filepath.Join(dir, "no-cgroup"),
		Limits:      gate.DefaultLimits,
		UserHome:    func() (string, error) { return "", errors.New("no home") },
	}
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Go(func() {
			codes[i] = a.Main([]string{"run", "--", "true"})
		})
	}
	wg.Wait()
	for i, code := range codes {
		if code != 0 {
			t.Errorf("run %d exited %d, want 0", i, code)
		}
	}
}

func TestNameFallback(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"no tmux env", map[string]string{}},
		{"missing pane", map[string]string{"TMUX": "/tmp/tmux-0/default,1,0"}},
		{"missing tmux", map[string]string{"TMUX_PANE": "%1"}},
	}
	for _, tc := range cases {
		a := &App{Getenv: func(k string) string { return tc.env[k] }}
		if got := a.name([]string{"/usr/bin/go", "test"}); got != "go" {
			t.Errorf("%s: name = %q, want %q", tc.name, got, "go")
		}
	}
}
