package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// Answers are the texts of the last n messages that ended a turn: Claude
// Code writes each content block of a message as a line of its own, all
// with the message's id and stop reason. A message that ends a turn stops
// for any reason but a tool call. A subagent's lines are left out.
func (Claude) Answers(transcript string, n int) []agent.Answer {
	return adapter.TailAnswers(transcript, n, answers)
}

// answers reads the last n answers from r.
func answers(r *bufio.Reader, n int) []agent.Answer {
	var (
		out  []agent.Answer
		id   string
		stop string
		at   time.Time
		text []string
	)
	flush := func() {
		if id != "" && stop != "" && stop != "tool_use" && len(text) > 0 {
			out = append(out, agent.Answer{Text: strings.Join(text, "\n\n"), At: at})
			if len(out) > n {
				out = out[1:]
			}
		}
		id, stop, text = "", "", nil
	}
	ping := false // the answers to the warm prompt, which a rewind took back
	_ = agent.EachLine(r, func(line []byte) {
		if bytes.Contains(line, []byte(`"user"`)) {
			var e transcriptRow
			var prompt string
			if json.Unmarshal(line, &e) == nil && e.Type == "user" && !e.Sidechain && json.Unmarshal(e.Message.Content, &prompt) == nil {
				flush()
				ping = prompt == adapter.WarmPrompt
			}
		}
		if bytes.Contains(line, []byte(`"assistant"`)) && !ping {
			var e transcriptRow
			if json.Unmarshal(line, &e) == nil && e.Type == "assistant" && !e.Sidechain && e.Message.ID != "" {
				var content []textBlock
				if len(e.Message.Content) > 0 && json.Unmarshal(e.Message.Content, &content) != nil {
					return
				}
				if e.Message.ID != id {
					flush()
					id = e.Message.ID
				}
				stop, at = e.Message.StopReason, e.Timestamp
				for _, c := range content {
					if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
						text = append(text, c.Text)
					}
				}
			}
		}
	})
	flush()
	return out
}
