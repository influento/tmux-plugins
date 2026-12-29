package agent

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
)

// A watcher keeps what a pane shows of its agent live while the agent
// runs, from what the agent sends no hook for: a turn the user cuts short,
// a subagent the user stops, the context used by each model call, the
// title, a branch switched from elsewhere, the runs the agent starts
// outside its subagents, and a turn that ended with no word in the
// transcript, from the file the agent keeps for its process (Idler). It
// follows the agent's files with inotify, the runs with pidfds, and hooks
// wake it through a socket; it has no steady poll loop, only short timers
// for screen-only states (checkStartup at 100 ms while a LazyStarter
// starts, newChat at 500 ms after a file change, and approvalCheck up to
// 2 s while waiting on an approval prompt) and active retries/steps.
// The launcher runs one beside its agent; an agent started without the
// launcher gets one of its own (tmux-agent watch).

// watchDelay gathers a burst of changes into one look: the agent writes
// its transcript in pieces.
const watchDelay = 100 * time.Millisecond

// gitRetryDelay is long beside git.Timeout: the read holds up the watcher's
// look, and a folder on a disk that hangs times out each time.
const gitRetryDelay = 30 * time.Second

// startupPoll is how often the watcher checks a LazyStarter's screen while
// `tmux-agent start` waits for its TUI to be ready.
const startupPoll = 100 * time.Millisecond

// checkStartup signals a waiting `tmux-agent start` once a LazyStarter's TUI
// renders its input box. The caller holds the lock.
func (e *Env) checkStartup(ctx context.Context, w *watchState, l live) error {
	ls, ok := w.a.(spec.LazyStarter)
	if !ok || l.starting == "" {
		return nil
	}
	screen, err := e.Tmux.Output(ctx, "capture-pane", "-p", "-t", e.Pane)
	if err != nil {
		return err
	}
	if ls.StartupReady(screen) {
		e.signalStart(ctx, l.starting)
		return nil
	}
	w.again.Reset(startupPoll)
	return nil
}

// Watch follows the pane's agent until ctx ends, the pane goes, or, when
// agentPid is not 0, that process exits: its session then ends as one gone
// without a word. It returns ErrWatched, at once, when the pane has a live
// watcher already.
func (e *Env) Watch(ctx context.Context, a Agent, agentPid int) error {
	return e.watch(ctx, a, agentPid, nil)
}

