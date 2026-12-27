package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

var _ agent.Recapper = Agy{}

// Recap reads the prompts, and the last answer, from the whole transcript:
// agy's are small. It names no folder, branch, name or role.
func (Agy) Recap(transcript string) (agent.Recap, error) {
	var r agent.Recap
	f, err := os.Open(transcript)
	if err != nil {
		return r, err
	}
	defer func() { _ = f.Close() }()
	warm := false
	err = agent.EachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) {
		if !bytes.Contains(line, userInputMark) && !bytes.Contains(line, plannerMark) {
			return
		}
		var l struct {
			Type      string            `json:"type"`
			Source    string            `json:"source"`
			CreatedAt time.Time         `json:"created_at"`
			Content   string            `json:"content"`
			ToolCalls []json.RawMessage `json:"tool_calls"`
		}
		if json.Unmarshal(line, &l) != nil {
			return
		}
		switch {
		case l.Type == "USER_INPUT" && l.Source == "USER_EXPLICIT":
			if warm = isWarm(l.Content); warm {
				return
			}
			text := strings.TrimSpace(typed(l.Content))
			if text == "" || text[0] == '/' && !strings.Contains(text, " ") {
				return // a command with no words of the user's: /compact
			}
			if r.First == "" {
				r.First = text
			}
			r.Last, r.Answer, r.At = text, "", l.CreatedAt
		case l.Type == "PLANNER_RESPONSE" && len(l.ToolCalls) == 0:
			if warm {
				warm = false // the ping's answer ends its turn
				return
			}
			if strings.TrimSpace(l.Content) != "" && r.First != "" {
				r.Answer, r.At = l.Content, l.CreatedAt
			}
		}
	})
	return r, err
}
