package claude

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode"
)

// Model is the model of the main agent's last model call and that call's
// effort, as the panel shows them: "opus 5.5 high". "" before the first
// call.
func (Claude) Model(transcript string) string {
	model, effort := lastModel(tailLines(transcript, contextTail))
	if model == "" {
		return ""
	}
	return strings.Map(printable, strings.TrimSpace(shortModel(model)+" "+effort))
}

// effortLevels are Claude Code's efforts on the panel's scale.
var effortLevels = map[string]int{"low": 1, "medium": 2, "high": 3, "xhigh": 4, "max": 5}

// ModelParts splits what Model tells: "opus 5.5 high" is "opus" at the
// level of high.
func (Claude) ModelParts(model string) (name string, level int) {
	f := strings.Fields(model)
	if len(f) == 0 {
		return "", 0
	}
	return f[0], effortLevels[f[len(f)-1]]
}

// printable drops the control characters a transcript's field could hold:
// the panel prints the text as it is.
func printable(r rune) rune {
	if unicode.IsControl(r) {
		return -1
	}
	return r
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
			return m, or(string(e.TurnEffort), string(e.Effort))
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
