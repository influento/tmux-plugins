package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
)

// handoffCommand runs `handoff undo [PANE]`.
func (a *app) handoffCommand(args []string) int {
	return a.runCode("handoff undo", func() error {
		if len(args) == 0 || args[0] != "undo" {
			return errUsage
		}
		return a.handoffUndo(args[1:])
	})
}

// handoffUndo takes PANE (as prompt names it; the caller's own pane by
// default) back to the session its last handoff left.
func (a *app) handoffUndo(args []string) error {
	if len(args) > 1 {
		return errUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	target, p, e, err := a.targetEnv(ctx, args)
	if err != nil {
		return err
	}
	return mapAgentErr(target, e.HandoffUndo(ctx, a.reg.Get(p.Agent)))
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
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(sigCtx, commandTimeout+*timeout)
	defer cancel()
	target, _, e, err := a.targetEnv(ctx, fs.Args())
	if err != nil {
		return err
	}
	err = e.Compact(ctx, *timeout)
	if err != nil && sigCtx.Err() != nil {
		return exitWith(exitSignal, "interrupted")
	}
	return mapAgentErr(target, err)
}

// targetEnv resolves an optional TARGET argument (else TMUX_PANE) to its agent
// pane and a copy of a.env pointed at that pane.
func (a *app) targetEnv(ctx context.Context, args []string) (string, agent.AgentPane, *agent.Env, error) {
	target, err := a.targetArg(args)
	if err != nil {
		return "", agent.AgentPane{}, nil, err
	}
	p, err := a.agentTarget(ctx, target)
	if err != nil {
		return "", agent.AgentPane{}, nil, err
	}
	e := *a.env
	e.Pane = p.Pane
	return target, p, &e, nil
}

// mapAgentErr maps sentinel errors from targeted agent actions to CLI exit
// codes.
func mapAgentErr(target string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agent.ErrNoAgentRuns):
		return exitWith(exitNoAgent, "no agent runs in %s", target)
	case errors.Is(err, agent.ErrClosing):
		return exitWith(exitNoAgent, "%s: %v", target, err)
	case errors.Is(err, handoff.ErrAgentBusy):
		return exitWith(exitBusy, "%v", err)
	case errors.Is(err, handoff.ErrNotCompacted), errors.Is(err, agent.ErrNotCleared):
		return exitWith(exitNoTurn, "%v", err)
	default:
		return err
	}
}
