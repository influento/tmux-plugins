package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/influento/tmux-plugins/internal/agentbox"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Launch runs agent a with args as its child on the same terminal and waits.
// It never reads or writes the terminal, so keys, colours and resizing reach
// the agent unchanged. self is the launcher's own command line (os.Args).
//
// It returns the code to exit with: the agent's. When the agent died from
// a signal, the launcher dies from the same one where it can, so loops and
// && chains stop as they would without it. With ThenShell it becomes that
// shell instead.
//
// Outside tmux, or when called from inside another agent (a tool call), it
// runs the agent in its place and records nothing.
func (e *Env) Launch(a Agent, args, self []string, stderr io.Writer) int {
	code, hungUp := e.launch(a, args, self, stderr)
	// A hangup is the window's end (close, kill-window): no terminal is
	// left for the shell, and its login profile must not run.
	if e.ThenShell != "" && !hungUp {
		_ = os.Unsetenv(StartEnv) // the shell's agents are no start's
		if e.runBox != "" {
			ctx, cancel := context.WithTimeout(context.Background(), boxTimeout)
			if err := agentbox.Leave(ctx, proc.Root, agentbox.CgroupRoot, e.runFrom, os.Getpid()); err != nil {
				e.logf("leave %s: %v", e.runBox, err)
			}
			cancel()
		}
		err := syscall.Exec(e.ThenShell, []string{e.ThenShell, "-l"}, os.Environ())
		fmt.Fprintf(stderr, "tmux-agent: %s: %v\n", e.ThenShell, err)
	}
	return code
}

// launch is Launch without ThenShell; hungUp reports a SIGHUP that the
// launcher passed on.
func (e *Env) launch(a Agent, args, self []string, stderr io.Writer) (code int, hungUp bool) {
	path, err := exec.LookPath(a.Command())
	if err != nil {
		fmt.Fprintf(stderr, "tmux-agent: %v\n", err)
		e.signalStartNow()
		return 127, false
	}
	if e.Pane == "" || proc.InsideAgent(e.Registry.ProcessNames()) {
		argv := append([]string{a.Command()}, args...)
		err := syscall.Exec(path, argv, os.Environ())
		fmt.Fprintf(stderr, "tmux-agent: %s: %v\n", path, err)
		return 126, false
	}
	var agentRuns atomic.Bool
	defer catchStops(&agentRuns)()
	// tmux names the pane after the argv[0] of the terminal's foreground
	// process group leader, which is this launcher. The agent's name there
	// keeps the window name, the flags' owner and the borders as they are
	// without the launcher.
	if name := CommandName(a); len(self) > 0 && self[0] != name {
		if exe, err := os.Executable(); err == nil {
			err = syscall.Exec(exe, append([]string{name}, self[1:]...), os.Environ())
			e.logf("re-exec as %s: %v", name, err)
		}
	}

	oneShot := false
	if o, ok := a.(spec.OneShotter); ok {
		oneShot = o.OneShot(args)
	}
	e.runBox, e.runFrom = e.box()
	e.runStart = e.now()
	if name := e.register(a, args, oneShot); name != "" {
		if n, ok := a.(spec.Namer); ok {
			args = n.WithName(args, name)
		}
	}
	argv := append([]string{a.Command()}, args...)

	// Ctrl-C and Ctrl-\ reach the agent from the terminal; the launcher
	// catches them so it outlives them, and does not ignore them, which the
	// agent would inherit. SIGTERM and SIGHUP are passed on: a kill.
	// The run's watcher follows the agent until it exits; a one-turn run
	// needs none. It takes the pane's watch socket before the agent starts,
	// so the agent's first hook finds it.
	watchCtx, stopWatch := context.WithCancel(context.Background())
	watching := make(chan struct{})
	started := make(chan int, 1)
	go func() {
		defer close(watching)
		defer func() {
			if r := recover(); r != nil {
				e.logf("watch panic: %v", r)
			}
		}()
		if oneShot {
			return
		}
		if err := e.watch(watchCtx, a, 0, started); err != nil {
			e.logf("watch: %v", err)
		}
	}()
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
	agentRuns.Store(true)
	child, err := os.StartProcess(path, argv, &os.ProcAttr{
		Env:   runEnv(os.Getpid()),
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
	})
	if err != nil {
		agentRuns.Store(false)
		signal.Stop(sigs)
		stopWatch()
		<-watching
		fmt.Fprintf(stderr, "tmux-agent: %v\n", err)
		e.finish(a, oneShot, false, 126, "exit 126")
		return 126, false
	}
	pid := child.Pid
	started <- pid
	fwd := startSigForward(sigs, child.Signal)

	ws, err := waitAgent(pid)
	agentRuns.Store(false)
	killed, hungUp := fwd.end()
	stopWatch()
	<-watching
	var desc string
	switch {
	case err != nil:
		code, desc = 1, "lost"
		e.logf("wait for %s: %v", a.Name(), err)
	case ws.Signaled():
		code, desc = 128+int(ws.Signal()), ws.Signal().String()
	default:
		code, desc = ws.ExitStatus(), "exit "+strconv.Itoa(ws.ExitStatus())
	}
	e.finish(a, oneShot, killed, code, desc)
	signal.Stop(sigs)
	close(sigs)
	late := fwd.wait()
	_ = child.Release()
	if late != 0 {
		dieBy(late)
	}
	if err == nil && ws.Signaled() && (e.ThenShell == "" || hungUp) {
		dieBy(ws.Signal())
	}
	return code, hungUp
}

