package agent

import "testing"

func TestKindString(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		kind Kind
		want string
	}{
		{0, "none"},
		{SessionStart, "session-start"},
		{Working, "working"},
		{NeedsInput, "needs-input"},
		{TurnEnd, "turn-end"},
		{SessionEnd, "session-end"},
		{SubagentStart, "subagent-start"},
		{SubagentEnd, "subagent-end"},
		{Compacted, "compacted"},
		{-1, "kind--1"},
		{Compacted + 1, "kind-9"},
	} {
		if got := c.kind.String(); got != c.want {
			t.Errorf("Kind(%d).String() = %q, want %q", c.kind, got, c.want)
		}
	}
}
