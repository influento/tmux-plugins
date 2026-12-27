package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

func (a *app) lockJobs(ctx context.Context) (func(), error) {
	return lockfile.Lock(ctx, filepath.Join(filepath.Dir(a.env.LockPath), "jobs.lock"))
}

const jobOutputLimit = 2048

const (
	// jobKillGrace is how long a cancelled job's processes have between
	// SIGTERM and SIGKILL.
	jobKillGrace = 2 * time.Second
	// jobOutputWait is how long a shell job waits, after its command exits,
	// for a process the command left behind to close its output. Past
	// jobKillGrace, or a cancel would end before the SIGKILL that such a
	// process may need.
	jobOutputWait = jobKillGrace + time.Second
	// jobResultHold is how long a job tries to give its agent the result,
	// as long as a held prompt waits by default. Its wait between two tries
	// grows from jobRetryFirst to jobRetryMax.
	jobResultHold = time.Hour
	jobRetryFirst = time.Second
	jobRetryMax   = time.Minute
)

type jobsListJSON struct {
	Version int             `json:"version"`
	Jobs    []agent.JobView `json:"jobs"`
}

type jobStartedJSON struct {
	Version int      `json:"version"`
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Pane    string   `json:"pane"`
	Window  string   `json:"window"`
	PID     int      `json:"pid"`
	Name    string   `json:"name,omitempty"`
	Command []string `json:"command,omitempty"`
}

type jobGivenJSON struct {
	Version      int    `json:"version"`
	ID           string `json:"id"`
	Pane         string `json:"pane"`
	Window       string `json:"window"`
	PreviousPane string `json:"previous_pane"`
}

type jobCancelledJSON struct {
	Version   int    `json:"version"`
	ID        string `json:"id"`
	Pane      string `json:"pane"`
	Cancelled bool   `json:"cancelled"`
}

func newJobID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "j-" + hex.EncodeToString(b)
}

// jobsCommand implements `tmux-agent jobs [--json] [TARGET]`.
func (a *app) jobsCommand(args []string) error {
	fs := flag.NewFlagSet("jobs", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
		return errUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	filterPane := ""
	if fs.NArg() == 1 {
		target := fs.Arg(0)
		if strings.HasPrefix(target, "%") {
			filterPane = target
		} else {
			p, err := a.agentTarget(ctx, target)
			if err != nil {
				return err
			}
			filterPane = p.Pane
		}
	}
	jobs, err := a.env.ListJobs(ctx, filterPane)
	if err != nil {
		if len(jobs) == 0 {
			return err
		}
		a.logf("jobs: %v", err)
	}
	if jobs == nil {
		jobs = []agent.JobView{}
	}
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(jobsListJSON{Version: contractVersion, Jobs: jobs})
	}
	if len(jobs) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tSOURCE\tWINDOW\tPANE\tSCHEDULE\tSUMMARY")
	for _, j := range jobs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", j.ID, j.Kind, j.Source, j.Window, j.Pane, j.Schedule, j.Summary)
	}
	return tw.Flush()
}

// jobCommand implements `tmux-agent job <run|watch|give|cancel|_worker> ...`.
func (a *app) jobCommand(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "run":
		return a.jobStart(agent.JobKindShell, args[1:])
	case "watch":
		return a.jobStart(agent.JobKindWatch, args[1:])
	case "give":
		return a.jobGive(args[1:])
	case "cancel":
		return a.jobCancel(args[1:])
	case "_worker":
		return a.jobWorker(args[1:])
	default:
		return errUsage
	}
}

