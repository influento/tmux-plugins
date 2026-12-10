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
	for _, line := range slices.Backward(tailLines(transcript)) {
		if !bytes.Contains(line, plannerMark) && !bytes.Contains(line, userInputMark) {
			continue
		}
		var e struct {
			Type      string `json:"type"`
			Source    string `json:"source"`
			ToolCalls []struct {
				Name string `json:"name"`
				Args fields `json:"args"`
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
			return last.Args.arg("CommandLine")
		}
	}
	return ""
}

// arg is a tool call's argument as text: transcript_full.jsonl writes args
// as JSON values, transcript.jsonl each as a string of its JSON.
func (f fields) arg(key string) string {
	s := f.rawStr(key)
	var inner string
	if json.Unmarshal([]byte(s), &inner) == nil {
		return inner
	}
	return s
}
