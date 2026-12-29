package agent

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Sweep ends the sessions of agents gone without a word, clears the flags
// of turns the user cut short, raises the alarm for moves nobody follows,
// and counts the agents each agent started: no hook reports any of these.
// One that fails stops none of the others.
func (e *Env) Sweep(ctx context.Context) error {
	return errors.Join(
		e.SweepAgents(ctx),
		e.SweepOwners(ctx),
		e.SweepTurns(ctx),
		e.SweepMoves(ctx),
		e.SweepNested(ctx),
	)
}

// SweepTitles keeps window titles tied to running agents. A window that
// carries an agent's title but runs no agent gets its automatic name back:
// a pane killed with the agent inside says nothing on its way out. The
// other way round, an agent running under tmux's automatic name gets its
// session's recorded title back.
func (e *Env) SweepTitles(ctx context.Context) error {
	// Most sweeps find nothing to do, and need no lock for that.
	if fixes, err := e.titleFixes(ctx); err != nil || len(fixes) == 0 {
		return err
	}
	defer e.lock(ctx)()
	// An agent can have started or named its window before the lock.
	fixes, err := e.titleFixes(ctx)
	if err != nil {
		return err
	}
	for _, args := range fixes {
		if _, err := e.Tmux.Run(ctx, args...); err != nil && !isGone(err) {
			return err
		}
	}
	return nil
}

// titleFixes is the tmux command for each window whose title SweepTitles
// has to change.
func (e *Env) titleFixes(ctx context.Context) ([][]string, error) {
	format := strings.Join([]string{
		"#{window_id}", "#{window_name}", "#{" + OptTitle + "}", "#{automatic-rename}",
		"#{pane_id}", "#{pane_current_command}", "#{" + optAgent + "}", "#{" + optSession + "}",
	}, "\x1f")
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", format)
	if err != nil {
		return nil, err
	}
	type pane struct{ id, agent, session string }
	type window struct {
		id, name, title string
		auto            bool
		agents          []pane // panes running an agent
	}
	var order []string
	windows := map[string]*window{}
	commands := e.Registry.CommandNames()
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(l, "\x1f", 8)
		if len(f) < 8 {
			continue
		}
		w, ok := windows[f[0]]
		if !ok {
			w = &window{id: f[0], name: f[1], title: f[2], auto: f[3] == "1"}
			windows[f[0]] = w
			order = append(order, f[0])
		}
		cmd, launched := f[5], f[6]
		if cmd != "" && (slices.Contains(commands, cmd) || (launched != "" && cmd == CommandName(e.Registry.Get(launched)))) {
			w.agents = append(w.agents, pane{id: f[4], agent: launched, session: f[7]})
		}
	}
	var fixes [][]string
	for _, id := range order {
		w := windows[id]
		switch {
		case w.title != "" && len(w.agents) == 0:
			args := []string{"set-option", "-wu", "-t", w.id, OptTitle}
			if w.title == w.name {
				args = append(args, ";", "set-option", "-w", "-t", w.id, "automatic-rename", "on")
			}
			fixes = append(fixes, args)
		case w.auto && len(w.agents) > 0 && e.Store != nil:
			for _, p := range w.agents {
				title := e.recordedTitle(p.agent, p.session)
				if title == "" {
					continue
				}
				fixes = append(fixes, append(renameWindow(w.id, title), ";",
					"set-option", "-w", "-t", w.id, OptTitle, title, ";",
					"set-option", "-p", "-t", p.id, optNamed, title))
				break
			}
		}
	}
	return fixes, nil
}

func (e *Env) recordedTitle(agent, session string) string {
	if e.Store == nil || agent == "" || session == "" {
		return ""
	}
	r, ok, err := e.Store.Load(agent, session)
	if err != nil || !ok {
		return ""
	}
	return r.Title
}

