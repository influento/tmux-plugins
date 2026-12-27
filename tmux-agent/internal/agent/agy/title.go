package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

const (
	titleWords    = 3
	titleChars    = 15
	maxTranscript = 16 << 20
)

var openers = regexp.MustCompile(`(?i)^(?:(?:hey|hi|hello|ok|okay|so|now|please|pls|also|and|can you|could you|would you|will you|let'?s|i want you to|i need you to|i'd like you to)[ ,:]+)+`)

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
	_ = agent.EachLineUntil(r, func(line []byte) bool {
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
				title = titleFrom(text)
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

func titleFrom(text string) string {
	text = openers.ReplaceAllString(text, "")
	words := strings.Split(strings.TrimLeft(strings.ReplaceAll(text, "#", ""), " "), " ")
	if len(words) > titleWords {
		words = words[:titleWords]
	}
	t := truncRunes(strings.Join(words, " "), titleChars)
	return strings.TrimRight(t, " .,;:!?-")
}
