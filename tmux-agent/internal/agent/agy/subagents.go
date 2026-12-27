package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

const (
	// maxSubagentText bounds the prompt and result text kept in a subagent record.
	maxSubagentText = 64 << 10
	// subagentStaleAfter is how long an unfinished child transcript stays
	// unwritten before counting as ended with OutcomeUnknown.
	subagentStaleAfter = time.Hour
	// maxSubagentDepth bounds the walk from a child up to its root, so
	// transcripts that name each other end it.
	maxSubagentDepth = 16
)

var (
	createdSubagentMark = []byte(`Created the following subagent:`)
	invokeSubagentMark  = []byte(`"invoke_subagent"`)
	// msgHeaderRe matches a message between agents: its sender and its text,
	// without the closing tag of the element agy wraps it in.
	msgHeaderRe = regexp.MustCompile(`(?s)\[Message\] timestamp=\S+ sender=([0-9a-f-]{36})\b[^\n]* content=(.*?)(?:\n</SYSTEM_MESSAGE>\s*)?$`)
)

// childTranscriptPath resolves a child subagent's transcript.jsonl beside its
// parent's brain/<parent-id>/.system_generated/logs/transcript[_full].jsonl.
func childTranscriptPath(parentTranscript, id string) string {
	if parentTranscript == "" || id == "" {
		return ""
	}
	// .../brain/<parent>/.system_generated/logs/transcript.jsonl -> .../brain
	brainDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(parentTranscript))))
	return filepath.Join(brainDir, id, ".system_generated", "logs", "transcript.jsonl")
}

// isSubagentTranscript reports whether transcript belongs to a child subagent
// conversation (starts with a [Message] from a parent UUID before any
// USER_INPUT). Used by Transcripts to avoid double-counting subagent tokens.
func isSubagentTranscript(path string) bool {
	return subagentParent(path) != ""
}

// subagentParent is the conversation that started the child subagent whose
// transcript is given, "" for a top-level conversation.
func subagentParent(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 32<<10)
	n := 0
	parent := ""
	_ = agent.EachLineUntil(r, func(line []byte) bool {
		n++
		var e struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		if json.Unmarshal(line, &e) == nil {
			switch e.Type {
			case "USER_INPUT":
				return false
			case "SYSTEM_MESSAGE":
				if m := msgHeaderRe.FindStringSubmatch(e.Content); m != nil {
					parent = m[1]
					return false
				}
			}
		}
		return n < 10
	})
	return parent
}

// subagentRoot is the top-level conversation above the child subagent whose
// transcript is given, "" when the transcript is no child's.
func subagentRoot(transcript string) string {
	root := ""
	for range maxSubagentDepth {
		parent := subagentParent(transcript)
		if parent == "" {
			break
		}
		root = parent
		transcript = childTranscriptPath(transcript, parent)
	}
	return root
}

type subagentMeta struct {
	id, typ, role, prompt, result string
}

