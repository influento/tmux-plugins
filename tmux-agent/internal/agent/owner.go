package agent

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// An agent that `start` opens from another agent's pane is owned by that
// pane (attention.OptOwner). When the owner's agent ends without handing
// it over (adopt), the owned agent gets a needs-you flag: nobody drives
// it now. The launcher's end looks at once; the sweep finds the rest, a
// closed pane or an agent gone without a word.

// OrphanPrefix starts the reason of an owned agent's flag once its owner
// ended: "orphaned: proj-a ended".
const OrphanPrefix = "orphaned: "

// ErrOwnerNoAgent is an owner pane where no agent runs.
var ErrOwnerNoAgent = errors.New("no agent runs in the owner's pane")

// ErrOwnCycle is an adopt of the adopter itself, or of an agent that owns
// it, through any number of owners.
var ErrOwnCycle = errors.New("the agent owns the adopter")

// optOwnerSession holds, on a pane resumed after a restart, its owner's
// session until a pane runs that session again.
const optOwnerSession = "@agent_owner_session"

// ownerFormat reads what the owner sweep needs of each pane.
var ownerFormat = strings.Join([]string{
	"#{pane_id}", "#{pane_pid}", "#{window_name}", "#{" + optAgent + "}",
	"#{" + attention.OptOwner + "}", "#{" + attention.OptOwnerName + "}", "#{" + optRun + "}",
	"#{" + optSession + "}", "#{" + optOwnerSession + "}",
}, "\x1f")

type ownedPane struct {
	id, window, agent, owner, ownerName, run, session, ownerSession string
	pid                                                             int
}

func (e *Env) ownerPanes(ctx context.Context) (map[string]ownedPane, []ownedPane, error) {
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F", ownerFormat)
	if err != nil {
		return nil, nil, err
	}
	all, owned := parseOwners(strings.Split(out, "\n"))
	return all, owned, nil
}

// parseOwners reads the panes' ownerFormat lines: every pane, and the
// owned ones.
func parseOwners(lines []string) (map[string]ownedPane, []ownedPane) {
	all := map[string]ownedPane{}
	var owned []ownedPane
	for _, l := range lines {
		f := strings.SplitN(l, "\x1f", 9)
		if len(f) < 9 {
			continue
		}
		pid, _ := strconv.Atoi(f[1]) // a dead pane: no process
		p := ownedPane{id: f[0], pid: pid, window: f[2], agent: f[3], owner: f[4], ownerName: f[5], run: f[6], session: f[7], ownerSession: f[8]}
		if _, seen := all[p.id]; seen {
			continue // a window in two sessions is listed in each
		}
		all[p.id] = p
		if p.owner != "" {
			owned = append(owned, p)
		}
	}
	return all, owned
}

// runsAgent reports whether an agent process, stopped too, is at or below
// the pane's first process, or the pane's launcher runs: its agent may
// not have started yet.
func (e *Env) runsAgent(p ownedPane, tree proc.Tree) bool {
	return launcherRunning(p.run) || (p.pid > 0 && proc.HasAgentBelow(p.pid, e.Registry.ProcessNames(), tree))
}

// OwnerFor is what start records as the owner of the agent it opens from
// pane: the pane and its window's name, when an agent runs there; ok is
// false otherwise.
func (e *Env) OwnerFor(ctx context.Context, pane string) (opts map[string]string, ok bool, err error) {
	if pane == "" {
		return nil, false, nil
	}
	all, _, err := e.ownerPanes(ctx)
	if err != nil {
		return nil, false, err
	}
	p, found := all[pane]
	tree := proc.ProcessTree()
	if !found || tree == nil || !e.runsAgent(p, tree) {
		return nil, false, nil
	}
	return map[string]string{attention.OptOwner: p.id, attention.OptOwnerName: p.window}, true, nil
}

// Own records the owner (OwnerFor's options) on the pane.
func (e *Env) Own(ctx context.Context, pane string, owner map[string]string) error {
	return e.optsOf(ctx, pane, owner)
}

