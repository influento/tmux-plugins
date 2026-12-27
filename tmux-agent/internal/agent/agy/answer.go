package agy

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

// Answers returns the last n turn-ending model responses (PLANNER_RESPONSE
// lines with no tool_calls and non-empty text content), oldest first. A warm
// ping's turn, from its USER_INPUT to its own answer, has none: a turn agy
// starts by itself after it (a task's end) has no USER_INPUT.
func (Agy) Answers(transcript string, n int) []agent.Answer {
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
		agent.DiscardLine(r) // first line may be partial
		if as := answers(r, n+1); len(as) == n+1 {
			return as[1:]
		}
	}
	return answers(bufio.NewReader(io.NewSectionReader(f, 0, st.Size())), n)
}

func answers(r *bufio.Reader, n int) []agent.Answer {
	var out []agent.Answer
	warm := false
	_ = agent.EachLine(r, func(line []byte) {
		input := bytes.Contains(line, userInputMark)
		if !input && !bytes.Contains(line, plannerMark) {
			return
		}
		var e struct {
			Type      string            `json:"type"`
			Source    string            `json:"source"`
			CreatedAt time.Time         `json:"created_at"`
			Content   string            `json:"content"`
			ToolCalls []json.RawMessage `json:"tool_calls"`
		}
		if json.Unmarshal(line, &e) != nil {
			return
		}
		if e.Type == "USER_INPUT" && e.Source == "USER_EXPLICIT" {
			warm = isWarm(e.Content)
		}
		if e.Type != "PLANNER_RESPONSE" || len(e.ToolCalls) > 0 {
			return
		}
		if warm {
			warm = false // the ping's answer ends its turn
			return
		}
		if strings.TrimSpace(e.Content) == "" {
			return
		}
		at := e.CreatedAt
		// agy writes created_at at 1-second resolution (no subseconds), while
		// send --wait compares against a millisecond receipt from PreInvocation.
		// Round whole-second timestamps to the end of that second so a reply
		// started in the same second as the receipt is not treated as earlier.
		if !at.IsZero() && at.Nanosecond() == 0 {
			at = at.Add(999 * time.Millisecond)
		}
		out = append(out, agent.Answer{Text: e.Content, At: at})
		if len(out) > n {
			out = out[1:]
		}
	})
	return out
}
