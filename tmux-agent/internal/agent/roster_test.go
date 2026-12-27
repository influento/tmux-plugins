package agent

import (
	"strings"
	"testing"
)

// A prompt's names where a name goes: a live agent's (any case, separators
// or spaces) says nothing; one near a live agent's asks the user; the name
// after "agent" that none has starts a new one.
func TestNameLines(t *testing.T) {
	peers := []peer{{name: "relay"}, {name: "proj-tools"}, {name: "proj-split"}, {name: "builder"}}
	start := func(cmd string) string { return "`" + cmd + "` starts it" }
	near := func(w, n string) string { return "`" + w + "`; `" + n + "` is near it" }
	for _, tc := range []struct {
		prompt string
		want   []string // a part of each line, in order
	}{
		{"proj-split agent builds it", nil},
		{"proj split agent builds it", nil},
		{"ask Proj Tools what it found", nil},
		{"tell proj_tools to go on", nil},
		{"ask proj-a-me", nil}, // the caller
		{"delegate the changelog to agent docs, then stop", []string{start("tmux-agent send --start docs TEXT")}},
		{"create agent dotfiles/fonts", []string{start("tmux-agent send --start --repo dotfiles fonts TEXT")}},
		{"create agent proj.a/fonts", []string{start("tmux-agent send --start --repo proj.a fonts TEXT")}},
		{"create agent a;b$(id)/fonts", []string{start("tmux-agent send --start --repo 'a;b$(id)' fonts TEXT")}},
		{"ask rleay what it found", []string{near("rleay", "relay")}},
		{"rleay agent builds it", []string{near("rleay", "relay")}},
		{"message proj-tool", []string{near("proj-tool", "proj-tools")}},
		{"agent rleay, check it", []string{near("rleay", "relay")}},
		{"the delay part", nil},
		{"the docs agent builds it", nil},
		{"the agent is slow", nil},
		{"that agent cannot end his session", nil},
		{"ask the agent docs to update the changelog", []string{start("tmux-agent send --start docs TEXT")}},
		{"start an agent docs and give it the changelog", []string{start("tmux-agent send --start docs TEXT")}},
		{"the agent rleay", []string{near("rleay", "relay")}},
		{"agent cannot end his session", nil},
		{"agent must wait", nil},
		{"agent may fail", nil},
		{"agent might hang", nil},
		{"agent needs help", nil},
		{"agent runs tests", nil},
		{"agent ends its session", nil},
		{"agent can't stop", nil},
		{"agent won't stop", nil},
		{"agent doesn't respond", nil},
		{"ask agent about it", nil},
		{"go to it", nil},
		{"wait to delay the write", nil},
		{"add a step to build it", nil},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			got := nameLines(tc.prompt, "proj-a-me", peers)
			ok := len(got) == len(tc.want)
			for i := 0; ok && i < len(got); i++ {
				ok = strings.Contains(got[i], tc.want[i])
			}
			if !ok {
				t.Errorf("lines = %q, want %q", got, tc.want)
			}
		})
	}
}

// The list names each other agent once, with its repository; with none it
// says so.
func TestRosterText(t *testing.T) {
	got := rosterText([]peer{{name: "relay", repo: "proj-a"}, {name: "kid-b"}})
	if !strings.HasSuffix(got, "\n- `relay` (repo proj-a)\n- `kid-b`") {
		t.Errorf("list = %q", got)
	}
	if got := rosterText(nil); got != rosterNone {
		t.Errorf("no agents = %q", got)
	}
}