// SweepOwners flags each owned agent whose owner's agent ended: its pane
// closed, or no agent process is left below it. An owned pane where no
// agent runs is left alone: its agent may not have started yet, and its
// launcher's end lets the owner go.
func (e *Env) SweepOwners(ctx context.Context) error {
	_, owned, err := e.ownerPanes(ctx)
	if err != nil || len(owned) == 0 {
		return err
	}
	defer e.lock(ctx)()
	return e.sweepOwners(ctx)
}

// sweepOwners is SweepOwners under the lock the caller holds.
func (e *Env) sweepOwners(ctx context.Context) error {
	all, owned, err := e.ownerPanes(ctx)
	if err != nil || len(owned) == 0 {
		return err
	}
	tree := proc.ProcessTree()
	if tree == nil {
		return nil // no process table to tell an ended agent by
	}
	if err := e.ownerNames(ctx, all, owned, tree); err != nil {
		return err
	}
	for _, p := range owned {
		if !e.runsAgent(p, tree) {
			continue
		}
		o, found := all[p.owner]
		if found && e.runsAgent(o, tree) {
			continue
		}
		if err := e.orphan(ctx, p); err != nil && !isGone(err) {
			return err
		}
	}
	return nil
}

// RenamedOwners keeps the owner's name on each agent it owns as its window
// is renamed (the window-renamed hook): the orphan flag names it once the
// owner's pane is gone.
func (e *Env) RenamedOwners(ctx context.Context) error {
	_, owned, err := e.ownerPanes(ctx)
	if err != nil || len(owned) == 0 {
		return err
	}
	defer e.lock(ctx)()
	all, owned, err := e.ownerPanes(ctx)
	if err != nil {
		return err
	}
	tree := proc.ProcessTree()
	if tree == nil {
		return nil
	}
	return e.ownerNames(ctx, all, owned, tree)
}

// ownerNames writes the window name of each owner whose agent runs on
// the agents it owns, where it changed: once the agent ends, the window
// may take back an automatic name the owner never showed. The caller
// holds the lock.
func (e *Env) ownerNames(ctx context.Context, all map[string]ownedPane, owned []ownedPane, tree proc.Tree) error {
	for _, p := range owned {
		o, found := all[p.owner]
		if !found || o.window == p.ownerName || !e.runsAgent(o, tree) {
			continue
		}
		if err := e.optsOf(ctx, p.id, map[string]string{attention.OptOwnerName: o.window}); err != nil && !isGone(err) {
			return err
		}
	}
	return nil
}

// rememberOwner writes owner, a session, in the record of the session of
// pane p as its owner's. An orphan keeps it: at a shutdown the owner's run
// can end first, and a restore that brings its session back owns the
// agent again; an owner that ended for good is not resumed.
func (e *Env) rememberOwner(p ownedPane, owner string) {
	if p.agent != "" {
		e.remember(e.Registry.Get(p.agent), p.session, func(s *store.Session) { s.Owner = owner })
	}
}

// claimOwners gives each pane resumed after a restart its owner back once
// a pane runs the owner's session, whichever of the two resumed first:
// all is every pane as ownerPanes reads it. The caller holds the lock.
func (e *Env) claimOwners(ctx context.Context, all map[string]ownedPane) error {
	bySession := map[string]ownedPane{}
	for _, p := range all {
		if p.session != "" {
			bySession[p.session] = p
		}
	}
	for _, p := range all {
		o, found := bySession[p.ownerSession]
		if p.ownerSession == "" || p.owner != "" || !found || o.id == p.id {
			continue
		}
		if err := e.optsOf(ctx, p.id, map[string]string{attention.OptOwner: o.id, attention.OptOwnerName: o.window, optOwnerSession: ""}); err != nil && !isGone(err) {
			return err
		}
	}
	return nil
}

// dropOwner lets the pane's owner go once the pane's agent ended.
func (e *Env) dropOwner(ctx context.Context, pane string) error {
	defer e.lock(ctx)()
	return e.optsOf(ctx, pane, map[string]string{attention.OptOwner: "", attention.OptOwnerName: "", optOwnerSession: ""})
}

