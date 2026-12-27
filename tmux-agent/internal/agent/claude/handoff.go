package claude

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// handoffTail is how much of a transcript's end is read for what a handoff
// put there.
const handoffTail = 8 << 20

// stopFeedback starts the row of what a Stop hook told the agent.
const stopFeedback = "Stop hook feedback"

// LastCallWritten: Claude Code runs the Stop hooks before it writes the
// turn's last call. What a call answers (a prompt, a message, a job, a
// tool's result, a ! command, which sends no prompt hook) is a user row and
// comes before it; a Stop hook's feedback can come after the call of a turn
// it does not take on, and /compact writes a back-dated isCompactSummary
// user row with no assistant call after it.
func (Claude) LastCallWritten(transcript string, ended time.Time) bool {
	for _, line := range slices.Backward(adapter.TailLines(transcript, contextTail)) {
		var e struct {
			transcriptRow
			CompactSummary bool `json:"isCompactSummary"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain || e.CompactSummary {
			continue
		}
		switch {
		case e.Type == "assistant" && e.Message.Model != syntheticModel:
			return true
		case e.Type == "user" && !e.Timestamp.After(ended) && !strings.HasPrefix(firstText(e.Message.Content), stopFeedback):
			return false
		}
	}
	return true
}

// HandoffPrompt runs workshop-handoff's skill in its automatic form: it
// answers with the block and copies nothing.
func (Claude) HandoffPrompt() string { return "/handoff auto" }

// ResumeInput is Claude Code's /resume with a session id: the running
// process leaves its session for that one. Its name and the address other
// sessions know it by belong to the process, and go along.
func (Claude) ResumeInput(session string) string { return "/resume " + session }

// stateTools are the tools whose call in a handoff turn changes what the
// handoff hands on: a file, a message sent, a subagent, a task. Jobs made or
// deleted in the turn are in the list its Stop gives.
var stateTools = []string{"Edit", "Write", "NotebookEdit", "SendMessage", "Agent", "TaskStop"}

// BackgroundWork: the process's file says "shell" while a background
// shell it started runs.
func (c Claude) BackgroundWork(pid int, session string, getenv func(string) string) bool {
	f, ok := c.process(pid, session, getenv)
	return ok && f.Status == "shell"
}

// SameProject: a project's folder is named after its path, each character
// but letters and digits a dash.
func (Claude) SameProject(transcript, dir string) bool {
	name := strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}
		return '-'
	}, dir)
	return filepath.Base(filepath.Dir(transcript)) == name
}

// Joined: a message that a running turn takes is a queued_command. One the
// hook blocks leaves none.
func (Claude) Joined(transcript string, since time.Time) bool {
	for _, line := range adapter.TailLines(transcript, handoffTail) {
		if !bytes.Contains(line, []byte(`"queued_command"`)) {
			continue
		}
		var e struct {
			transcriptRow
			Attachment struct {
				Type string `json:"type"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "attachment" && !e.Sidechain &&
			e.Attachment.Type == "queued_command" && !e.Timestamp.Before(since) {
			return true
		}
	}
	return false
}

// rateLimit is the error of the line Claude Code answers with itself
// (model <synthetic>) over a usage limit.
const rateLimit = "rate_limit"

// UsageLimited: the main agent's last answer is Claude Code's line of a
// usage limit.
func (Claude) UsageLimited(transcript string, since time.Time) bool {
	for _, line := range slices.Backward(adapter.TailLines(transcript, contextTail)) {
		if !bytes.Contains(line, []byte(`"assistant"`)) {
			continue
		}
		var e struct {
			transcriptRow
			Error string `json:"error"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Sidechain {
			continue
		}
		return e.Error == rateLimit && !e.Timestamp.Before(since)
	}
	return false
}
