package claude

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

var _ agent.Handoffer = Claude{}

// Claude Code caches a prompt for 5 minutes or for an hour, as the
// request asks; each call's usage tells how many tokens it wrote at each
// (cache_creation). A read renews an entry for its own time.
const (
	ttlLong  = time.Hour
	ttlShort = 5 * time.Minute
)

// handoffTail is how much of a transcript's end the handoff turn is read
// from: the turn is the session's last.
const handoffTail = 8 << 20

// CacheExpiry: the main agent's last model call that wrote to the cache
// tells the cache's time; its timestamp plus that time is when it goes
// cold. A call that only read renews what it read.
func (Claude) CacheExpiry(transcript string) (last, expiry time.Time, short, ok bool) {
	lines := tailLines(transcript, contextTail)
	for _, line := range slices.Backward(lines) {
		if !bytes.Contains(line, []byte(`"assistant"`)) || !bytes.Contains(line, []byte(`"usage"`)) {
			continue
		}
		var e struct {
			Type      string    `json:"type"`
			Sidechain bool      `json:"isSidechain"`
			Timestamp time.Time `json:"timestamp"`
			Message   struct {
				Model string `json:"model"`
				Usage *struct {
					Creation *struct {
						Long  int64 `json:"ephemeral_1h_input_tokens"`
						Short int64 `json:"ephemeral_5m_input_tokens"`
					} `json:"cache_creation"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.Sidechain || e.Message.Usage == nil || e.Message.Model == "<synthetic>" {
			continue
		}
		if last.IsZero() {
			last = e.Timestamp
		}
		c := e.Message.Usage.Creation
		switch {
		case c == nil || (c.Long == 0 && c.Short == 0):
			continue // read only: an earlier write tells the time
		case c.Short > 0:
			return last, last.Add(ttlShort), true, true
		default:
			return last, last.Add(ttlLong), false, true
		}
	}
	return time.Time{}, time.Time{}, false, false
}

// HandoffPrompt runs workshop-handoff's skill in its automatic form: it
// answers with the block and copies nothing.
func (Claude) HandoffPrompt() string { return "/handoff auto" }

// ClearInput is Claude Code's /clear: the session ends and a new one
// starts in the same process (SessionStart source clear).
func (Claude) ClearInput() string { return "/clear" }

// ResumeInput is Claude Code's /resume with a session id: the running
// process leaves its session for that one, and what runs in the process
// (background shells, Monitors, crons) goes on.
func (Claude) ResumeInput(session string) string { return "/resume " + session }

// stateTools are the tools whose call in a handoff turn changes what the
// handoff hands on: a file, a message sent, a subagent, a job.
var stateTools = []string{"Edit", "Write", "NotebookEdit", "SendMessage", "Agent", "CronCreate", "CronDelete", "TaskStop"}

// HandoffTurn reads the turn whose prompt came at or after since: its
// prompt's line, its tool calls, and its last message once the transcript
// has it (Claude Code writes the answer after the Stop hook). After tells
// that a line of another turn came after the answer.
func (Claude) HandoffTurn(transcript string, since time.Time) (agent.HandoffTurn, bool) {
	var (
		t       agent.HandoffTurn
		found   bool
		msg     string // the id of the message read last
		text    []string
		answer  string // the id of the message that ended the turn
		changed = map[string]bool{}
	)
	for _, line := range tailLines(transcript, handoffTail) {
		if len(line) == 0 {
			continue
		}
		var e struct {
			Type      string    `json:"type"`
			Sidechain bool      `json:"isSidechain"`
			Meta      bool      `json:"isMeta"`
			UUID      string    `json:"uuid"`
			Timestamp time.Time `json:"timestamp"`
			Message   struct {
				ID         string          `json:"id"`
				StopReason string          `json:"stop_reason"`
				Content    json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain || (e.Type != "user" && e.Type != "assistant") {
			continue
		}
		if !found {
			if e.Type == "user" && !e.Meta && !e.Timestamp.Before(since) && !isToolResult(e.Message.Content) {
				found, t.PromptID = true, e.UUID
			}
			continue
		}
		if e.Type == "user" {
			if answer != "" && !e.Meta && !isToolResult(e.Message.Content) {
				t.After = true
				break
			}
			continue // a tool's result, the skill's text
		}
		if answer != "" && e.Message.ID != answer {
			t.After = true
			break
		}
		// Each block of a message is a line of its own, all with the
		// message's id and stop reason.
		if e.Message.ID != msg {
			msg, text = e.Message.ID, nil
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Name string `json:"name"`
		}
		_ = json.Unmarshal(e.Message.Content, &blocks) // not a list: no blocks
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					text = append(text, b.Text)
				}
			case "tool_use":
				if slices.Contains(stateTools, b.Name) {
					changed[b.Name] = true
				}
			}
		}
		if stop := e.Message.StopReason; stop != "" && stop != "tool_use" {
			answer = msg
			t.Ended, t.AnswerID, t.Text = true, e.UUID, strings.Join(text, "\n\n")
		}
	}
	for name := range changed {
		t.Changed = append(t.Changed, name)
	}
	slices.Sort(t.Changed)
	return t, found
}

// toolResult reports whether a user line's content is a tool's result.
func isToolResult(content json.RawMessage) bool {
	return bytes.Contains(content, []byte(`"tool_result"`))
}

// BackgroundWork: the process's file says "shell" while a background
// shell it started runs.
func (c Claude) BackgroundWork(pid int, session string, getenv func(string) string) bool {
	f, ok := c.process(pid, session, getenv)
	return ok && f.Status == "shell"
}

// ScratchFiles are the paths in text that lie in the scratchpad Claude
// Code gives session: <base>/<project>/<session id>/scratchpad/…
func (Claude) ScratchFiles(text, session string) []string {
	var out []string
	for _, m := range scratchPath.FindAllStringSubmatchIndex(text, -1) {
		if text[m[2]:m[3]] != session {
			continue
		}
		root := text[m[0]:m[3]] + "/scratchpad"
		p := strings.TrimRight(text[m[0]:m[1]], ".,:;")
		if c := filepath.Clean(p); strings.HasPrefix(c, root+"/") && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// scratchPath is a path below a session's scratchpad, up to the first
// character that no path in a block's text has: white space, a quote, a
// bracket.
var scratchPath = regexp.MustCompile(`/[^\s` + "`" + `'"()<>\[\]{}]*?/-[^/\s]*/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/scratchpad/[^\s` + "`" + `'"()<>\[\]{}]+`)

// ContextOutput is what a SessionStart hook prints for Claude Code to add
// text to the session's first request.
func (Claude) ContextOutput(text string) ([]byte, error) {
	type specific struct {
		Event   string `json:"hookEventName"`
		Context string `json:"additionalContext"`
	}
	return json.Marshal(struct {
		Specific specific `json:"hookSpecificOutput"`
	}{specific{"SessionStart", text}})
}