// watch is Watch for a launcher, which starts its watcher before its
// agent: started gives the agent's pid once it runs.
func (e *Env) watch(ctx context.Context, a Agent, agentPid int, started <-chan int) error {
	path := watchSocket(e.getenv, e.Pane)
	if path == "" {
		return errors.New("watch: no tmux server or pane")
	}
	conn, release, err := listenWakes(path)
	if err != nil {
		return err
	}
	defer release()
	wakes := make(chan string, 8)
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return // closed
			}
			if word := string(buf[:n]); word != wakePing {
				select {
				case wakes <- word:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	files, err := newFileWatch()
	if err != nil {
		return err
	}
	defer files.close()
	exits := newExitWatch()
	defer exits.close()
	var agentExited <-chan int
	if agentPid > 0 {
		agentExit := newExitWatch()
		defer agentExit.close()
		agentExit.set([]int{agentPid})
		agentExited = agentExit.exited
	}

	again := time.NewTimer(time.Hour)
	again.Stop()
	defer again.Stop()
	handoff := time.NewTimer(time.Hour)
	handoff.Stop()
	defer handoff.Stop()
	heldLook := time.NewTimer(time.Hour)
	heldLook.Stop()
	defer heldLook.Stop()
	gitAgain := time.NewTimer(time.Hour)
	gitAgain.Stop()
	defer gitAgain.Stop()
	w := &watchState{a: a, process: agentPid, processAt: time.Now(), files: files, exits: exits, start: startFolder(agentPid), again: again, handoff: handoff, heldLook: heldLook, gitAgain: gitAgain, prepared: make(chan *prepRun, 1)}
	defer func() {
		w.endPrep()
		e.closedMove(ctx, w.record)
	}()
	if err := e.look(ctx, w, true, false); err != nil {
		switch {
		case ctx.Err() != nil:
			return nil
		case isGone(err):
			return e.watchEnded(ctx, w)
		}
		e.logf("watch %s: %v", e.Pane, err)
	}
	timer := time.NewTimer(watchDelay)
	timer.Stop()
	defer timer.Stop()
	pending, scan, git := false, false, false
	for {
		select {
		case <-ctx.Done():
			return nil
		case pid := <-started:
			started = nil
			w.process, w.processAt = pid, time.Now()
		case word := <-wakes:
			scan = scan || word != wakeLook
			if word == wakeLook {
				if _, ok := w.a.(spec.ApprovalReader); ok {
					w.approvalChecks = approvalChecks
				}
			}
		case <-again.C:
		case <-handoff.C:
		case <-heldLook.C:
		case <-gitAgain.C:
			w.cwd = "" // follow reads the folder again
			git = true
		case p := <-w.prepared:
			p.done = true
		case p := <-files.changes:
			if w.gitDir != "" && p == w.gitDir {
				git = true
			} else if _, ok := w.a.(spec.ApprovalReader); ok {
				w.approvalChecks = approvalChecks
			}
			w.chatChecks = chatChecks
		case <-agentExited:
			return e.watchEnded(ctx, w)
		case <-exits.exited:
			scan = true
		case <-timer.C:
			pending = false
			err := e.look(ctx, w, scan, git)
			scan, git = false, false
			switch {
			case err == nil:
			case ctx.Err() != nil:
				return nil
			case isGone(err):
				return e.watchEnded(ctx, w)
			default:
				e.logf("watch %s: %v", e.Pane, err) // the next change tries again
			}
			continue
		}
		if !pending {
			pending = true
			timer.Reset(watchDelay)
		}
	}
}

// watchState is what a watcher follows now.
type watchState struct {
	a              Agent
	process        int        // the agent's process, once known: its status file
	processAt      time.Time  // when the watcher first knew it
	asked          idleAnswer // this look's, from before the lock
	files          *fileWatch
	exits          *exitWatch
	transcript     string // the session's transcript the files follow
	cwd            string // the folder the git folder was read for
	gitDir         string
	start          string        // the folder the agent process started in
	again          *time.Timer   // a look asked for another
	handoff        *time.Timer   // a move's next step is due
	heldLook       *time.Timer   // a prompt held behind a draft is due a look
	gitAgain       *time.Timer   // a checkout git did not read in time is due another read
	heldNext       time.Duration // when heldStep looks again; 0 for never
	heldTyped      bool          // a typed --wait prompt stays in the hold file until consumed or typedKeep
	noBoxSince     time.Time     // since when heldStep reads no input box; zero while it reads one
	record         string        // of the pane's move, as the last look saw it
	prep           *prepRun      // the run that prepares the session a move goes to
	prepared       chan *prepRun
	arrivedAt      time.Time // when a switch was seen to have happened, its hook not yet
	idleAt         time.Time // when a handoff turn was seen over, its end not yet
	wake           wakeState
	goal           spec.GoalRead // the last read of the session's goal
	given          []held        // given to the session; the box can still hold their text
	next           time.Duration // when the look's steps are due again; 0 for never
	approvalChecks int           // remaining delayed checks after PreToolUse or a file change for ApprovalReader
	chatChecks     int           // remaining looks for an EmptyChatReader's new chat after a file changed
	approvalWait   bool          // true while NeedsYou was set by ApprovalReader
	approvalReason string        // the reason approvalWait's flag was set with
}

// watchEnded is a watcher's last work, at its agent's exit or its pane's
// close, whichever it sees first: an agent outside the launcher has no
// launcher's end to do it.
func (e *Env) watchEnded(ctx context.Context, w *watchState) error {
	w.endPrep()
	if err := e.SweepAgents(ctx); err != nil && !isGone(err) {
		return err
	}
	// The pane's owner goes, as at a launcher's end: an agent typed there
	// next is another one. The agents this one owns lose their owner now.
	if err := e.dropOwner(ctx, e.Pane); err != nil && !isGone(err) {
		return err
	}
	if err := e.SweepOwners(ctx); err != nil && !isGone(err) {
		return err
	}
	return nil
}

// heldLookStep runs heldStep, and sets the timer of its next look.
func (e *Env) heldLookStep(ctx context.Context, w *watchState, l live) (typed bool, err error) {
	typed, err = e.heldStep(ctx, w, l)
	if w.heldNext > 0 {
		w.heldLook.Reset(w.heldNext)
	} else {
		w.heldLook.Stop()
	}
	return typed, err
}

// moveLookStep runs moveStep, and sets the timer of its next look.
func (e *Env) moveLookStep(ctx context.Context, w *watchState, l live) error {
	err := e.moveStep(ctx, w, l)
	if w.next > 0 {
		w.handoff.Reset(w.next)
	}
	return err
}

// readCheckout follows the pane's folder to its git folder and, with git,
// reads its label, for a look that has yet to take the lock: git can take
// git.Timeout for each read, and every hook would wait for it. The git
// folder is watched before the label is read, so a branch switched during
// the read wakes the next look. It returns the pane as it was before the
// reads; one it cannot read is left to the locked half.
func (e *Env) readCheckout(ctx context.Context, w *watchState, git bool) (before live, label *attention.Label) {
	before, err := e.readLive(ctx)
	if err != nil {
		return live{}, nil
	}
	cwd := w.folderOf(before)
	if cwd != w.cwd {
		w.follow(ctx, e, w.transcript, cwd)
	}
	if git && cwd != "" {
		l := e.gitLabelOf(ctx, cwd, func() string { return w.start })
		label = &l
	}
	return before, label
}

// folderOf is the folder whose checkout the watcher follows: none in a pane
// that is not its agent's.
func (w *watchState) folderOf(l live) string {
	if l.agent != w.a.Name() {
		return ""
	}
	return l.cwd
}

// reportGit sets the git label readCheckout read, if any. The caller holds
// the lock.
func (e *Env) reportGit(ctx context.Context, label *attention.Label) error {
	if label == nil {
		return nil
	}
	return e.Core.Report(ctx, e.Pane, *label)
}

// look brings the pane up to date with its agent's files: a turn cut
// short, the context share, subagents that ended, a new name to type in,
// and the prompts held behind a draft; with
// scan, the runs below the agent; with git, the branch. It follows the
// files of the session it finds before it reads them, so a write during
// the read wakes the next look, and also when a step then fails: the
// next change is the next try. A pane it cannot read keeps what it
// followed.
func (e *Env) look(ctx context.Context, w *watchState, scan, git bool) error {
	before, label := e.readCheckout(ctx, w, git)
	w.asked = idleAnswer{}
	if before.agent == w.a.Name() {
		w.asked = e.askIdle(ctx, w.a, w.process, before)
	}
	l, hasSession, err := e.lookLocked(ctx, w, before, label)
	if err != nil || !hasSession || !scan {
		return err
	}
	runs, ended, err := e.nestedFor(ctx, e.Pane, l)
	if err != nil {
		return err
	}
	w.exits.set(runs)
	if ended {
		w.again.Reset(time.Millisecond) // a move goes on from the turn's end
	}
	return nil
}

// lookLocked runs the locked half of look and reports whether the pane has
// an active session whose nested runs may be scanned after unlocking. before
// and label are readCheckout's.
func (e *Env) lookLocked(ctx context.Context, w *watchState, before live, label *attention.Label) (live, bool, error) {
	defer e.lock(ctx)()
	l, err := e.readLive(ctx)
	if err != nil {
		w.followFiles(e, w.transcript) // a file put in place of one is watched again
		return live{}, false, err
	}
	if cwd := w.folderOf(l); cwd == "" {
		w.cwd, w.gitDir, label = "", "", nil
	} else if cwd != w.cwd || label != nil && l.labels != before.labels {
		// A hook moved the pane, or set a label that can be newer than the
		// one read, meanwhile: read again, without the lock.
		label = nil
		w.gitAgain.Reset(time.Millisecond)
	}
	if l.agent != w.a.Name() || l.transcript == "" {
		return live{}, false, e.lookNoSession(ctx, w, l, label)
	}
	w.record = l.move
	if ended, err := e.newChat(ctx, w, l); err != nil || ended {
		w.followFiles(e, "")
		return live{}, false, err
	}
	l, err = e.lookSession(ctx, w, l, label)
	return l, true, err
}

// lookNoSession handles a pane with no session of this agent yet, or no more,
// or on its way to a new one (which only the process's file tells when the
// start hook fails). The caller holds the lock.
func (e *Env) lookNoSession(ctx context.Context, w *watchState, l live, label *attention.Label) error {
	var err error
	if l.agent == w.a.Name() {
		w.followFiles(e, "")
		if l.starting != "" {
			err = e.checkStartup(ctx, w, l)
		}
		err = errors.Join(err, e.reportGit(ctx, label))
		// agy sends its first hook only at its first prompt: a
		// prompt held behind its trust dialog waits for none.
		_, herr := e.heldLookStep(ctx, w, l)
		err = errors.Join(err, herr)
	} else {
		w.followFiles(e, "")
		w.heldLook.Stop()
		w.heldTyped = false
		w.noBoxSince = time.Time{}
	}
	if l.move != "" {
		err = errors.Join(err, e.moveLookStep(ctx, w, l))
	}
	return err
}

// lookSession brings a pane with an active transcript up to date. The caller
// holds the lock.
func (e *Env) lookSession(ctx context.Context, w *watchState, l live, label *attention.Label) (live, error) {
	w.followFiles(e, l.transcript)
	err := errors.Join(
		e.checkStartup(ctx, w, l), // a resume's launcher gave the pane its transcript
		e.cutShort(ctx, e.Pane, w.a, l.session, l.transcript),
		e.wentIdle(ctx, w, l),
		e.approvalCheck(ctx, w, l),
		e.typeName(ctx, w, l),
		e.setShare(ctx, w.a, l.transcript, l.cwd, w.start, l),
		e.endedSubagents(ctx, w.a, l),
	)
	refresh := func() {
		if now, rerr := e.readLive(ctx); rerr != nil {
			err = errors.Join(err, rerr)
		} else {
			l = now
		}
	}
	// A step above can end the turn, which a move goes on from, or type
	// in a name, which a held prompt waits for.
	refresh()
	typed, herr := e.heldLookStep(ctx, w, l)
	err = errors.Join(err, herr)
	if typed {
		refresh()
	}
	warm, cerr := e.cacheStep(ctx, w, l)
	l.warm = warm
	err = errors.Join(err, cerr, e.moveLookStep(ctx, w, l), e.reportGit(ctx, label))
	return l, err
}

// follow points the file watch at the git folder of cwd, and at the files
// followFiles does. It runs git when cwd is new: never under the lock.
func (w *watchState) follow(ctx context.Context, e *Env, transcript, cwd string) {
	if cwd != w.cwd {
		w.cwd, w.gitDir = cwd, ""
		if cwd != "" {
			// checkoutOf reads the start folder when cwd fails: its answer
			// hides that cwd only timed out.
			var cwdErr error
			read := func() (h git.Head, err error) {
				h, cwdErr = e.headOf(ctx, cwd)
				return h, cwdErr
			}
			h, err := e.checkoutOf(ctx, cwd, read, func() string { return w.start })
			if err == nil {
				w.gitDir = h.Dir
			}
			if errors.Is(errors.Join(cwdErr, err), context.DeadlineExceeded) {
				w.gitAgain.Reset(cmp.Or(e.gitRetry, gitRetryDelay))
			}
		}
	}
	w.followFiles(e, transcript)
}

// followFiles points the file watch at the session's transcript and the
// agent's other files for it, and at the git folder follow found. A
// transcript or status file not there yet (an agent can write the first at
// the first prompt, the second after its start hook) is watched through its
// folder, for its name alone, until a look finds it.
func (w *watchState) followFiles(e *Env, transcript string) {
	w.transcript = transcript
	paths := map[string]func(string) bool{}
	// entry watches dir for name, beside what dir is watched for already.
	entry := func(dir, name string) {
		keep, ok := paths[dir]
		if ok && keep == nil {
			return // every entry
		}
		paths[dir] = func(n string) bool { return n == name || ok && keep(n) }
	}
	// file watches path, through its folder while it is not there.
	file := func(path string) {
		paths[path] = nil
		if _, err := os.Lstat(path); err != nil {
			entry(filepath.Dir(path), filepath.Base(path))
		}
	}
	if transcript != "" {
		file(transcript)
		if fw, ok := w.a.(spec.FileWatcher); ok {
			for _, p := range fw.WatchedFiles(transcript) {
				paths[p] = nil
			}
		}
	}
	if id, ok := w.a.(spec.Idler); ok && w.process > 0 {
		if status := id.StatusFile(w.process, e.getenv); status != "" {
			file(status)
		}
	}
	if w.gitDir != "" {
		entry(w.gitDir, "HEAD")
	}
	w.files.set(paths)
}

// wentIdle ends the pane's working turn when the agent's process went idle
// after the flag was set, with no word in the transcript: Esc before the
// first token. A turn held by the agent's turn-end hooks ends as done. A
// turn held by nested runs or background tasks stays, and so does a working
// one while subagents run. The caller holds the lock.
func (e *Env) wentIdle(ctx context.Context, w *watchState, l live) error {
	id, ok := w.a.(spec.Idler)
	if !ok || w.process <= 0 || l.flag != attention.Working {
		return nil
	}
	idle := func() (time.Time, bool) { return e.idleSince(ctx, w.a, id, w.process, l, w.asked) }
	switch l.heldBy {
	case "":
		if len(l.subagents) > 0 {
			return nil
		}
		return e.endTurnAt(ctx, e.Pane, w.a, l.session, idle, attention.Working)
	case heldHooks:
		ended, err := e.endHooksHeld(ctx, e.Pane, w.a, l, idle)
		if err != nil {
			return err
		}
		if !ended && id.StatusFile(w.process, e.getenv) == "" {
			w.again.Reset(time.Second)
		}
		return nil
	}
	return nil
}

// idleAnswer is what an Idler with no StatusFile said of session.
type idleAnswer struct {
	session string
	at      time.Time
	ok      bool
}

// askIdle asks an Idler with no StatusFile when agent a's process pid went
// idle, if the pane, as before says, has a turn that its answer can end. The
// caller does not hold the lock: a server that stalls would keep every hook
// waiting. An answer that a new turn makes old ends nothing, as it is from
// before that turn's flag.
func (e *Env) askIdle(ctx context.Context, a Agent, pid int, before live) idleAnswer {
	id, ok := a.(spec.Idler)
	if !ok || pid <= 0 || before.flag != attention.Working || id.StatusFile(pid, e.getenv) != "" {
		return idleAnswer{}
	}
	if before.heldBy != heldHooks && (before.heldBy != "" || len(before.subagents) > 0) {
		return idleAnswer{}
	}
	at, ok := id.IdleSince(ctx, pid, before.session, e.getenv)
	return idleAnswer{session: before.session, at: at, ok: ok}
}

// idleSince is when agent a's process pid went idle in the pane's session,
// also one that idles while its subagents run. asked is askIdle's answer,
// which counts for an agent with no StatusFile. The caller holds the lock.
func (e *Env) idleSince(ctx context.Context, a Agent, id spec.Idler, pid int, l live, asked idleAnswer) (time.Time, bool) {
	if at, ok := awaitsSubagents(a, l); ok {
		return at, true
	}
	if id.StatusFile(pid, e.getenv) == "" {
		return asked.at, asked.ok && asked.session == l.session
	}
	return id.IdleSince(ctx, pid, l.session, e.getenv)
}

// awaitsSubagents reports since when the pane's agent idles at its prompt
// while its subagents run, as its adapter tells (SubagentWaiter).
func awaitsSubagents(a Agent, l live) (time.Time, bool) {
	sw, ok := a.(spec.SubagentWaiter)
	if !ok || len(l.subagents) == 0 {
		return time.Time{}, false
	}
	return sw.AwaitsSubagents(l.transcript)
}

// After a file change, newChat looks at the screen again chatChecks times,
// chatRecheck apart, for a new chat the agent draws after its write.
const (
	chatChecks  = 6
	chatRecheck = 500 * time.Millisecond
)

// newChat ends the pane's session when its idle agent opened a new, empty
// chat, which sends no hook (EmptyChatReader): what the panel shows of the
// old session goes, and the old session's record ends as one the user
// ended. The pane stays the agent's, in its folder and checkout, until the
// new chat's first prompt starts its session. A working turn's screen is
// not looked at. Held prompts stay, as at a SessionEnd. The caller holds
// the lock.
func (e *Env) newChat(ctx context.Context, w *watchState, l live) (bool, error) {
	ec, ok := w.a.(spec.EmptyChatReader)
	if !ok || l.flag == attention.Working {
		w.chatChecks = 0
		return false, nil
	}
	screen, err := e.screen(ctx, e.Pane)
	if err != nil {
		return false, err
	}
	if !ec.EmptyChat(screen) {
		// The agent writes the file that woke this look before it draws
		// the new chat.
		if w.chatChecks > 0 {
			w.chatChecks--
			w.again.Reset(chatRecheck)
		}
		return false, nil
	}
	w.chatChecks = 0
	if err := e.clearEmptyChat(ctx, w.a, l); err != nil {
		return false, err
	}
	return true, nil
}

// clearEmptyChat ends the pane's session for an EmptyChatReader whose
// screen shows a fresh empty chat. The caller holds the lock.
func (e *Env) clearEmptyChat(ctx context.Context, a Agent, l live) error {
	if err := e.dropAfterTurn(ctx, e.Pane); err != nil {
		return err
	}
	if err := e.Core.Clear(ctx, e.Pane); err != nil {
		return err
	}
	opts := clearOpts(sessionOpts, []string{attention.OptIdleAt, attention.OptWarm, attention.OptHandoffAt, OptArmed})
	delete(opts, optAgent)
	delete(opts, optCwd)
	opts[optCleared] = or(l.session, l.cleared)
	if l.name == "" {
		if err := e.releaseTitle(ctx, e.Pane, l); err != nil {
			return err
		}
		opts[optNamed] = ""
	}
	if err := e.paneOpts(ctx, opts); err != nil {
		return err
	}
	if err := e.Core.Report(ctx, e.Pane, jobsLabel(e.managedJobCount(e.Pane))); err != nil {
		return err
	}
	e.markEnded(a, l, l.session, spec.EndExited, "")
	e.changed(ctx)
	return nil
}

// After a tool start or a file change, approvalCheck looks at a working
// agent's screen approvalChecks times: at once, then after each of
// approvalDelays. approvalRecheck is the time between looks at a prompt
// that waits on the user.
const (
	approvalChecks  = 1 + len(approvalDelays)
	approvalRecheck = 2 * time.Second
)

var approvalDelays = [...]time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}

