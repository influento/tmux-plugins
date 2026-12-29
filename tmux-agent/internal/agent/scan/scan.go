// Package scan reads the agents' own files in the background: the token
// tallies, the records of subagents that ended, the accounts' limits and the
// sessions to resume. It talks to no tmux: what it needs of the panes,
// Config gives it.
package scan

import (
	"context"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Config is what the scanners work with. All but Store, Registry and
// RunningSessions, which only some of them use, are always set.
type Config struct {
	Store    *store.Store
	Registry *spec.Registry // PastSessions' agents
	// Lock takes tmux-agent's lock, for a write to the store, and returns
	// its release.
	Lock func(context.Context) func()
	// RunningSessions are the sessions that run in a pane now, which
	// PastSessions leaves out.
	RunningSessions func(context.Context) (map[string]bool, error)
	Now             func() time.Time
	Getenv          func(string) string
	Logf            func(format string, args ...any)
}
