package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// clearTimeout is how long clear waits for the agent to start a fresh
// session.
const clearTimeout = 10 * time.Second

// clearedJSON is what `clear --json` prints.
type clearedJSON struct {
	Version      int    `json:"version"`
	Pane         string `json:"pane"`
	Window       string `json:"window"`
	Session      string `json:"session"`
	Name         string `json:"name"`
	AgentSession string `json:"agent_session"`
}

// clearCommand runs `clear [--timeout D] [--json] [TARGET]`.
func (a *app) clearCommand(args []string) error {
	fs := flag.NewFlagSet("clear", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	timeout := fs.Duration("timeout", clearTimeout, "")
	asJSON := fs.Bool("json", false, "")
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
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(sigCtx, commandTimeout+*timeout)
	defer cancel()
	p, err := a.agentTarget(ctx, target)
	if err != nil {
		return err
	}
	e := *a.env
	e.Pane, e.Log = p.Pane, a.logf
	newSession, err := e.ClearSession(ctx, *timeout)
	switch {
	case sigCtx.Err() != nil:
		return exitWith(exitSignal, "interrupted")
	case errors.Is(err, agent.ErrNoAgentRuns):
		return exitWith(exitNoAgent, "no agent runs in %s", target)
	case errors.Is(err, agent.ErrClosing):
		return exitWith(exitNoAgent, "%s: %v", target, err)
	case errors.Is(err, agent.ErrAgentBusy):
		return exitWith(exitBusy, "%v", err)
	case errors.Is(err, agent.ErrNotCleared):
		return exitWith(exitNoTurn, "%v", err)
	case err != nil:
		return err
	}
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(clearedJSON{
			Version:      contractVersion,
			Pane:         p.Pane,
			Window:       p.Window,
			Session:      p.TmuxSession,
			Name:         p.WindowName,
			AgentSession: newSession,
		})
	}
	return nil
}
