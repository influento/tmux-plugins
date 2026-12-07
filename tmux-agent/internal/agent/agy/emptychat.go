package agy

import (
	"path/filepath"
	"strings"
	"unicode"
)

// bannerTitle starts the line of agy's banner that names the program.
const bannerTitle = "Antigravity CLI"

// EmptyChat reports whether agy's screen (capture-pane -e) shows a chat with
// no conversation yet, as /new and /clear leave it: the banner at the top
// and only blank lines between the banner and the input box. A conversation
// starts right below the banner, and scrolls the banner away once it fills
// the screen.
func (a Agy) EmptyChat(screen string) bool {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	plain := make([]string, len(lines))
	for i, l := range lines {
		plain[i] = strings.TrimRightFunc(sgr.ReplaceAllString(l, ""), unicode.IsSpace)
	}
	box, ok := inputBox(plain)
	if !ok {
		return false
	}
	title := -1
	for i := range box {
		if strings.Contains(plain[i], bannerTitle) {
			title = i
			break
		}
	}
	if title < 0 {
		return false
	}
	end := title
	for end < box && plain[end] != "" {
		end++
	}
	for _, l := range plain[end:box] {
		if l != "" {
			return false
		}
	}
	return true
}

// historyFile is agy's log of the user's input in its state folder, slash
// commands included: agy writes it at /new and /clear.
const historyFile = "history.jsonl"

// WatchedFiles is agy's input history: /new and /clear send no hook. A
// transcript is <state>/brain/<session>/.system_generated/logs/transcript.jsonl.
func (Agy) WatchedFiles(transcript string) []string {
	brain := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(transcript))))
	if filepath.Base(brain) != "brain" {
		return nil
	}
	return []string{filepath.Join(filepath.Dir(brain), historyFile)}
}
