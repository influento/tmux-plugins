package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// firstTail is how much of a transcript's end Answers reads first, then
// answerTail when that holds no more answers than asked for, and the whole
// transcript last: a turn's end reads it under tmux-agent's lock.
const (
	firstTail  = 256 << 10
	answerTail = 8 << 20
)

// Answers are the texts of the last n messages that ended a turn: Claude
// Code writes each content block of a message as a line of its own, all
// with the message's id and stop reason. A message that ends a turn stops
// for any reason but a tool call. A subagent's lines are left out.
func (Claude) Answers(transcript string, n int) []agent.Answer {
	if transcript == "" || n < 1 {
		return nil
	}
	f, err := os.Open(transcript)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	for _, tail := range []int64{firstTail, answerTail} {
		off := st.Size() - tail
		if off <= 0 {
			break
		}
		r := bufio.NewReader(io.NewSectionReader(f, off, tail))
		_, _ = r.ReadBytes('\n') // the first line is cut
		// The oldest answer in the tail can lack blocks before its start.
		if as := answers(r, n+1); len(as) == n+1 {
			return as[1:]
		}
	}
	return answers(bufio.NewReader(io.NewSectionReader(f, 0, st.Size())), n)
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
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"user"`)) {
			var e struct {
				Type      string `json:"type"`
				Sidechain bool   `json:"isSidechain"`
				Message   struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			var prompt string
			if json.Unmarshal(line, &e) == nil && e.Type == "user" && !e.Sidechain && json.Unmarshal(e.Message.Content, &prompt) == nil {
				flush()
				ping = prompt == warmPrompt
			}
		}
		if bytes.Contains(line, []byte(`"assistant"`)) && !ping {
			var e struct {
				Type      string    `json:"type"`
				Sidechain bool      `json:"isSidechain"`
				Timestamp time.Time `json:"timestamp"`
				Message   struct {
					ID         string `json:"id"`
					StopReason string `json:"stop_reason"`
					Content    []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &e) == nil && e.Type == "assistant" && !e.Sidechain && e.Message.ID != "" {
				if e.Message.ID != id {
					flush()
					id = e.Message.ID
				}
				stop, at = e.Message.StopReason, e.Timestamp
				for _, c := range e.Message.Content {
					if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
						text = append(text, c.Text)
					}
				}
			}
		}
		if err != nil {
			flush()
			return out
		}
	}
}