// dropAfterTurn drops the orphan flag that waits for the turn's end of
// the pane's agent, when the agent ends first: nothing is left to drive.
func (e *Env) dropAfterTurn(ctx context.Context, pane string) error {
	return e.optsOf(ctx, pane, clearOpts(afterTurnOpts))
}

// keptNotice returns the reason of the needs-you flag that waits for the
// end of the pane's turn: an orphan's or another notice; "" for none.
func (e *Env) keptNotice(ctx context.Context, pane string) (string, error) {
	return e.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{"+attention.OptAfterTurn+"}")
}

// orphan flags an owned agent whose owner ended, and lets the owner go. A
// busy agent (working, or waiting on the user) keeps its own flags and is
// flagged once its turn ends, after the turn's own flag: a prompt that
// waits on the turn gets its answer, a question its own notification.
// While another notice waits for that end, the pane stays owned, and a
// later sweep flags it.
func (e *Env) orphan(ctx context.Context, p ownedPane) error {
	f := attention.Flag{State: attention.NeedsYou, Reason: OrphanPrefix + cmp.Or(p.ownerName, p.owner) + " ended"}
	if p.agent != "" {
		f.Owner = CommandName(e.Registry.Get(p.agent))
	}
	st, _, err := e.Core.FlagOf(ctx, p.id)
	if err != nil {
		return err
	}
	if st == attention.Working || st == attention.NeedsYou {
		kept, kerr := e.keptNotice(ctx, p.id)
		if kerr != nil {
			return kerr
		}
		if kept != "" && !strings.HasPrefix(kept, OrphanPrefix) {
			return nil
		}
		err = e.optsOf(ctx, p.id, map[string]string{
			attention.OptOwner: "", attention.OptOwnerName: "",
			attention.OptAfterTurn: f.Reason, attention.OptAfterTurnOwner: f.Owner,
		})
	} else {
		// The owner goes with the flag: while the flag is not set, the next
		// sweep still finds the pane owned.
		f.Unset = []string{attention.OptOwner, attention.OptOwnerName}
		_, _, err = e.Core.Set(ctx, p.id, f)
	}
	if err != nil {
		return err
	}
	e.emit(events.Event{Kind: events.AgentOrphaned, Pane: p.id, Window: p.window, Agent: p.agent, Session: p.session, From: cmp.Or(p.ownerName, p.owner)})
	return nil
}

// Adopt makes owner the owner of the agent in pane, and takes back the
// flag its last owner's end left, or the one that waits for its turn's
// end.
func (e *Env) Adopt(ctx context.Context, owner, pane string) error {
	if owner == pane {
		return ErrOwnCycle
	}
	defer e.lock(ctx)()
	all, _, err := e.ownerPanes(ctx)
	if err != nil {
		return err
	}
	tree := proc.ProcessTree()
	o, found := all[owner]
	if !found || tree == nil || !e.runsAgent(o, tree) {
		return ErrOwnerNoAgent
	}
	p, found := all[pane]
	if !found || !e.runsAgent(p, tree) {
		return ErrNoAgentRuns
	}
	for at, hops := o, 0; at.owner != "" && hops < len(all); hops++ {
		if at.owner == pane {
			return ErrOwnCycle
		}
		if at, found = all[at.owner]; !found {
			break
		}
	}
	kept, err := e.keptNotice(ctx, pane)
	if err != nil {
		return err
	}
	opts := map[string]string{attention.OptOwner: o.id, attention.OptOwnerName: o.window}
	if strings.HasPrefix(kept, OrphanPrefix) {
		opts[attention.OptAfterTurn], opts[attention.OptAfterTurnOwner] = "", ""
	}
	if err := e.optsOf(ctx, pane, opts); err != nil {
		return err
	}
	e.rememberOwner(p, o.session)
	e.emit(events.Event{Kind: events.AgentAdopted, Pane: p.id, Window: p.window, Agent: p.agent, Session: p.session, From: p.ownerName, To: o.window})
	st, reason, err := e.Core.FlagOf(ctx, pane)
	if err != nil || st != attention.NeedsYou || !strings.HasPrefix(reason, OrphanPrefix) {
		return err
	}
	return e.Core.Clear(ctx, pane)
}
