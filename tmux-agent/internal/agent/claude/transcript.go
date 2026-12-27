package claude

import (
	"encoding/json"
	"time"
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