// SweepAgents lets go of the session of each pane whose agent is gone
// without a word, as one killed or crashed outside the launcher: the resume
// command goes, so a restore does not bring the session back, and so do the
// session's pane options and the window title its agent set. The launcher
// ends its own runs: a pane whose launcher still runs, or whose run was
// killed (the session's record says so), keeps its session. A stopped agent
// is not gone. Flags are left to the core's sweep. A pane where an agent
// started without the launcher runs, before its first hook, becomes the
// agent's (adoptDirect).
func (e *Env) SweepAgents(ctx context.Context) error {
	format := strings.Join([]string{
		"#{pane_id}", "#{pane_pid}", "#{" + optAgent + "}", "#{" + optRun + "}", "#{" + optSession + "}",
		"#{pane_current_command}", "#{pid}",
	}, "\x1f")
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", format)
	if err != nil {
		return err
	}
	var maybe, direct []sweepPane
	livePanes := map[string]bool{}
	liveSessions := map[string]bool{}
	server := e.server()
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(l, "\x1f", 7)
		if len(f) < 7 {
			continue
		}
		livePanes[f[0]] = true
		if f[4] != "" {
			liveSessions[f[4]] = true
		}
		if server == 0 {
			server = atoi(f[6])
		}
		if launcherRunning(f[3]) {
			continue
		}
		pid, err := strconv.Atoi(f[1])
		if err != nil {
			pid = 0 // a dead pane kept (remain-on-exit): no process left
		}
		if f[2] == "" {
			if a, ok := e.byCommand(f[5]); ok && pid > 0 {
				direct = append(direct, sweepPane{id: f[0], pid: pid, agent: a.Name()})
			}
			continue
		}
		maybe = append(maybe, sweepPane{id: f[0], pid: pid, agent: f[2], session: f[4]})
	}
	if err := e.pruneHeldFiles(ctx, server, livePanes); err != nil {
		return err
	}
	if err := e.pruneSessionFiles(server, liveSessions); err != nil {
		return err
	}
	if len(maybe) == 0 && len(direct) == 0 {
		return nil
	}
	adopted, err := e.sweepLocked(ctx, maybe, direct)
	for _, p := range adopted {
		if gerr := e.labelAdopted(ctx, p); gerr != nil && !isGone(gerr) {
			err = errors.Join(err, gerr)
		}
	}
	return err
}