// approvalDelay is how long to wait for the next look when left looks,
// one at least, remain.
func approvalDelay(left int) time.Duration {
	return approvalDelays[len(approvalDelays)-left]
}

// approvalCheck inspects the pane's screen for an ApprovalReader's
// permission prompt after a tool start (PreToolUse) or a transcript change,
// flagging needs-you while it waits on the user and flipping back to working
// if the prompt disappears before PostToolUse fires (for example, a slow
// approved command). The caller holds the lock.
func (e *Env) approvalCheck(ctx context.Context, w *watchState, l live) error {
	ar, ok := w.a.(spec.ApprovalReader)
	if !ok {
		return nil
	}
	switch {
	case l.flag == attention.Working:
		w.approvalWait = false
		if w.approvalChecks <= 0 {
			return nil
		}
		screen, err := e.screen(ctx, e.Pane)
		if err != nil {
			return err
		}
		if reason, waiting := ar.ApprovalPrompt(screen); waiting {
			w.approvalChecks = 0
			w.approvalWait, w.approvalReason = true, reason
			w.again.Reset(approvalRecheck)
			return e.needsInput(ctx, w.a, spec.Event{Kind: spec.NeedsInput, Reason: reason}, l.session)
		}
		w.approvalChecks--
		if w.approvalChecks > 0 {
			w.again.Reset(approvalDelay(w.approvalChecks))
		}
	// Another needs-you can replace the prompt's between two looks, also in
	// the same words: a turn's asks.
	case l.flag == attention.NeedsYou && w.approvalWait && l.flagReason == w.approvalReason && l.asks == "":
		screen, err := e.screen(ctx, e.Pane)
		if err != nil {
			return err
		}
		if _, waiting := ar.ApprovalPrompt(screen); waiting {
			w.again.Reset(approvalRecheck)
			return nil
		}
		w.approvalWait = false
		return e.markWorking(ctx, w.a, l.session)
	default:
		w.approvalChecks = 0
		w.approvalWait = false
	}
	return nil
}