func (a *app) jobStart(kind string, args []string) error {
	fs := flag.NewFlagSet("job "+kind, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	target := fs.String("target", "", "")
	name := fs.String("name", "", "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 {
		return errUsage
	}
	cmdArgs := fs.Args()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	t := *target
	if t == "" {
		t = a.getenv("TMUX_PANE")
	}
	if t == "" {
		return exitWith(exitNoAgent, "no target pane (pass --target)")
	}
	p, err := a.agentTarget(ctx, t)
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	j := store.ManagedJob{
		ID:      newJobID(),
		Kind:    kind,
		Pane:    p.Pane,
		Name:    *name,
		Command: cmdArgs,
		Cwd:     cwd,
		Started: time.Now().Unix(),
	}
	unlock, err := a.lockJobs(ctx)
	if err != nil {
		return err
	}
	if err := a.env.Store.SaveJob(j); err != nil {
		unlock()
		return err
	}
	worker := exec.CommandContext(context.WithoutCancel(ctx), a.self, "job", "_worker", j.ID)
	worker.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := worker.Start(); err != nil {
		_, _ = a.env.Store.DeleteJob(j.ID)
		unlock()
		return err
	}
	j.PID = worker.Process.Pid
	j.StartTicks = agent.ProcStart(j.PID)
	if err := a.env.Store.SaveJob(j); err != nil {
		_ = syscall.Kill(-j.PID, syscall.SIGTERM)
		_, _ = a.env.Store.DeleteJob(j.ID)
		unlock()
		return err
	}
	unlock()
	if err := a.env.SyncPaneJobsLabel(ctx, p.Pane); err != nil {
		a.logf("job %s: sync label: %v", j.ID, err)
	}
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(jobStartedJSON{
			Version: contractVersion, ID: j.ID, Kind: j.Kind, Pane: p.Pane, Window: p.WindowName,
			PID: j.PID, Name: j.Name, Command: j.Command,
		})
	}
	fmt.Fprintln(a.stdout, j.ID)
	return nil
}

// withLiveJob runs change on job id under the jobs lock. A job whose process
// died is removed, and counts as no job.
func (a *app) withLiveJob(ctx context.Context, id string, change func(store.ManagedJob) error) error {
	unlock, err := a.lockJobs(ctx)
	if err != nil {
		return err
	}
	var deadPane string
	defer func() {
		unlock()
		if deadPane != "" {
			_ = a.env.SyncPaneJobsLabel(ctx, deadPane)
		}
	}()
	j, ok, err := a.env.Store.LoadJob(id)
	if err != nil {
		return err
	}
	if ok && j.PID > 0 && !agent.JobProcessAlive(j.PID, j.StartTicks) {
		_, _ = a.env.Store.DeleteJob(id)
		deadPane = j.Pane
		ok = false
	}
	if !ok {
		return exitWith(exitNoAgent, "no job %s", id)
	}
	return change(j)
}

func (a *app) jobGive(args []string) error {
	fs := flag.NewFlagSet("job give", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 2 {
		return errUsage
	}
	id, target := fs.Arg(0), fs.Arg(1)
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	p, err := a.agentTarget(ctx, target)
	if err != nil {
		return err
	}
	var oldPane string
	err = a.withLiveJob(ctx, id, func(j store.ManagedJob) error {
		oldPane = j.Pane
		j.Pane = p.Pane
		return a.env.Store.SaveJob(j)
	})
	if err != nil {
		return err
	}
	if oldPane != "" && oldPane != p.Pane {
		_ = a.env.SyncPaneJobsLabel(ctx, oldPane)
	}
	_ = a.env.SyncPaneJobsLabel(ctx, p.Pane)
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(jobGivenJSON{
			Version: contractVersion, ID: id, Pane: p.Pane, Window: p.WindowName, PreviousPane: oldPane,
		})
	}
	fmt.Fprintf(a.stdout, "%s -> %s (%s)\n", id, p.WindowName, p.Pane)
	return nil
}

func (a *app) jobCancel(args []string) error {
	fs := flag.NewFlagSet("job cancel", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return errUsage
	}
	id := fs.Arg(0)
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	var j store.ManagedJob
	err := a.withLiveJob(ctx, id, func(live store.ManagedJob) error {
		j = live
		_, _ = a.env.Store.DeleteJob(id)
		return nil
	})
	if err != nil {
		return err
	}
	if j.PID > 0 {
		_ = syscall.Kill(-j.PID, syscall.SIGTERM)
	}
	if j.Pane != "" {
		_ = a.env.SyncPaneJobsLabel(ctx, j.Pane)
	}
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(jobCancelledJSON{
			Version: contractVersion, ID: id, Pane: j.Pane, Cancelled: true,
		})
	}
	fmt.Fprintf(a.stdout, "cancelled %s\n", id)
	return nil
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	buf   bytes.Buffer
	limit int
	cut   bool // the start of the output was dropped
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	t.cut = t.cut || t.buf.Len()+len(p) > t.limit
	if len(p) >= t.limit {
		t.buf.Reset()
		t.buf.Write(p[len(p)-t.limit:])
		return n, nil
	}
	if t.buf.Len()+len(p) > t.limit {
		drop := t.buf.Len() + len(p) - t.limit
		t.buf.Next(drop)
	}
	t.buf.Write(p)
	return n, nil
}