// parseParentSubagents scans a parent transcript for invoke_subagent tool
// calls and their "Created the following subagent:" results.
func parseParentSubagents(transcript string) ([]subagentMeta, error) {
	if transcript == "" {
		return nil, nil
	}
	f, err := os.Open(transcript)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	type pendingCall struct {
		typ, role, prompt string
	}
	var pending []pendingCall
	var order []string
	byID := map[string]*subagentMeta{}

	r := bufio.NewReaderSize(f, 64<<10)
	err = agent.EachLine(r, func(line []byte) {
		switch {
		case bytes.Contains(line, invokeSubagentMark):
			var e struct {
				Type      string `json:"type"`
				ToolCalls []struct {
					Name string `json:"name"`
					Args fields `json:"args"`
				} `json:"tool_calls"`
			}
			if json.Unmarshal(line, &e) != nil || e.Type != "PLANNER_RESPONSE" {
				return
			}
			for _, tc := range e.ToolCalls {
				if tc.Name != "invoke_subagent" {
					continue
				}
				pending = append(pending, pendingCall{
					typ:    tc.Args.arg("TypeName"),
					role:   tc.Args.arg("Role"),
					prompt: tc.Args.arg("Prompt"),
				})
			}
		case bytes.Contains(line, createdSubagentMark):
			var e struct {
				Type    string `json:"type"`
				Content string `json:"content"`
			}
			if json.Unmarshal(line, &e) != nil || e.Type != "GENERIC" {
				return
			}
			id := extractCreatedSubagentID(e.Content)
			if id == "" {
				return
			}
			var call pendingCall
			if len(pending) > 0 {
				call = pending[0]
				pending = pending[1:]
			}
			m, exists := byID[id]
			if !exists {
				m = &subagentMeta{id: id}
				byID[id] = m
				order = append(order, id)
			}
			if m.typ == "" {
				m.typ = call.typ
			}
			if m.role == "" {
				m.role = call.role
			}
			if m.prompt == "" {
				m.prompt = call.prompt
			}
		case bytes.Contains(line, []byte(`[Message] timestamp=`)):
			var e struct {
				Type    string `json:"type"`
				Content string `json:"content"`
			}
			if json.Unmarshal(line, &e) != nil || e.Type != "SYSTEM_MESSAGE" {
				return
			}
			if matches := msgHeaderRe.FindStringSubmatch(e.Content); len(matches) == 3 {
				if m, ok := byID[matches[1]]; ok {
					m.result = strings.TrimSpace(matches[2])
				}
			}
		}
	})
	if err != nil {
		return nil, err
	}
	out := make([]subagentMeta, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, nil
}

func extractCreatedSubagentID(content string) string {
	idx := strings.Index(content, "Created the following subagent:")
	if idx < 0 {
		return ""
	}
	rest := content[idx:]
	start := strings.IndexByte(rest, '{')
	end := strings.IndexByte(rest, '}')
	if start < 0 || end <= start {
		return ""
	}
	var obj struct {
		ConversationID string `json:"conversationId"`
	}
	if json.Unmarshal([]byte(rest[start:end+1]), &obj) != nil {
		return ""
	}
	return obj.ConversationID
}

// SubagentIDs lists the child subagent conversation IDs spawned from transcript.
func (Agy) SubagentIDs(transcript string) ([]string, error) {
	metas, err := parseParentSubagents(transcript)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(metas))
	for _, m := range metas {
		ids = append(ids, m.id)
	}
	return ids, nil
}

// SubagentSessions lists every top-level agy session whose transcript spawned
// at least one subagent.
func (a Agy) SubagentSessions(getenv func(string) string) ([]agent.SessionFiles, error) {
	all, err := a.Transcripts(getenv)
	if err != nil {
		return nil, err
	}
	var out []agent.SessionFiles
	for _, sf := range all {
		if fileContains(sf.Transcript, createdSubagentMark) {
			out = append(out, sf)
		}
	}
	return out, nil
}

func fileContains(path string, needle []byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	found := false
	_ = agent.EachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) {
		if !found && bytes.Contains(line, needle) {
			found = true
		}
	})
	return found
}

