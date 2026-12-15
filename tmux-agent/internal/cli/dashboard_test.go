package cli

import (
	"slices"
	"testing"
)

// A key sequence that one read cuts is one key, once the next read gives
// its end; a lone ESC is the Esc key, unless a read that filled the buffer
// ends with it.
func TestSplitKeysAcrossReads(t *testing.T) {
	t.Parallel()
	const wheel = "\x1b[<65;50;20M"
	keys, rest := splitKeys("j"+wheel[:7], true)
	keys2, rest2 := splitKeys(rest+wheel[7:]+"q", false)
	if got := append(keys, keys2...); !slices.Equal(got, []string{"j", wheel, "q"}) || rest2 != "" {
		t.Errorf("keys %q, left %q; want j, the wheel, q and nothing left", got, rest2)
	}
	if keys, rest := splitKeys("j\x1b", true); !slices.Equal(keys, []string{"j"}) || rest != "\x1b" {
		t.Errorf("a full read ending in ESC: keys %q, left %q; want j, and ESC left", keys, rest)
	}
	if keys, rest := splitKeys("\x1b", false); !slices.Equal(keys, []string{"\x1b"}) || rest != "" {
		t.Errorf("a lone ESC: keys %q, left %q; want the Esc key", keys, rest)
	}
}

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
