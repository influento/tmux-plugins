package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

var _ agent.GoalReader = Claude{}

// GoalOpen: Claude Code keeps a session's /goal in its transcript, a
// goal_status row at its start, at each check and at /goal clear (met),
// and a resume of the session takes it from there (2.1.352). The last row
// tells; it can lie anywhere back, as a turn with background work checks
// none.
func (Claude) GoalOpen(transcript string) bool {
	f, err := os.Open(transcript)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }() // read only
	open := false
	_ = eachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) { // a read cut short tells what it read
		if !bytes.Contains(line, []byte(`"goal_status"`)) {
			return
		}
		var e struct {
			Sidechain  bool `json:"isSidechain"`
			Attachment struct {
				Type string `json:"type"`
				Met  bool   `json:"met"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &e) == nil && !e.Sidechain && e.Attachment.Type == "goal_status" {
			open = !e.Attachment.Met
		}
	})
	return open
}
