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

// A CSI sequence ends at its final byte, whichever it is: one the code
// has no key for (shift-tab, a focus event, the kitty protocol's keys) is
// one key, and the keys after it come through.
func TestSplitKeysEndsEveryCSI(t *testing.T) {
	t.Parallel()
	for _, seq := range []string{"\x1b[Z", "\x1b[I", "\x1b[O", "\x1b[97;5u", "\x1b[1;2P"} {
		if keys, rest := splitKeys(seq+"q\x03", false); !slices.Equal(keys, []string{seq, "q", "\x03"}) || rest != "" {
			t.Errorf("%q, q, ctrl-c: keys %q, left %q; want the three keys and nothing left", seq, keys, rest)
		}
	}
	// No sequence holds a control character: alt-[ sends ESC [ alone, and
	// ctrl-c after it must still end the popup.
	if keys, rest := splitKeys("\x1b[\x03", false); !slices.Equal(keys, []string{"\x1b[", "\x03"}) || rest != "" {
		t.Errorf("ESC [ then ctrl-c: keys %q, left %q; want ESC [, ctrl-c and nothing left", keys, rest)
	}
	if keys, rest := splitKeys("\x1b[\x1b[A", false); !slices.Equal(keys, []string{"\x1b[", "\x1b[A"}) || rest != "" {
		t.Errorf("ESC [ then up: keys %q, left %q; want ESC [, up and nothing left", keys, rest)
	}
}

// A character of several bytes is one key, also when a read cuts it; a
// byte that starts no character holds no key back.
func TestSplitKeysKeepsCharactersWhole(t *testing.T) {
	t.Parallel()
	if keys, rest := splitKeys("aé日", false); !slices.Equal(keys, []string{"a", "é", "日"}) || rest != "" {
		t.Errorf("keys %q, left %q; want a, é, 日 and nothing left", keys, rest)
	}
	const cut = "日"
	keys, rest := splitKeys("a"+cut[:2], false)
	keys2, rest2 := splitKeys(rest+cut[2:]+"q", false)
	if got := append(keys, keys2...); !slices.Equal(got, []string{"a", cut, "q"}) || rest2 != "" {
		t.Errorf("a character cut by a read: keys %q, left %q; want a, 日, q and nothing left", got, rest2)
	}
	if keys, rest := splitKeys("\xffq", false); !slices.Equal(keys, []string{"\xff", "q"}) || rest != "" {
		t.Errorf("a byte of no character: keys %q, left %q; want it, q and nothing left", keys, rest)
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
