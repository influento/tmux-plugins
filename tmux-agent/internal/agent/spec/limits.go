package spec

import (
	"context"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// LimitReader asks the agent how much of its account's limits is used,
// for an agent whose hooks and status line do not tell (agy). The ask is
// slow and heavy: it runs in the background (Env.Limits), never in a hook.
type LimitReader interface {
	// ReadLimits gives a reading for each set of limits, Group naming the
	// set; At and Agent are the caller's.
	ReadLimits(ctx context.Context) ([]store.Reading, error)
	// LimitGroup is the group whose limits a model uses, as the pane's
	// model option or a tally names it.
	LimitGroup(model string) string
	// LimitName names a group to the user; the empty group is the
	// agent's whole plan.
	LimitName(group string) string
}

// ContextAdviser tells what to do about sessions whose contexts grow huge.
type ContextAdviser interface {
	ContextAdvice() string
}
