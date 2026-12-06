package agy

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode"
)

// effortLevels are agy's reasoning effort levels on the panel's 1..5 scale.
var effortLevels = map[string]int{
	"low":    1,
	"medium": 2,
	"high":   3,
	"xhigh":  4,
	"max":    5,
}

// splitModelEffort splits a trailing effort suffix ("-low", "-medium",
// "-high", "-xhigh", "-max") from a model ID. For example,
// "gemini-4-neon-medium" becomes ("gemini-4-neon", "medium").
func splitModelEffort(id string) (model, effort string) {
	i := strings.LastIndexByte(id, '-')
	if i <= 0 {
		return id, ""
	}
	tail := id[i+1:]
	if _, ok := effortLevels[tail]; ok {
		return id[:i], tail
	}
	return id, ""
}

// Model is the model and effort of the last PLANNER_RESPONSE in transcript,
// formatted for the panel (e.g. "neon 4 medium"). "" before the first call.
func (Agy) Model(transcript string) string {
	for _, line := range slices.Backward(tailLines(transcript, contextTail)) {
		if !bytes.Contains(line, plannerMark) {
			continue
		}
		var l plannerLine
		if json.Unmarshal(line, &l) != nil || l.Type != "PLANNER_RESPONSE" || l.Model == "" {
			continue
		}
		model, effort := splitModelEffort(l.Model)
		return strings.Map(printable, strings.TrimSpace(shortModel(model)+" "+effort))
	}
	return ""
}

// ModelParts splits what Model returns: "neon 4 medium" -> ("neon", 2).
func (Agy) ModelParts(model string) (name string, level int) {
	f := strings.Fields(model)
	if len(f) == 0 {
		return "", 0
	}
	return f[0], effortLevels[f[len(f)-1]]
}

func printable(r rune) rune {
	if unicode.IsControl(r) {
		return -1
	}
	return r
}

// shortModel shortens a Gemini model ID to family + version for the panel:
// "gemini-4-neon" -> "neon 4", "gemini-2.5-pro" -> "pro 2.5",
// "gemini-2.5-flash-lite" -> "flash-lite 2.5". Other IDs stay as-is.
func shortModel(id string) string {
	rest, ok := strings.CutPrefix(id, "gemini-")
	if !ok {
		return id
	}
	var version []string
	var family []string
	for part := range strings.SplitSeq(rest, "-") {
		if isVersionPart(part) && len(family) == 0 {
			version = append(version, part)
		} else {
			family = append(family, part)
		}
	}
	if len(family) == 0 {
		return id
	}
	return strings.TrimSpace(strings.Join(family, "-") + " " + strings.Join(version, "."))
}

func isVersionPart(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}
