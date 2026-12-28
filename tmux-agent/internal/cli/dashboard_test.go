package cli

import "testing"

// A plan's name in the Act lines is the agent's own: agy is `agy`
// everywhere, and Claude's plan is Claude.
func TestPlanNames(t *testing.T) {
	t.Parallel()
	a := &app{reg: Registry()}
	for _, c := range []struct{ agent, group, want string }{
		{"agy", "", "agy"},
		{"agy", "gemini", "Gemini"},
		{"agy", "3p", "agy Claude and GPT"},
		{"claude", "", "Claude"},
	} {
		if got := a.planName(c.agent, c.group); got != c.want {
			t.Errorf("planName(%q, %q) = %q; want %q", c.agent, c.group, got, c.want)
		}
	}
}