// sigForward passes SIGTERM and SIGHUP to the agent until it ends.
// A closed pane can end the agent (its terminal gone) before the
// hangup reaches the launcher. A kill that comes after the agent ended
// is the launcher's own: it dies by it once its end work is done.
type sigForward struct {
	mu     sync.Mutex
	ended  bool
	killed bool
	hangup bool
	late   atomic.Int64
	signal func(os.Signal) error
	done   chan struct{}
}

func startSigForward(sigs <-chan os.Signal, signalFn func(os.Signal) error) *sigForward {
	f := &sigForward{
		signal: signalFn,
		done:   make(chan struct{}),
	}
	go f.run(sigs)
	return f
}

func (f *sigForward) run(sigs <-chan os.Signal) {
	defer close(f.done)
	for s := range sigs {
		sig, ok := s.(syscall.Signal)
		if !ok || (sig != syscall.SIGTERM && sig != syscall.SIGHUP) {
			continue
		}
		f.mu.Lock()
		if f.ended {
			f.mu.Unlock()
			f.late.Store(int64(sig))
			continue
		}
		// child.Signal uses the child's pidfd on Linux, so a signal arriving
		// in the window after waitAgent reaps the child fails with
		// ErrProcessDone instead of reaching a recycled PID.
		if err := f.signal(sig); err != nil {
			f.mu.Unlock()
			f.late.Store(int64(sig))
			continue
		}
		f.killed = true
		if sig == syscall.SIGHUP {
			f.hangup = true
		}
		f.mu.Unlock()
	}
}

func (f *sigForward) end() (killed, hungUp bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = true
	return f.killed, f.hangup
}

func (f *sigForward) wait() syscall.Signal {
	<-f.done
	return syscall.Signal(f.late.Load())
}

// waitAgent waits for the agent to end. A TUI reads Ctrl-Z as a key and
// stops only itself; the launcher then stops itself the same way, so the
// shell gets the terminal back, and fg continues both.
func waitAgent(pid int) (syscall.WaitStatus, error) {
	for {
		var ws syscall.WaitStatus
		_, err := syscall.Wait4(pid, &ws, syscall.WUNTRACED, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return ws, err
		}
		if !ws.Stopped() {
			return ws, nil
		}
		// A Ctrl-Z the terminal turns into a signal stops the launcher too,
		// and fg continues both; a stop read just before the launcher's own
		// is over by the time it runs again.
		if !proc.IsStopped(pid) {
			continue
		}
		stopSelf(ws.StopSignal())
		// Continued: by fg, which continues the agent too, or by a signal
		// to the launcher alone, which must not leave the agent stopped.
		_ = syscall.Kill(pid, syscall.SIGCONT)
	}
}

// stopGate keeps the launcher's stops out of its time under tmux-agent's
// lock: each hold of the lock takes it shared, a stop takes it whole. A
// launcher the terminal's Ctrl-Z stopped while it held the lock kept it
// until fg, and every tmux-agent call on the server waited for it.
var stopGate sync.RWMutex