func (e *Env) pruneSessionFiles(server int, liveSessions map[string]bool) error {
	if e.Registry == nil {
		return nil
	}
	now := e.now()
	var errs []error
	for _, a := range e.Registry.Agents() {
		if c, ok := a.(spec.SessionCleaner); ok {
			if err := c.PruneSessions(server, liveSessions, now, e.getenv); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// sweepPane is a pane SweepAgents looks at.
type sweepPane struct {
	id, agent, session string
	pid                int
	dir                string // the folder of an adopted pane's agent
}

// sweepLocked is the part of SweepAgents that holds the lock: it lets go of
// the sessions in maybe whose agent is gone, and returns the panes of direct
// that became their agent's, which still need their git label.
func (e *Env) sweepLocked(ctx context.Context, maybe, direct []sweepPane) (adopted []sweepPane, err error) {
	// The processes are read under the lock: an agent that starts in the
	// pane now is there before its first hook can write.
	defer e.lock(ctx)()
	tree := proc.ProcessTree()
	if tree == nil {
		return nil, nil // no process table to tell a gone agent by
	}
	names := e.Registry.ProcessNames()
	for _, p := range direct {
		p.dir, err = e.adoptDirect(ctx, p.id, p.agent, proc.FirstAgentBelow(p.pid, names, tree))
		if err != nil && !isGone(err) {
			return adopted, err
		}
		if p.dir != "" {
			adopted = append(adopted, p)
		}
	}
	for _, p := range maybe {
		if p.pid > 0 && proc.HasAgentBelow(p.pid, names, tree) || e.wasKilled(p.agent, p.session) {
			continue
		}
		l, err := e.liveOf(ctx, p.id)
		if err != nil {
			if isGone(err) {
				continue
			}
			return adopted, err
		}
		if l.agent == "" || launcherRunning(l.run) {
			continue // a run started meanwhile
		}
		if err := e.releaseTitle(ctx, p.id, l); err != nil && !isGone(err) {
			return adopted, err
		}
		if err := e.dropMove(ctx, p.id); err != nil && !isGone(err) {
			return adopted, err
		}
		if err := e.dropHeldPrompts(ctx, p.id, "the agent is gone"); err != nil && !isGone(err) {
			return adopted, err
		}
		opts := clearOpts(runOpts, sessionOpts, afterTurnOpts)
		if err := e.optsOf(ctx, p.id, opts); err != nil && !isGone(err) {
			return adopted, err
		}
		if err := e.dropSessionLabels(ctx, p.id); err != nil && !isGone(err) {
			return adopted, err
		}
		e.markEnded(e.Registry.Get(p.agent), l, p.session, spec.EndUnknown, "")
		e.notifyLeftover(e.Registry.Get(p.agent), l, l.box)
		e.notifySchedules(ctx, e.Registry.Get(p.agent), p.id, p.session, e.now())
		if err := e.Core.CloseMarked(ctx, p.id); err != nil {
			return adopted, err
		}
	}
	return adopted, nil
}

// byCommand is the agent whose command tmux names a pane after.
func (e *Env) byCommand(cmd string) (Agent, bool) {
	for _, a := range e.Registry.Agents() {
		if cmd != "" && CommandName(a) == cmd {
			return a, true
		}
	}
	return nil, false
}

// adoptDirect makes pane, where an agent started without the launcher runs
// as process pid, the agent's, as the launcher makes its own pane, and
// returns the folder it runs in, "" when it did not. With that folder's git
// label, which the caller sets once it let go of the lock (labelAdopted), the
// panel groups it under its repository before its first hook, which an agent
// such as agy sends only at the first prompt. Its end, a hook's or the
// sweep's, lets both go. The caller holds the lock.
func (e *Env) adoptDirect(ctx context.Context, pane, agent string, pid int) (dir string, err error) {
	if pid <= 0 {
		return "", nil
	}
	l, err := e.liveOf(ctx, pane)
	if err != nil || l.agent != "" || launcherRunning(l.run) {
		return "", err // a hook or a launcher came first
	}
	dir = startFolder(pid)
	if dir == "" {
		return "", nil // the process is gone
	}
	if err := e.optsOf(ctx, pane, map[string]string{optAgent: agent, optCwd: dir, optRun: ""}); err != nil {
		return "", err
	}
	return dir, nil
}

// labelAdopted reads the checkout of p's agent, then sets the pane's git
// label, unless the pane went to another agent or folder during the read.
// The caller does not hold the lock: every hook would wait for git.
func (e *Env) labelAdopted(ctx context.Context, p sweepPane) error {
	label := e.gitLabelOf(ctx, p.dir, func() string { return p.dir })
	defer e.lock(ctx)()
	l, err := e.liveOf(ctx, p.id)
	if err != nil || l.agent != p.agent || l.cwd != p.dir {
		return err
	}
	return e.Core.Report(ctx, p.id, label)
}

// launcherRunning reports whether run (the @agent_run option) names a live
// tmux-agent launcher process. A dead or zombie process, or a pid reused by
// another program, is not one.
func launcherRunning(run string) bool {
	pid, err := strconv.Atoi(run)
	if err != nil || pid <= 0 {
		return false
	}
	l, err := proc.ReadProc(pid)
	return err == nil && l.Comm == proc.LauncherName && l.State != 'Z'
}

// wasKilled reports whether the session's record says its run was killed,
// which keeps it for a resume.
func (e *Env) wasKilled(agent, session string) bool {
	if e.Store == nil || session == "" || !store.ValidName(session) {
		return false
	}
	r, ok, err := e.Store.Load(agent, session)
	return err == nil && ok && r.End == string(spec.EndKilled)
}

// SweepTurns clears the flag of each pane whose agent's last turn the user
// cut short after the flag was set: a declined permission or Esc sends no
// hook, so a working or needs-you flag would stay until the next prompt.
// Only agents that can tell (Interrupter) take part.
func (e *Env) SweepTurns(ctx context.Context) error {
	format := strings.Join([]string{
		"#{pane_id}", "#{" + optAgent + "}", "#{" + optSession + "}", "#{" + optTranscript + "}",
		"#{@attention}", "#{@attention_at}", "#{" + attention.OptAtMs + "}",
	}, "\x1f")
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", format)
	if err != nil {
		return err
	}
	type pane struct{ id, agent, session, transcript string }
	var cut []pane
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(l, "\x1f", 7)
		if len(f) < 7 || f[1] == "" || f[3] == "" {
			continue
		}
		if st := attention.State(f[4]); st != attention.Working && st != attention.NeedsYou {
			continue
		}
		since, ok := flagTime(f[5], f[6])
		if !ok {
			continue
		}
		ir, ok := e.Registry.Get(f[1]).(spec.Interrupter)
		if !ok {
			continue
		}
		if at, ok := ir.Interrupted(f[3]); ok && at.After(since) {
			cut = append(cut, pane{id: f[0], agent: f[1], session: f[2], transcript: f[3]})
		}
	}
	if len(cut) == 0 {
		return nil
	}
	defer e.lock(ctx)()
	for _, p := range cut {
		if err := e.cutShort(ctx, p.id, e.Registry.Get(p.agent), p.session, p.transcript); err != nil && !isGone(err) {
			return err
		}
	}
	return nil
}

// cutShort clears the pane's working or needs-you flag when its agent's
// transcript says the user cut the turn short after the flag was set. The
// caller holds the lock, so no hook moves the flag meanwhile.
func (e *Env) cutShort(ctx context.Context, pane string, a Agent, session, transcript string) error {
	ir, ok := a.(spec.Interrupter)
	if !ok || transcript == "" {
		return nil
	}
	return e.endTurnAt(ctx, pane, a, session, func() (time.Time, bool) { return ir.Interrupted(transcript) },
		attention.Working, attention.NeedsYou)
}

// endTurnAt clears the pane's flag, when it is one of states, if the turn
// ended (when) after the flag was set. The caller holds the lock.
func (e *Env) endTurnAt(ctx context.Context, pane string, a Agent, session string, when func() (time.Time, bool), states ...attention.State) error {
	if ended, err := e.endedSinceFlag(ctx, pane, when, states); err != nil || !ended {
		return err
	}
	if err := e.Core.Clear(ctx, pane); err != nil {
		return err
	}
	if err := e.optsOf(ctx, pane, clearOpts(turnStateOpts)); err != nil {
		return err
	}
	e.remember(a, session, func(s *store.Session) { s.State, s.Reason = "", "" })
	return nil
}

// endedSinceFlag reports whether the pane's flag is one of states and the
// turn ended (when) after the flag was set.
func (e *Env) endedSinceFlag(ctx context.Context, pane string, when func() (time.Time, bool), states []attention.State) (bool, error) {
	now, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{@attention}\x1f#{@attention_at}\x1f#{"+attention.OptAtMs+"}")
	if err != nil {
		return false, err
	}
	f := strings.SplitN(now, "\x1f", 3)
	if len(f) < 3 || !slices.Contains(states, attention.State(f[0])) {
		return false, nil
	}
	since, ok := flagTime(f[1], f[2])
	if !ok {
		return false, nil
	}
	ended, ok := when()
	return ok && ended.After(since), nil
}

// flagTime is when a flag was set, from @attention_at (seconds) and
// @attention_at_ms. A flag set by a tmux-agent before milliseconds, or by
// hand, has no milliseconds of its second: it counts from the second's
// start.
func flagTime(at, atMs string) (time.Time, bool) {
	s, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	if ms, err := strconv.ParseInt(atMs, 10, 64); err == nil && ms/1000 == s {
		return time.UnixMilli(ms), true
	}
	return time.Unix(s, 0), true
}

// endHooksHeld ends a turn held by the agent's turn-end hooks, as its turn
// end would have, once the agent went idle (when) after the flag: the
// hooks are over, and none took the turn on. Reports whether the turn ended.
// The caller holds the lock.
func (e *Env) endHooksHeld(ctx context.Context, pane string, a Agent, l live, when func() (time.Time, bool)) (bool, error) {
	ended, err := e.endedSinceFlag(ctx, pane, when, []attention.State{attention.Working})
	if err != nil || !ended {
		return false, err
	}
	pe := *e
	pe.Pane = pane
	if err := pe.markTurnEnd(ctx, a, l.heldEnd(), l, l.session, nil); err != nil {
		return false, err
	}
	return true, nil
}
