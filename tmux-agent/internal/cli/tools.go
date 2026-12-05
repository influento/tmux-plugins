package cli

import (
	"slices"
	"strings"
)

// agentCommands are the commands an agent runs, which a session's start
// tells it of; the rest of usage are the user's, tmux's and the hooks'.
var agentCommands = []string{"send", "read", "list", "start", "close", "adopt", "task"}

// usageStart starts a command's first line in usage; the lines after it,
// indented further, are its own.
const usageStart = "  tmux-agent "

const toolsHead = "tmux-agent: the commands an agent runs to reach and start other agents, as `tmux-agent --help` gives them. " +
	"Reach an agent in tmux only with `tmux-agent send`: SendMessage to one is refused."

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
			b.WriteString("\n" + line)
		}
	}
	return b.String()
}
