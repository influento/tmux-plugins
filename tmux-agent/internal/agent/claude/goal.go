package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// ReadGoal: Claude Code keeps a session's /goal in its transcript, a
// goal_status row at its start, at each check and at /goal clear (met),
// and a resume of the session takes it from there (2.1.352). The last row
// tells; it can lie anywhere back, as a turn with background work checks
// none.
func (Claude) ReadGoal(transcript string, last agent.GoalRead) agent.GoalRead {
	f, err := os.Open(transcript)
	if err != nil {
		return agent.GoalRead{}
	}
	defer func() { _ = f.Close() }() // read only
	read := last
	if fi, err := f.Stat(); err != nil || last.Transcript != transcript || fi.Size() < last.To {
		read = agent.GoalRead{Transcript: transcript} // another transcript, or one written anew
	}
	end, err := adapter.LastLineEnd(f, read.To)
	if err != nil {
		return read
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, read.To, end-read.To), 64<<10)
	err = agent.EachLine(r, func(line []byte) {
		if !bytes.Contains(line, []byte(`"goal_status"`)) {
			return
		}
		var e struct {
			transcriptRow
			Attachment struct {
				Type string `json:"type"`
				Met  bool   `json:"met"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &e) == nil && !e.Sidechain && e.Attachment.Type == "goal_status" {
			read.Open = !e.Attachment.Met
		}
	})
	if err == nil { // a read cut short tells what it read, and the next one reads it again
		read.To = end
	}
	return read
}
