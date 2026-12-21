package cli

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// agentCommands are the commands an agent runs, which a session's start
// tells it of; the rest of usage are the user's, tmux's and the hooks'.
var agentCommands = []string{"send", "clear", "read", "list", "start", "close", "adopt", "task", "jobs", "job", "schedule"}

// usageStart starts a command's first line in usage; the lines after it,
// indented further, are its own.
const usageStart = "  tmux-agent "

const toolsHead = "tmux-agent: the commands an agent runs to reach and start other agents, as `tmux-agent --help` gives them. " +
	"Reach an agent in tmux only with `tmux-agent send`: SendMessage to one is refused."

// toolsIndent is the indent of a command's description in agentTools: the
// wide one of --help would be a third of what an agent takes from a hook.
const toolsIndent = "      "

// agentTools is what a session's start tells the agent: the usage of
// agentCommands, cut from text, the usage --help prints.
func agentTools(text string) string {
	var b strings.Builder
	b.WriteString(toolsHead)
	keep := false
	for line := range strings.SplitSeq(text, "\n") {
		if rest, ok := strings.CutPrefix(line, usageStart); ok {
			keep = slices.Contains(agentCommands, strings.Fields(rest)[0])
		} else if !strings.HasPrefix(line, " ") {
			keep = false
		}
		if keep {
			if rest := strings.TrimLeft(line, " "); len(line)-len(rest) > len(toolsIndent) {
				line = toolsIndent + rest
			}
			b.WriteString("\n" + line)
		}
	}
	return b.String()
}

const jobgateHead = "jobgate: run each heavy job (a gate, a build, a test suite) as `jobgate run -- CMD`, " +
	"and a precise timing measurement as `jobgate run --exclusive -- CMD`, from a background shell, " +
	"so jobs share the machine and a waiting agent still takes messages. As `jobgate --help` gives it:"

// jobgateTimeout bounds the run of jobgate --help.
const jobgateTimeout = 2 * time.Second

// jobgateTools is what an agent is told of jobgate, when it is on PATH:
// its usage, as its --help gives it.
func jobgateTools() string {
	path, err := exec.LookPath("jobgate")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), jobgateTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--help").Output()
	if err != nil {
		return ""
	}
	return jobgateHead + "\n" + strings.TrimRight(string(out), "\n")
}
