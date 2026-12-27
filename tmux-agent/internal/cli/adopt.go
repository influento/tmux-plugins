package cli

import (
	"context"
	"errors"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// adopt makes the caller's pane the owner of the agent in the target, as
// start makes the pane it is run from, and clears the target's orphaned
// flag.
func (a *app) adopt(args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	own := a.getenv("TMUX_PANE")
	if own == "" {
		return errors.New("not inside tmux: run it from an agent's pane")
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	p, err := a.agentTarget(ctx, args[0])
	if err != nil {
		return err
	}
	if p.Pane == own {
		return exitWith(exitUsage, "%s is the caller's own pane", p.Pane)
	}
	switch err := a.env.Adopt(ctx, own, p.Pane); {
	case errors.Is(err, agent.ErrNoAgentRuns):
		return exitWith(exitNoAgent, "no agent runs in %s", args[0])
	case errors.Is(err, agent.ErrOwnerNoAgent):
		return errors.New("no agent runs in the caller's pane " + own)
	case errors.Is(err, agent.ErrOwnCycle):
		return errors.New(args[0] + " owns the caller's pane, so the caller cannot own it")
	default:
		return err
	}
}