// catchStops makes the terminal's Ctrl-Z stop the launcher only outside
// its time under the lock, until the returned func ends that. While the
// agent runs, waitAgent alone stops the launcher, at the agent's stop: a
// Ctrl-Z reaches both, and two stops made fg meet a job that stops again.
// A Ctrl-Z in the moment before the agent starts stops nothing.
func catchStops(agentRuns *atomic.Bool) (end func()) {
	tstp := make(chan os.Signal, 1)
	signal.Notify(tstp, syscall.SIGTSTP)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-tstp:
				if !agentRuns.Load() {
					stopSelf(syscall.SIGTSTP)
				}
			case <-quit:
				return
			}
		}
	}()
	return func() {
		signal.Stop(tstp)
		close(quit)
		<-done
	}
}

// stopSelf stops the launcher with sig, once no hold of the lock runs, and
// returns once it is continued. The signal goes to this thread, so the stop
// takes hold before the call returns. Sent to the process, another thread
// could take it while this one went on to continue the agent, which would
// then meet a terminal that is no longer its own, and stop the whole job
// again. A SIGTSTP stops it by the signal's own action, which the shell
// reports as the job's stop.
func stopSelf(sig syscall.Signal) {
	stopGate.Lock()
	defer stopGate.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if sig == syscall.SIGTSTP {
		stopByTSTP()
		return
	}
	_ = syscall.Tgkill(os.Getpid(), syscall.Gettid(), sig)
}

// sigsetSize is the size of the kernel's signal mask, which rt_sigaction
// takes.
const sigsetSize = 8

// stopByTSTP stops the launcher by SIGTSTP's own action, sent to this
// thread, and puts Go's handler back once it is continued: once Notify
// caught the signal, signal.Reset leaves Go's handler, which drops it. The
// kernel's struct sigaction is 32 bytes on amd64 and arm64, and all zero
// is SIG_DFL; the old one goes back as it was read.
func stopByTSTP() {
	var dfl, old [4]uint64
	if sigactionTSTP(&dfl, &old) != 0 {
		return
	}
	_ = syscall.Tgkill(os.Getpid(), syscall.Gettid(), syscall.SIGTSTP)
	_ = sigactionTSTP(&old, nil)
}

// sigactionTSTP sets SIGTSTP's action to act, and reads the one before
// into old unless that is nil.
func sigactionTSTP(act, old *[4]uint64) syscall.Errno {
	_, _, errno := syscall.RawSyscall6(syscall.SYS_RT_SIGACTION, uintptr(syscall.SIGTSTP),
		uintptr(unsafe.Pointer(act)), uintptr(unsafe.Pointer(old)), sigsetSize, 0, 0)
	return errno
}

// dieBy ends the launcher with the agent's signal. Go's runtime dies from
// SIGINT, SIGTERM and SIGHUP once nothing listens for them, and nothing
// survives SIGKILL; any other signal becomes the shell's 128+n.
func dieBy(sig syscall.Signal) {
	switch sig {
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGKILL:
		signal.Reset(sig)
		_ = syscall.Kill(os.Getpid(), sig)
		time.Sleep(100 * time.Millisecond) // the signal is on its way; if it was ignored at start, fall through
	}
	os.Exit(128 + int(sig))
}

// launchWorkTimeout bounds what the launcher does before a resume and
// records at its run's start and end, after the lock: a lock another
// process keeps for its whole wait must not leave the work no time.
const launchWorkTimeout = 2 * time.Second

