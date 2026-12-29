package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

const maxTranscript = 16 << 20

// Title derives a stand-in title from the first USER_EXPLICIT USER_INPUT line
// in transcript. Slash commands, other <tagged> messages and warm pings are
// skipped.
func (Agy) Title(transcript string) (title string, sure bool) {
	if transcript == "" {
		return "", false
	}
	f, err := os.Open(transcript)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(io.LimitReader(f, maxTranscript))
	_ = spec.EachLineUntil(r, func(line []byte) bool {
		if !bytes.Contains(line, userInputMark) {
			return true
		}
		var e struct {
			Type    string `json:"type"`
			Source  string `json:"source"`
			Content string `json:"content"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "USER_INPUT" && e.Source == "USER_EXPLICIT" {
			text := strings.Join(strings.Fields(typed(e.Content)), " ")
			if text != "" && text[0] != '<' && text[0] != '/' && !isWarm(e.Content) {
				title = adapter.TitleFrom(text)
				return false
			}
		}
		return true
	})
	return title, false
}

// typed is the text the user typed in a USER_INPUT's content: agy wraps it
// in <USER_REQUEST>, often with <ADDITIONAL_METADATA> after it.
func typed(content string) string {
	if rest, ok := strings.CutPrefix(strings.TrimSpace(content), "<USER_REQUEST>"); ok {
		content, _, _ = strings.Cut(rest, "</USER_REQUEST>")
	}
	return content
}
