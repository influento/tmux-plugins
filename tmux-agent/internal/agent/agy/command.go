package agy

import (
	"bytes"
	"encoding/json"
	"slices"
)

var userInputMark = []byte(`"USER_INPUT"`)

// LastCommand returns the CommandLine of the last tool call made since the
// user's last prompt, when that tool call is run_command.
func (Agy) LastCommand(transcript string) string {
	for _, line := range slices.Backward(tailLines(transcript, contextTail)) {
		if !bytes.Contains(line, plannerMark) && !bytes.Contains(line, userInputMark) {
			continue
		}
		var e struct {
			Type      string `json:"type"`
			Source    string `json:"source"`
			ToolCalls []struct {
				Name string            `json:"name"`
				Args map[string]string `json:"args"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch e.Type {
		case "USER_INPUT":
			if e.Source == "USER_EXPLICIT" {
				return ""
			}
		case "PLANNER_RESPONSE":
			if len(e.ToolCalls) == 0 {
				continue
			}
			last := e.ToolCalls[len(e.ToolCalls)-1]
			if last.Name != "run_command" {
				return ""
			}
			return unquoteArg(last.Args["CommandLine"])
		}
	}
	return ""
}

// unquoteArg decodes a JSON-encoded string value as transcript.jsonl stores
// tool_calls args, falling back to the raw string if not JSON-quoted.
func unquoteArg(raw string) string {
	var s string
	if json.Unmarshal([]byte(raw), &s) == nil {
		return s
	}
	return raw
}
