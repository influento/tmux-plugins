package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// handoffCommand runs `handoff undo [PANE]`.
func (a *app) handoffCommand(args []string) int {
	if len(args) == 0 || args[0] != "undo" {
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	return a.runCode("handoff undo", func() error { return a.handoffUndo(args[1:]) })
}

// handoffUndo takes PANE (as prompt names it; the caller's own pane by
// default) back to the session its last handoff left.
func (a *app) handoffUndo(args []string) error {
	if len(args) > 1 {
		return errUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	target := a.getenv("TMUX_PANE")
	if len(args) == 1 {
		target = args[0]
	}
	if target == "" {
		return errors.New("not inside tmux: name the pane")
	}
	p, err := a.agentTarget(ctx, target)
	if err != nil {
		return err
	}
	e := *a.env
	e.Pane, e.Log = p.Pane, a.logf
	err = e.HandoffUndo(ctx, a.reg.Get(p.Agent))
	if errors.Is(err, agent.ErrNoAgentRuns) {
		return exitWith(exitNoAgent, "no agent runs in %s", target)
	}
	return err
}

// compactTimeout is how long compact waits for the compaction's end:
// Claude Code's, of a full context, takes a minute or two.
const compactTimeout = 5 * time.Minute

// compact runs `compact [--timeout D] [PANE]`.
func (a *app) compact(args []string) error {
	fs := flag.NewFlagSet("compact", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	timeout := fs.Duration("timeout", compactTimeout, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 || *timeout <= 0 {
		return errUsage
	}
	target := a.getenv("TMUX_PANE")
	if fs.NArg() == 1 {
		target = fs.Arg(0)
	}
	if target == "" {
		return errors.New("not inside tmux: name the pane")
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout+*timeout)
	defer cancel()
	p, err := a.agentTarget(ctx, target)
	if err != nil {
		return err
	}
	e := *a.env
	e.Pane, e.Log = p.Pane, a.logf
	switch err := e.Compact(ctx, *timeout); {
	case errors.Is(err, agent.ErrNoAgentRuns):
		return exitWith(exitNoAgent, "no agent runs in %s", target)
	case errors.Is(err, agent.ErrAgentBusy):
		return exitWith(exitBusy, "%v", err)
	case errors.Is(err, agent.ErrNotCompacted):
		return exitWith(exitNoTurn, "%v", err)
	default:
		return err
	}
}