// String returns the kept bytes without the rest of a character that the cut
// split: as invalid UTF-8 it could reach the agent changed, and the prompt's
// receipt would not match.
func (t *tailBuffer) String() string {
	b := t.buf.Bytes()
	if t.cut {
		for i := 0; i < utf8.UTFMax-1 && len(b) > 0 && !utf8.RuneStart(b[0]); i++ {
			b = b[1:]
		}
	}
	return string(b)
}

func jobTag(j store.ManagedJob) string {
	if j.Name != "" {
		return fmt.Sprintf("[job %s %s]", j.ID, j.Name)
	}
	return fmt.Sprintf("[job %s]", j.ID)
}

func (a *app) jobWorker(args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	id := args[0]
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Wait for the parent to finish writing PID and releasing the lock.
	loadCtx, loadCancel := context.WithTimeout(sigCtx, commandTimeout)
	unlock, err := a.lockJobs(loadCtx)
	loadCancel()
	if err != nil {
		return err
	}
	j, ok, err := a.env.Store.LoadJob(id)
	unlock()
	if err != nil || !ok || len(j.Command) == 0 {
		return err
	}

	if j.Kind == agent.JobKindWatch {
		return a.runWatchWorker(sigCtx, j)
	}
	return a.runShellWorker(sigCtx, j)
}

func exitCode(err error) int {
	// ErrWaitDelay: the command exited 0, and only its output stayed open.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return 0
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode()
	}
	return 1
}

func (a *app) runShellWorker(sigCtx context.Context, j store.ManagedJob) error {
	cmd := exec.CommandContext(context.WithoutCancel(sigCtx), j.Command[0], j.Command[1:]...)
	cmd.Dir = j.Cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out := &tailBuffer{limit: jobOutputLimit}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = jobOutputWait
	if err := cmd.Start(); err != nil {
		a.finishJobAndDeliver(sigCtx, j, fmt.Sprintf("%s failed to start: %v", jobTag(j), err))
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case <-sigCtx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case err := <-done:
			_ = err
		case <-time.After(jobKillGrace):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			err := <-done
			_ = err
		}
		a.cleanupJob(sigCtx, j)
		return nil
	case err := <-done:
		msg := fmt.Sprintf("%s exited %d", jobTag(j), exitCode(err))
		if body := strings.TrimSpace(out.String()); body != "" {
			msg += "\n" + body
		}
		a.finishJobAndDeliver(sigCtx, j, msg)
		return nil
	}
}

func (a *app) runWatchWorker(sigCtx context.Context, j store.ManagedJob) error {
	cmd := exec.CommandContext(context.WithoutCancel(sigCtx), j.Command[0], j.Command[1:]...)
	cmd.Dir = j.Cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stderr := &tailBuffer{limit: jobOutputLimit}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		a.finishJobAndDeliver(sigCtx, j, fmt.Sprintf("%s failed to start: %v", jobTag(j), err))
		return nil
	}
	if err := cmd.Start(); err != nil {
		a.finishJobAndDeliver(sigCtx, j, fmt.Sprintf("%s failed to start: %v", jobTag(j), err))
		return nil
	}
	watchCtx, cancelWatch := context.WithCancel(sigCtx)
	defer cancelWatch()
	done := make(chan struct{})
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		select {
		case <-done:
		case <-watchCtx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(jobKillGrace):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		}
	}()

	cancelled := false
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 4096), 256*1024)
	for sc.Scan() {
		if sigCtx.Err() != nil {
			break
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		cur, ok := a.currentJob(sigCtx, j.ID)
		if !ok {
			cancelled = true
			cancelWatch()
			break
		}
		_ = a.deliverPrompt(sigCtx, cur.Pane, "job:"+j.ID, jobTag(cur)+" "+line)
	}
	scanErr := sc.Err()
	if scanErr != nil {
		a.logf("job %s: read stdout: %v", j.ID, scanErr)
		cancelWatch()
	}
	waitErr := cmd.Wait()
	close(done)
	<-waitDone
	if sigCtx.Err() != nil || cancelled {
		a.cleanupJob(sigCtx, j)
		return nil
	}
	var msg string
	if scanErr != nil {
		msg = fmt.Sprintf("%s failed: read stdout: %v", jobTag(j), scanErr)
	} else {
		msg = fmt.Sprintf("%s exited %d", jobTag(j), exitCode(waitErr))
	}
	if body := strings.TrimSpace(stderr.String()); body != "" {
		msg += "\n" + body
	}
	a.finishJobAndDeliver(sigCtx, j, msg)
	return nil
}

