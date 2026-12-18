package cli

import (
	"slices"
	"strings"
	"testing"
)

// leftOut are the commands a session's start does not tell an agent of:
// the user's, tmux's and the hooks'.
var leftOut = []string{
	"run", "revive", "hook", "statusline", "flag", "report", "seen", "jump", "pick", "popup",
	"sidebar", "pick-rows", "pick-key", "kill", "rows", "kill-session", "status", "sweep",
	"borders", "renamed", "handoff", "compact", "shell-init", "tmux-init", "subagents", "tokens", "log", "watch", "limits", "dashboard", "resume",
	"procs", "box",
	"--version",
}

// Every command --help lists is either one an agent runs or one left out,
// so a new or renamed command fails here until it is put in one.
func TestAgentCommandsCover(t *testing.T) {
	t.Parallel()
	out, code := run(t, "--help")
	if code != 0 {
		t.Fatalf("--help: exit %d", code)
	}
	listed := map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "  tmux-agent ") {
			listed[strings.Fields(line)[1]] = true
		}
	}
	for c := range listed {
		agents, left := slices.Contains(agentCommands, c), slices.Contains(leftOut, c)
		if agents == left {
			t.Errorf("%s: in the agents' commands %v, left out %v; want one", c, agents, left)
		}
	}
	for _, c := range slices.Concat(agentCommands, leftOut) {
		if !listed[c] {
			t.Errorf("%s: not in --help", c)
		}
	}
}
