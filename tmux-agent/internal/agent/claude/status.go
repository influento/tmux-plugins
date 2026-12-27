package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Claude Code keeps a file for each of its running processes,
// sessions/<pid>.json in its folder, with the process's session and its
// status: "busy" while a turn runs, "waiting" on a dialog, "idle" at the
// prompt, "shell" at the prompt while a background shell it started runs
// (seen in 2.1.330, which counts it as idle too). statusUpdatedAt is when
// the status last changed, in Unix milliseconds. A turn the user ends
// with Esc before the first token sends no hook and writes no transcript
// line; only this file tells. (Seen in 2.1.325.) name is the session's
// name, the address that SendMessage and ListAgents use (2.1.329);
// SendMessage also takes uds:<messagingSocketPath> (2.1.337).

// processFile is what tmux-agent reads of the file.
type processFile struct {
	SessionID string `json:"sessionId"`
	Status    string `json:"status"`
	Since     int64  `json:"statusUpdatedAt"`
	Name      string `json:"name"`
	Socket    string `json:"messagingSocketPath"`
}

// StatusFile is the file Claude Code keeps for its process pid.
func (Claude) StatusFile(pid int, getenv func(string) string) string {
	return filepath.Join(configDir(getenv), "sessions", strconv.Itoa(pid)+".json")
}

// process reads the file of process pid; ok is false when it is missing,
// unreadable or of another session.
func (c Claude) process(pid int, session string, getenv func(string) string) (processFile, bool) {
	f, ok := c.processNow(pid, getenv)
	return f, ok && f.SessionID == session
}

// processNow reads the file of process pid, whatever its session.
func (c Claude) processNow(pid int, getenv func(string) string) (processFile, bool) {
	data, err := os.ReadFile(c.StatusFile(pid, getenv))
	if err != nil {
		return processFile{}, false
	}
	var f processFile
	if json.Unmarshal(data, &f) != nil || f.SessionID == "" {
		return processFile{}, false
	}
	return f, true
}

// SessionOf: the process's file names the session, from the moment a
// /resume or /clear changes it and before any hook runs.
func (c Claude) SessionOf(pid int, getenv func(string) string) (string, bool) {
	f, ok := c.processNow(pid, getenv)
	return f.SessionID, ok
}

var idleStatuses = []string{"idle", "shell"}

// IdleSince reports when Claude Code's process pid went idle in session:
// ok is false while it works or waits on a dialog, or when its file is
// missing, unreadable or of another session.
func (c Claude) IdleSince(_ context.Context, pid int, session string, getenv func(string) string) (time.Time, bool) {
	f, ok := c.process(pid, session, getenv)
	if !ok || !slices.Contains(idleStatuses, f.Status) || f.Since <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(f.Since), true
}

// AwaitsSubagents: while subagents run, the process's status stays busy
// after the turn's end. Once its Stop hooks ran, Claude Code writes a
// turn_duration row with how many subagents it waits for; a report, a
// prompt or an answer after it is another turn's. (Seen in 2.1.357.)
func (Claude) AwaitsSubagents(transcript string) (time.Time, bool) {
	for _, line := range slices.Backward(tailLines(transcript, interruptTail)) {
		var e struct {
			Type      string    `json:"type"`
			Subtype   string    `json:"subtype"`
			Sidechain bool      `json:"isSidechain"`
			Meta      bool      `json:"isMeta"`
			Timestamp time.Time `json:"timestamp"`
			Pending   int       `json:"pendingBackgroundAgentCount"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain || e.Meta {
			continue
		}
		switch {
		case e.Subtype == "turn_duration":
			return e.Timestamp, e.Pending > 0 && !e.Timestamp.IsZero()
		case e.Type == "assistant":
			return time.Time{}, false
		case e.Type == "user":
			// A command of the input box, such as /model, starts no turn.
			text := firstText(e.Message.Content)
			if !strings.HasPrefix(text, "<command-name>") && !strings.HasPrefix(text, "<local-command-") {
				return time.Time{}, false
			}
		}
	}
	return time.Time{}, false
}

// sendMessage is Claude Code's tool that sends to another session.
const sendMessage = "SendMessage"

// udsScheme starts SendMessage's address of a session by its process's
// socket.
const udsScheme = "uds:"

// PeerAddresses: SendMessage reaches a session by its name, or by its
// process's socket.
func (c Claude) PeerAddresses(pid int, session string, getenv func(string) string) []string {
	f, ok := c.process(pid, session, getenv)
	if !ok {
		return nil
	}
	var to []string
	if f.Name != "" {
		to = append(to, f.Name)
	}
	if f.Socket != "" {
		to = append(to, udsScheme+f.Socket)
	}
	return to
}