// register marks the pane as running this launcher's run, before the agent
// starts, so its first hook finds the run. A run replaces whatever the
// pane's last agent left. It returns the name to start an interactive
// agent under; "" for none.
func (e *Env) register(a Agent, args []string, oneShot bool) (name string) {
	cwd, _ := os.Getwd()
	var head git.Head
	label := attention.Label{Source: GitSource}
	if !oneShot && cwd != "" {
		// Before the lock, which other agents' hooks wait for.
		if h, err := e.headOf(context.Background(), cwd); err == nil {
			head, label = h, gitLabel(h)
		}
	}
	defer e.lock(context.Background())()
	ctx, cancel := context.WithTimeout(context.Background(), launchWorkTimeout)
	defer cancel()
	resume := ""
	if r, ok := a.(Resumer); ok {
		resume = r.ResumedSession(args)
	}
	shot := ""
	if oneShot {
		shot = "1"
	}
	if err := errors.Join(e.dropMove(ctx, e.Pane), e.Core.Report(ctx, e.Pane, attention.Label{Source: handoff.Source})); err != nil {
		e.logf("move: %v", err)
	}
	opts := clearOpts(sessionOpts, afterTurnOpts)
	opts[optAgent] = a.Name()
	opts[optRun] = strconv.Itoa(os.Getpid())
	opts[optOneShot] = shot
	opts[optResume] = resume
	opts[attention.OptBox] = e.runBox
	opts[optStarted] = strconv.FormatInt(e.now().Unix(), 10)
	opts[optCwd] = cwd
	if r, ok := a.(spec.Roler); ok {
		opts[attention.OptRole] = r.Role(args)
	}
	transcript := ""
	if resume != "" && !oneShot {
		transcript = e.resumed(a, resume, opts)
	}
	channel := e.startChannel()
	_, hooks := a.(spec.HookReader)
	switch {
	case !hooks:
		defer e.signalStart(ctx, channel) // no hook tells more than this
	case channel == "":
		opts[OptStarting] = ""
	}
	if hooks && channel != "" {
		// The session's start signals it (or the watcher for a LazyStarter).
		// Run before paneOpts sets @agent_run so readers waiting on @agent_run
		// never observe a stale gone:CHANNEL mark.
		if err := e.holdStart(ctx, channel); err != nil {
			e.logf("start %s: %v", channel, err)
		}
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		e.logf("register run: %v", err)
		return ""
	}
	if e.runBox != "" {
		e.boxEnv().Record(ctx, e.runBox, a.Name(), resume, e.Pane, cwd)
	}
	if !oneShot && cwd != "" {
		if err := e.Core.Report(ctx, e.Pane, label); err != nil {
			e.logf("git label: %v", err)
		}
	}
	if transcript != "" {
		l, err := e.readLive(ctx)
		if err == nil {
			err = e.setShare(ctx, a, transcript, cwd, "", l)
		}
		if err != nil {
			e.logf("resumed share: %v", err)
		}
	}
	if !oneShot {
		if n, ok := a.(spec.Namer); ok {
			var err error
			if name, err = e.nameRun(ctx, a, n.Named(args), resume, projectName(cwd, head), true); err != nil {
				e.logf("name run: %v", err)
			}
		} else if _, ok := a.(spec.SessionRenamer); ok {
			if _, err := e.nameRun(ctx, a, "", resume, projectName(cwd, head), false); err != nil {
				e.logf("name run: %v", err)
			}
		}
	}
	if oneShot {
		// One turn, working from the start; the launcher ends it.
		if _, err := e.flag(ctx, a, attention.Working, ""); err != nil {
			e.logf("flag run: %v", err)
		}
	}
	return name
}

// resumed puts the session a run resumes in opts, before the agent's first
// hook: agy sends none until its first prompt, and a restore saves a pane
// with no resume command as a plain shell. It returns the session's
// transcript, from its record; "" when the record names none.
func (e *Env) resumed(a Agent, session string, opts map[string]string) (transcript string) {
	cmd, ok := ReviveCommand(a, session)
	if !ok {
		return ""
	}
	opts[OptRevive] = cmd
	if e.Store == nil || !store.ValidName(session) {
		return ""
	}
	rec, ok, err := e.Store.Load(a.Name(), session)
	if err != nil {
		e.logf("record %s: %v", session, err)
	}
	if !ok || rec.Transcript == "" {
		return ""
	}
	opts[optSession], opts[optTranscript] = session, rec.Transcript
	return rec.Transcript
}