// SubagentEnded reports how a child subagent ended from its transcript alone;
// "" while it still runs.
func (Agy) SubagentEnded(transcript, id string) agent.Outcome {
	childPath := childTranscriptPath(transcript, id)
	if childPath == "" {
		return ""
	}
	st, err := os.Stat(childPath)
	if err != nil {
		return ""
	}
	outcome := agent.Outcome("")
	for _, line := range tailLines(childPath) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e struct {
			Type      string            `json:"type"`
			Status    string            `json:"status"`
			Content   string            `json:"content"`
			ToolCalls []json.RawMessage `json:"tool_calls"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch {
		case e.Status == "CANCELED":
			outcome = agent.OutcomeStopped
		case e.Type == "SYSTEM_MESSAGE" && msgHeaderRe.MatchString(e.Content):
			// A new prompt arrived from the parent; the subagent is running again.
			outcome = ""
		case e.Type == "PLANNER_RESPONSE":
			if len(e.ToolCalls) == 0 {
				outcome = agent.OutcomeDone
			} else {
				outcome = ""
			}
		}
	}
	if outcome == "" && time.Since(st.ModTime()) >= subagentStaleAfter {
		return agent.OutcomeUnknown
	}
	return outcome
}

// SubagentSize is the child transcript's size in bytes, 0 when missing.
func (Agy) SubagentSize(transcript, id string) (int64, error) {
	childPath := childTranscriptPath(transcript, id)
	if childPath == "" {
		return 0, nil
	}
	st, err := os.Stat(childPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	return st.Size(), nil
}

// ReadSubagent reads a child subagent's outcome, metadata, prompt, result,
// and token usage once it has ended. While it still runs, Outcome is "" and
// the child history is left unread.
func (a Agy) ReadSubagent(transcript, id string) (agent.Subagent, error) {
	outcome := a.SubagentEnded(transcript, id)
	if outcome == "" {
		return agent.Subagent{ID: id}, nil
	}
	childPath := childTranscriptPath(transcript, id)
	st, err := os.Stat(childPath)
	if err != nil {
		return agent.Subagent{}, err
	}
	sub := agent.Subagent{
		ID:         id,
		Transcript: childPath,
		Depth:      1,
		Outcome:    outcome,
		Size:       st.Size(),
	}

	// Merge parent invoke_subagent metadata if available.
	if metas, err := parseParentSubagents(transcript); err == nil {
		for _, m := range metas {
			if m.id == id {
				sub.Type = m.typ
				sub.Description = m.role
				sub.Prompt = truncBytes(m.prompt)
				sub.Result = truncBytes(m.result)
				break
			}
		}
	}

	f, err := os.Open(childPath)
	if err != nil {
		return agent.Subagent{}, err
	}
	defer func() { _ = f.Close() }()

	seen := map[string]bool{}
	var totals agent.Tokens
	var hasTokens bool
	var lastMsg, lastAnswer string

	err = agent.EachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) {
		var e struct {
			StepIndex       *int   `json:"step_index"`
			Type            string `json:"type"`
			CreatedAt       string `json:"created_at"`
			Model           string `json:"model"`
			InputTokens     int64  `json:"input_tokens"`
			CacheReadTokens int64  `json:"cache_read_tokens"`
			OutputTokens    int64  `json:"output_tokens"`
			Content         string `json:"content"`
			ToolCalls       []struct {
				Name string `json:"name"`
				Args fields `json:"args"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(line, &e) != nil {
			return
		}
		if at, err := time.Parse(time.RFC3339Nano, e.CreatedAt); err == nil {
			if sub.Started.IsZero() || at.Before(sub.Started) {
				sub.Started = at
			}
			if at.After(sub.Ended) {
				sub.Ended = at
			}
		}
		switch e.Type {
		case "SYSTEM_MESSAGE":
			if sub.Prompt == "" {
				if matches := msgHeaderRe.FindStringSubmatch(e.Content); len(matches) == 3 {
					sub.Prompt = truncBytes(strings.TrimSpace(matches[2]))
				}
			}
		case "PLANNER_RESPONSE":
			if e.Model != "" {
				sub.Model, sub.Effort = splitModelEffort(e.Model)
			}
			if e.InputTokens != 0 || e.CacheReadTokens != 0 || e.OutputTokens != 0 {
				dup := false
				if e.StepIndex != nil {
					k := strconv.Itoa(*e.StepIndex)
					if seen[k] {
						dup = true
					} else {
						seen[k] = true
					}
				}
				if !dup {
					call := agent.Tokens{
						Input:     e.InputTokens,
						CacheRead: e.CacheReadTokens,
						Output:    e.OutputTokens,
					}
					if longContext(sub.Model, call.Context()) {
						call = call.AsLong()
					}
					totals = totals.Plus(call)
					hasTokens = true
				}
			}
			for _, tc := range e.ToolCalls {
				if tc.Name == "send_message" {
					if msg := tc.Args.arg("Message"); msg != "" {
						lastMsg = msg
					}
				}
			}
			if len(e.ToolCalls) == 0 && strings.TrimSpace(e.Content) != "" {
				lastAnswer = strings.TrimSpace(e.Content)
			}
		}
	})
	if err != nil {
		return agent.Subagent{}, err
	}
	if hasTokens {
		sub.Tokens = &totals
	}
	if sub.Result == "" {
		if lastMsg != "" {
			sub.Result = truncBytes(lastMsg)
		} else if lastAnswer != "" {
			sub.Result = truncBytes(lastAnswer)
		}
	}
	return sub, nil
}

func truncBytes(s string) string {
	if len(s) <= maxSubagentText {
		return s
	}
	n := maxSubagentText
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