func (a *app) currentJob(parent context.Context, id string) (store.ManagedJob, bool) {
	ctx, cancel := context.WithTimeout(parent, commandTimeout)
	defer cancel()
	unlock, err := a.lockJobs(ctx)
	if err != nil {
		return store.ManagedJob{}, false
	}
	defer unlock()
	j, ok, err := a.env.Store.LoadJob(id)
	if err != nil || !ok {
		return store.ManagedJob{}, false
	}
	return j, true
}

func (a *app) cleanupJob(parent context.Context, j store.ManagedJob) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), commandTimeout)
	defer cancel()
	pane := j.Pane
	if unlock, err := a.lockJobs(ctx); err == nil {
		if cur, ok, err := a.env.Store.LoadJob(j.ID); err == nil && ok {
			pane = cur.Pane
		}
		_, _ = a.env.Store.DeleteJob(j.ID)
		unlock()
	}
	if pane != "" {
		_ = a.env.SyncPaneJobsLabel(ctx, pane)
	}
}

// finishJobAndDeliver gives msg, the job's result, to the job's agent, and
// tries again until the agent took or holds it. Between the tries the job
// stays, so that it can be given to another agent or cancelled. After
// jobResultHold msg goes to the log instead.
func (a *app) finishJobAndDeliver(parent context.Context, j store.ManagedJob, msg string) {
	defer a.cleanupJob(parent, j)
	expires := time.Now().Add(jobResultHold)
	for wait := jobRetryFirst; ; wait = min(2*wait, jobRetryMax) {
		done, err := a.deliverResult(parent, j.ID, msg)
		if done || parent.Err() != nil {
			return
		}
		if time.Now().Add(wait).After(expires) {
			a.logf("job %s: gave up its result after %s: %v: %q", j.ID, jobResultHold, err, msg)
			return
		}
		a.logf("job %s: result not delivered, next try in %s: %v", j.ID, wait, err)
		select {
		case <-parent.Done():
			return
		case <-time.After(wait):
		}
	}
}

// deliverResult tries once to give msg to the agent that job id targets now.
// done tells that no other try is needed: the agent took or holds msg, or
// the job was cancelled or has no pane. The job is gone before the agent can
// see msg, and comes back when the try fails.
func (a *app) deliverResult(parent context.Context, id, msg string) (done bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), commandTimeout)
	defer cancel()
	unlock, err := a.lockJobs(ctx)
	if err != nil {
		return false, err
	}
	cur, ok, err := a.env.Store.LoadJob(id)
	if err == nil && ok {
		_, err = a.env.Store.DeleteJob(id)
	}
	unlock()
	if err != nil {
		return false, err
	}
	if !ok || cur.Pane == "" {
		return true, nil
	}
	_ = a.env.SyncPaneJobsLabel(ctx, cur.Pane)
	err = a.deliverPrompt(parent, cur.Pane, "job:"+id, msg)
	if ce, ok := errors.AsType[*codeError](err); ok && ce.taken {
		return true, nil // another try would give it twice
	}
	if err == nil || parent.Err() != nil {
		return true, nil
	}
	// No lock: only this worker knows the job while its record is gone.
	if serr := a.env.Store.SaveJob(cur); serr != nil {
		a.logf("job %s: gave up its result: %v: %q", id, errors.Join(err, serr), msg)
		return true, nil
	}
	syncCtx, cancelSync := context.WithTimeout(context.WithoutCancel(parent), commandTimeout)
	defer cancelSync()
	_ = a.env.SyncPaneJobsLabel(syncCtx, cur.Pane)
	return false, err
}

func (a *app) panelJobs(ctx context.Context, now int64) map[string][]attention.PaneJob {
	views, err := a.env.ListJobs(ctx, "")
	if err != nil {
		a.logf("jobs: %v", err) // the others still show
	}
	out := map[string][]attention.PaneJob{}
	for _, j := range views {
		summary := j.Summary
		if summary == "" {
			summary = j.Kind
		}
		var age string
		if j.Started > 0 {
			age = attention.Humanize(max(now-j.Started, 0))
		}
		out[j.Pane] = append(out[j.Pane], attention.PaneJob{
			Summary: summary,
			Age:     age,
			Started: j.Started,
		})
	}
	return out
}
