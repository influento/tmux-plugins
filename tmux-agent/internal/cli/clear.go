package cli

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"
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
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(sigCtx, commandTimeout+*timeout)
	defer cancel()
	target, p, e, err := a.targetEnv(ctx, fs.Args())
	if err != nil {
		return err
	}
	newSession, err := e.ClearSession(ctx, *timeout)
	if sigCtx.Err() != nil {
		return exitWith(exitSignal, "interrupted")
	}
	if err := mapAgentErr(target, err); err != nil {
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
