package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/handoff"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// ErrNotCleared is a clear command typed into an agent that did not start
// a fresh session in time.
var ErrNotCleared = errors.New("the session did not clear in time")

// clearPoll is how often ClearSession checks whether the agent cleared its
// session.
const clearPoll = 100 * time.Millisecond

// ClearSession clears the conversation of the pane's agent in place using
// its adapter's SessionClearer command, and waits until the agent starts a
// fresh session (or, for an EmptyChatReader, draws an empty chat). It
// returns the new session id, or "" for an EmptyChatReader whose next
// session starts on its first prompt.
func (e *Env) ClearSession(ctx context.Context, timeout time.Duration) (string, error) {
	a, oldSession, alreadyClear, err := e.startClear(ctx)
	if err != nil || alreadyClear {
		return "", err
	}
	ec, isEmptyChat := a.(spec.EmptyChatReader)
	deadline := e.now().Add(timeout)
	tick := time.NewTicker(clearPoll)
	defer tick.Stop()
	for {
		now, ok, err := e.PaneNow(ctx, e.Pane)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("%s closed", e.Pane)
		}
		if now.Session != "" && now.Session != oldSession {
			return now.Session, nil
		}
		if isEmptyChat {
			if now.Session == "" && now.Cleared == oldSession {
				return "", nil
			}
			if screen, serr := e.screen(ctx, e.Pane); serr == nil && ec.EmptyChat(screen) {
				if err := e.finishEmptyChat(ctx, a, oldSession); err != nil {
					return "", err
				}
				return "", nil
			}
		} else if now.Session == "" && now.Cleared == "" && now.Run == "" {
			return "", ErrNoAgentRuns
		}
		if !e.now().Before(deadline) {
			return "", ErrNotCleared
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
	}
}

// startClear verifies that the pane's agent is idle with an empty input
// box and types its clear command, under the lock. alreadyClear is true
// when an EmptyChatReader already has no active session.
func (e *Env) startClear(ctx context.Context) (a Agent, oldSession string, alreadyClear bool, err error) {
	defer e.lock(ctx)()
	l, err := e.readLive(ctx)
	if err != nil {
		return nil, "", false, err
	}
	tree := proc.ProcessTree()
	pid := 0
	if l.isLive() && tree != nil {
		pid = proc.FirstAgentBelow(l.panePid, e.Registry.ProcessNames(), tree)
	}
	if pid <= 0 {
		return nil, "", false, ErrNoAgentRuns
	}
	if l.closing {
		return nil, "", false, ErrClosing
	}
	a = e.Registry.Get(l.agent)
	sc, ok := a.(spec.SessionClearer)
	if !ok {
		return nil, "", false, fmt.Errorf("%s does not support clearing its session", a.Name())
	}
	if l.inTurn() || l.held || e.busy(l) || l.promptsHeld > 0 {
		return nil, "", false, handoff.ErrAgentBusy
	}
	if by, err := e.holdsPrompt(ctx, e.Pane, a); err != nil {
		return nil, "", false, err
	} else if by != "" {
		return nil, "", false, fmt.Errorf("%w: %s", handoff.ErrAgentBusy, strings.TrimSpace(by))
	}
	if _, isEmptyChat := a.(spec.EmptyChatReader); isEmptyChat && l.session == "" {
		return a, "", true, nil
	}
	if err := e.SendText(ctx, a, e.Pane, sc.ClearSessionInput(), "copy-mode", "-q", "-t", e.Pane); err != nil {
		return nil, "", false, err
	}
	return a, l.session, false, nil
}

// finishEmptyChat applies clearEmptyChat under the lock if the watcher has
// not already ended oldSession.
func (e *Env) finishEmptyChat(ctx context.Context, a Agent, oldSession string) error {
	defer e.lock(ctx)()
	l, err := e.readLive(ctx)
	if err != nil || l.session != oldSession {
		return err
	}
	return e.clearEmptyChat(ctx, a, l)
}