// endedSubagents takes out of the pane's running subagents those whose
// files say they ended, as one the user stopped, and has their records
// filled. The caller holds the lock.
func (e *Env) endedSubagents(ctx context.Context, a Agent, l live) error {
	sr, ok := a.(spec.SubagentReader)
	if !ok || len(l.subagents) == 0 {
		return nil
	}
	var running, ended []string
	for _, id := range l.subagents {
		if sr.SubagentEnded(l.transcript, id) != "" {
			ended = append(ended, id)
		} else {
			running = append(running, id)
		}
	}
	if len(ended) == 0 {
		return nil
	}
	e.subagentsEnded(a, l.session, l.transcript, ended)
	return e.setRunning(ctx, running)
}

// nestedFor brings the pane's list of nested runs up to date, ends its
// held turn when they all ended, and returns their pids.
func (e *Env) nestedFor(ctx context.Context, pane string, l live) (pids []int, ended bool, err error) {
	tree := proc.ProcessTree()
	if tree == nil {
		return nil, false, nil
	}
	pids, changed, ended, err := e.syncNested(ctx, pane, l.panePid, l.nested, l.heldBy, e.Registry.ProcessNames(), tree, proc.ProcessTree)
	if changed {
		e.changed(ctx)
	}
	return pids, ended, err
}

