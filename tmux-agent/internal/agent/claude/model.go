package claude

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// Model is the model of the main agent's last model call and that call's
// effort, as the panel shows them: "opus 5.5 high". "" before the first
// call.
func (Claude) Model(transcript string) string {
	model, effort := lastModel(adapter.TailLines(transcript, contextTail))
	if model == "" {
		return ""
	}
	return adapter.StripControl(strings.TrimSpace(shortModel(model) + " " + effort))
}

// ModelParts splits what Model tells: "opus 5.5 high" is "opus" at the
// level of high.
func (Claude) ModelParts(model string) (name string, level int) {
	return adapter.ModelParts(model)
}

// lastModel finds, from the end, the main agent's last model call: its
// model, and its effort (the turn's, else the session's).
func lastModel(lines [][]byte) (model, effort string) {
	for _, line := range slices.Backward(lines) {
		if !bytes.Contains(line, []byte(`"assistant"`)) {
			continue
		}
		var e usageLine
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Sidechain || e.Message.Usage == nil {
			continue
		}
		if m := e.Message.Model; m != "" && m != syntheticModel {
			return m, cmp.Or(string(e.TurnEffort), string(e.Effort))
		}
	}
	return "", ""
}

// shortModel names a Claude model by family and version: claude-opus-5-5
// and claude-3-5-haiku-20241022 are "opus 5.5" and "haiku 3.5". A date
// suffix and a context window tag ([1m]) go. Another id stays as it is.
func shortModel(id string) string {
	name, _, _ := strings.Cut(id, "[")
	rest, ok := strings.CutPrefix(name, "claude-")
	if !ok {
		return id
	}
	var family string
	var version []string
	for part := range strings.SplitSeq(rest, "-") {
		switch {
		case isDigits(part) && len(part) <= 2:
			version = append(version, part)
		case isDigits(part): // a date
		case family == "":
			family = part
		default:
			return id
		}
	}
	if family == "" {
		return id
	}
	return strings.TrimSpace(family + " " + strings.Join(version, "."))
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
