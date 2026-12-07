package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
)

const (
	titleWords    = 3
	titleChars    = 15
	maxTranscript = 16 << 20
)

var openers = regexp.MustCompile(`(?i)^(?:(?:hey|hi|hello|ok|okay|so|now|please|pls|also|and|can you|could you|would you|will you|let'?s|i want you to|i need you to|i'd like you to)[ ,:]+)+`)

// Title derives a stand-in title from the first USER_EXPLICIT USER_INPUT line
// in transcript. Slash commands and <tagged> messages are skipped.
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
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, userInputMark) {
			var e struct {
				Type    string `json:"type"`
				Source  string `json:"source"`
				Content string `json:"content"`
			}
			if json.Unmarshal(line, &e) == nil && e.Type == "USER_INPUT" && e.Source == "USER_EXPLICIT" {
				text := strings.Join(strings.Fields(e.Content), " ")
				if text != "" && text[0] != '<' && text[0] != '/' {
					return titleFrom(text), false
				}
			}
		}
		if err != nil {
			return "", false
		}
	}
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
