package claude

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// syntheticModel is the model Claude Code puts on lines it writes itself
// rather than from a model call.
const syntheticModel = "<synthetic>"

// transcriptRow is the common envelope of a line in a Claude Code transcript.
type transcriptRow struct {
	Type      string            `json:"type"`
	Subtype   string            `json:"subtype"`
	Sidechain bool              `json:"isSidechain"`
	Meta      bool              `json:"isMeta"`
	Timestamp time.Time         `json:"timestamp"`
	Message   transcriptMessage `json:"message"`
}

// transcriptMessage is the message payload of a user or assistant row.
type transcriptMessage struct {
	ID         string          `json:"id"`
	Model      string          `json:"model"`
	StopReason string          `json:"stop_reason"`
	Content    json.RawMessage `json:"content"`
	Usage      *callUsage      `json:"usage"`
}

// nameSession writes the rows that --name writes, which name the process
// after its /resume. The run itself gets no --name: Claude Code registers
// a print run under it as a live agent beside the pane's own, and a peer's
// message to the name then finds two (2.1.336).
func nameSession(transcript, session, name string) error {
	if name == "" {
		return nil
	}
	rows := []map[string]string{
		{"type": "custom-title", "customTitle": name, "sessionId": session},
		{"type": "agent-name", "agentName": name, "sessionId": session},
	}
	var data []byte
	for _, r := range rows {
		line, err := json.Marshal(r)
		if err != nil {
			return err
		}
		data = append(append(data, line...), '\n')
	}
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // the move's check tells that no session was made
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// noResponse is the answer Claude Code gives a turn that it closes with no
// model call.
const noResponse = "No response requested."

// closeBlocked answers the blocked prompt's line as Claude Code does, before
// the switch: a resume shows only the rows on the parentUuid chain that ends
// at the last row, and the /resume of a session whose last row is the line
// writes its answer after the line's parent, which leaves the line and the
// handoff off the chain (2.1.335). A session that ends otherwise is left as
// it is: a job's carry row, after the line, keeps it on the chain too.
func closeBlocked(transcript string) error {
	last, ok := lastRow(transcript)
	if !ok || last["type"] != "system" || last["subtype"] != "informational" {
		return nil
	}
	if content, _ := last["content"].(string); !strings.Contains(content, prepareHead) {
		return nil
	}
	return appendRow(transcript, newRow{Type: "assistant", Message: &syntheticMessage{
		ID: spec.NewUUID(), Type: "message", Role: "assistant", Model: syntheticModel, StopReason: "stop_sequence",
		Usage:   map[string]int{"input_tokens": 0, "output_tokens": 0, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0},
		Content: []textBlock{{Type: "text", Text: noResponse}},
	}})
}

// syntheticMessage is an answer as Claude Code writes one that no model
// gave.
type syntheticMessage struct {
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	Role         string         `json:"role"`
	Model        string         `json:"model"`
	StopReason   string         `json:"stop_reason"`
	StopSequence string         `json:"stop_sequence"`
	Usage        map[string]int `json:"usage"`
	Content      []textBlock    `json:"content"`
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// newRow is what a row appendRow adds has of its own: an attachment or a
// message.
type newRow struct {
	Type       string
	Attachment *carryRow
	Message    *syntheticMessage
}

// rowFields are the fields a transcript's rows share.
var rowFields = []string{"userType", "entrypoint", "cwd", "sessionId", "version", "gitBranch"}

// lastRow is the transcript's last row of the main agent's session.
func lastRow(transcript string) (map[string]any, bool) {
	for _, line := range slices.Backward(adapter.TailLines(transcript, handoffTail)) {
		var last map[string]any
		if json.Unmarshal(line, &last) != nil || last["isSidechain"] == true {
			continue
		}
		if id, ok := last["uuid"].(string); ok && id != "" && last["sessionId"] != nil {
			return last, true
		}
	}
	return nil, false
}

// appendRow adds a row to a transcript, after its last row.
func appendRow(transcript string, r newRow) error {
	last, ok := lastRow(transcript)
	if !ok {
		return errors.New("the transcript has no row to follow")
	}
	row := map[string]any{"isSidechain": false, "uuid": spec.NewUUID(), "timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "parentUuid": last["uuid"]}
	for _, k := range rowFields {
		if v, ok := last[k]; ok {
			row[k] = v
		}
	}
	row["type"] = r.Type
	if r.Attachment != nil {
		row["attachment"] = r.Attachment
	}
	if r.Message != nil {
		row["message"], row["isApiErrorMessage"] = r.Message, false
	}
	data, err := json.Marshal(row)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return errors.Join(err, f.Close())
}
