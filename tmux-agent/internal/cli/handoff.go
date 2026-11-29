package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// handoffHookTimeout bounds `handoff context`, which the agent waits on
// before its session's first request.
const handoffHookTimeout = 4 * time.Second

// handoffCommand runs `handoff context AGENT` (the agent's session-start
// hook: it prints the handoff for the new session, or nothing) and
// `handoff undo [PANE]`.
func (a *app) handoffCommand(args []string, stdin io.Reader) int {
	if len(args) == 0 {
		fmt.Fprint(a.stderr, usage)
		return 2
	}
	switch args[0] {
	case "context":
		return a.handoffContext(args[1:], stdin)
	case "undo":
		return a.runCode("handoff undo", func() error { return a.handoffUndo(args[1:]) })
	}
	fmt.Fprint(a.stderr, usage)
	return 2
}

// handoffContext runs as a hook: whatever happens, it exits 0, and it
// prints only what the agent takes as the hook's output.
func (a *app) handoffContext(args []string, stdin io.Reader) (code int) {
	defer func() {
		if r := recover(); r != nil {
			a.logf("handoff context panic: %v", r)
			code = 0
		}
	}()
	if len(args) != 1 {
		return 0
	}
	ag, ok := a.reg.Lookup(args[0])
	h, ok2 := ag.(agent.Handoffer)
	if !ok || !ok2 {
		return 0
	}
	payload, err := io.ReadAll(io.LimitReader(stdin, 64<<20))
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), handoffHookTimeout)
	defer cancel()
	a.env.Log, a.env.Debug = a.logf, a.debugf
	text, err := a.env.HandoffContext(ctx, ag, payload)
	if err != nil {
		a.logf("handoff context %s: %v", args[0], err)
		return 0
	}
	if text != "" {
		out, err := h.ContextOutput(text)
		if err != nil {
			a.logf("handoff context %s: %v", args[0], err)
			return 0
		}
		_, _ = a.stdout.Write(out) // the agent reads it, or nothing
	}
	return 0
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