// WatchAll starts a watcher for each agent pane that has none: agents
// started before tmux-agent had watchers, or whose watcher died. A
// one-turn run gets none.
func (e *Env) WatchAll(ctx context.Context) error {
	if e.Watcher == nil {
		return nil
	}
	format := strings.Join([]string{"#{pane_id}", "#{pane_pid}", "#{" + optAgent + "}", "#{" + optOneShot + "}"}, "\x1f")
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", format)
	if err != nil {
		return err
	}
	var tree proc.Tree
	names := e.Registry.ProcessNames()
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(line, "\x1f", 4)
		if len(f) < 4 || f[2] == "" || f[3] == "1" {
			continue
		}
		a, ok := e.Registry.Lookup(f[2])
		if !ok || e.wake(f[0], wakePing) {
			continue
		}
		panePid, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		if tree == nil {
			if tree = proc.ProcessTree(); tree == nil {
				return nil // no process table to find the agents in
			}
		}
		if pid := proc.FirstAgentBelow(panePid, names, tree); pid > 0 {
			e.Watcher(a, f[0], pid)
		}
	}
	return nil
}

// startFolder is the folder of process pid, or of this process for 0: the
// launcher starts its agent in its own.
func startFolder(pid int) string {
	if pid == 0 {
		dir, _ := os.Getwd() // unknown: the session's folder stands in
		return dir
	}
	dir, _ := os.Readlink(filepath.Join(proc.Root, strconv.Itoa(pid), "cwd")) // the same
	return dir
}