// finish records the run's end. A kill keeps the pane's session for a
// resume; an agent that ended by itself lets it go. Either way the window
// title the agent set goes, as at the agent's own end. A one-shot run ends as
// done or failed, and an interactive one that failed is flagged; these
// flags have no owner, since the run they report on is over.
func (e *Env) finish(a Agent, oneShot, killed bool, code int, desc string) {
	defer e.lock(context.Background())()
	ctx, cancel := context.WithTimeout(context.Background(), launchWorkTimeout)
	defer cancel()
	// A window its agent asked to close closes once the run's end is
	// done, the last of it: the close ends the launcher too. The flag's
	// end below closes none meanwhile (the watcher has stopped).
	ours, closeWindow := false, e.Core.Close
	e.Core.Close = nil
	defer func() {
		e.Core.Close = closeWindow
		if !ours {
			return
		}
		fctx, fcancel := context.WithTimeout(context.Background(), launchWorkTimeout)
		defer fcancel()
		if err := e.Core.CloseMarked(fctx, e.Pane); err != nil {
			e.logf("close end: %v", err)
		}
	}()
	// The agents this one owns lose their owner now, not at the next
	// sweep: also when the pane is gone (its window closed, which no hook
	// sweeps after).
	defer func() {
		fctx, fcancel := context.WithTimeout(context.Background(), launchWorkTimeout)
		defer fcancel()
		if err := e.sweepOwners(fctx); err != nil {
			e.logf("owners end: %v", err)
		}
	}()
	l, err := e.readLive(ctx)
	if err != nil {
		if isGone(err) {
			// Its window closed: the hook's SessionEnd, if any, may have
			// no window; the log takes the pane's last.
			e.emit(events.Event{Kind: events.SessionEnd, Agent: a.Name(), Reason: string(runEnd(killed))})
		}
		if path, perr := e.heldPath(ctx, e.Pane); perr == nil {
			why := "the agent's run ended"
			if isGone(err) {
				why = "the pane closed"
			}
			if derr := e.dropHeldFile(e.Pane, path, why); derr != nil {
				e.logf("held prompts end: %v", derr)
			}
		}
		// Notify even when the tmux server itself died (no server running).
		e.notifyLeftover(a, live{pane: e.Pane}, e.runBox)
		e.notifySchedules(ctx, a, e.Pane, "", e.runStart)
		return
	}
	if l.run != strconv.Itoa(os.Getpid()) {
		return // another run took the pane
	}
	ours = true
	// A start still waiting learns that the run ended, once the pane says
	// how.
	defer func() {
		if l.starting == "" {
			return
		}
		fctx, fcancel := context.WithTimeout(context.Background(), launchWorkTimeout)
		defer fcancel()
		e.signalStart(fctx, l.starting)
	}()
	if err := e.dropAfterTurn(ctx, e.Pane); err != nil {
		e.logf("after turn end: %v", err)
	}
	if err := e.dropMove(ctx, e.Pane); err != nil {
		e.logf("move end: %v", err)
	}
	if err := e.dropHeldPrompts(ctx, e.Pane, "the agent's run ended"); err != nil {
		e.logf("held prompts end: %v", err)
	}
	var flagErr error
	switch {
	case killed:
	case code != 0:
		_, _, flagErr = e.Core.Set(ctx, e.Pane, attention.Flag{State: attention.Done, Reason: attention.FailedPrefix + desc, Failed: true})
	case oneShot:
		_, _, flagErr = e.Core.Set(ctx, e.Pane, attention.Flag{State: attention.Done, Reason: "finished"})
	default:
		flagErr = e.Core.Clear(ctx, e.Pane)
	}
	if flagErr != nil {
		e.logf("flag end: %v", flagErr)
	}
	// A run that ends without a word from the agent, such as a resume that
	// fails, still gives the window its name back.
	if err := e.releaseTitle(ctx, e.Pane, l); err != nil {
		e.logf("title end: %v", err)
	}
	end := runEnd(killed)
	var opts map[string]string
	if killed {
		opts = clearOpts(runOpts, liveOpts)
	} else {
		opts = clearOpts(runOpts, sessionOpts)
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		e.logf("end run: %v", err)
	}
	if err := e.dropSessionLabels(ctx, e.Pane); err != nil {
		e.logf("git label end: %v", err)
	}
	e.markEnded(a, l, l.session, end, desc)
	e.notifyLeftover(a, l, e.runBox)
	e.notifySchedules(ctx, a, e.Pane, l.session, e.runStart)
}

// runEnd is how a run's session ended: killed by a signal the launcher
// passed on, else exited.
func runEnd(killed bool) spec.End {
	if killed {
		return spec.EndKilled
	}
	return spec.EndExited
}

// boxTimeout bounds the move into the agent's box: past it the agent runs
// outside one.
const boxTimeout = 2 * time.Second

// box moves the launcher into a box of its own (agentbox), so the agent
// and every process it starts are in it, whatever repository they run in:
// jobgate caps the box while a measurement runs elsewhere. It returns the
// box's name, "" when the machine has none to give (no user systemd): the
// agent then runs as before; and the cgroup the launcher left.
func (e *Env) box() (name, from string) {
	ctx, cancel := context.WithTimeout(context.Background(), boxTimeout)
	defer cancel()
	name, from, err := agentbox.Create(ctx, proc.Root, os.Getpid())
	if err != nil {
		e.logf("box: %v", err)
		return "", ""
	}
	return name, from
}
