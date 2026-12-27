package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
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
	// maxParentCache bounds how many parsed parent transcripts stay cached.
	maxParentCache = 16
)

var (
	createdSubagentMark = []byte(`Created the following subagent:`)
	invokeSubagentMark  = []byte(`"invoke_subagent"`)
	msgTimestampMark    = []byte(`[Message] timestamp=`)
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
	brain, _ := brainDir(parentTranscript)
	if brain == "" {
		return ""
	}
	return filepath.Join(brain, id, ".system_generated", "logs", "transcript.jsonl")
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

// subagentStarter is the transcript of the conversation that started child
// subagent id, and the subagent's depth below the session whose transcript is
// given: 1 for one the session's own agent started. A child that names no
// parent counts as started by the session.
func subagentStarter(transcript, id string) (string, int) {
	path := childTranscriptPath(transcript, id)
	starter, depth := transcript, 1
	for level := 1; level <= maxSubagentDepth; level++ {
		parent := subagentParent(path)
		if parent == "" {
			break
		}
		path = childTranscriptPath(transcript, parent)
		depth = level
		// The session's transcript can be transcript_full.jsonl.
		if filepath.Dir(path) == filepath.Dir(transcript) {
			break
		}
		if level == 1 {
			starter = path
		}
	}
	return starter, depth
}

type subagentMeta struct {
	id, typ, role, prompt, result string
}

type parentSubagents struct {
	size    int64
	modTime time.Time
	order   []string
	byID    map[string]subagentMeta
}

type parentCache struct {
	mu      sync.Mutex
	entries map[string]parentSubagents
	lru     []string
}

var parentSubagentCache parentCache

func (c *parentCache) get(path string, size int64, modTime time.Time) (parentSubagents, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ps, ok := c.entries[path]
	if !ok || ps.size != size || !ps.modTime.Equal(modTime) {
		return parentSubagents{}, false
	}
	return ps, true
}

func (c *parentCache) put(path string, ps parentSubagents) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]parentSubagents)
	}
	if _, exists := c.entries[path]; !exists {
		if len(c.lru) >= maxParentCache {
			evict := c.lru[0]
			c.lru = c.lru[1:]
			delete(c.entries, evict)
		}
		c.lru = append(c.lru, path)
	}
	c.entries[path] = ps
}

func (c *parentCache) delete(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[path]; !exists {
		return
	}
	delete(c.entries, path)
	c.lru = slices.DeleteFunc(c.lru, func(p string) bool { return p == path })
}

func cachedParentSubagents(transcript string) (parentSubagents, error) {
	if transcript == "" {
		return parentSubagents{}, nil
	}
	st, err := os.Stat(transcript)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			parentSubagentCache.delete(transcript)
			return parentSubagents{}, nil
		}
		return parentSubagents{}, err
	}
	if ps, ok := parentSubagentCache.get(transcript, st.Size(), st.ModTime()); ok {
		return ps, nil
	}
	ps, err := parseParentSubagents(transcript)
	if err != nil {
		return parentSubagents{}, err
	}
	parentSubagentCache.put(transcript, ps)
	return ps, nil
}

// parseParentSubagents scans a parent transcript for invoke_subagent tool
// calls and their "Created the following subagent:" results.
func parseParentSubagents(transcript string) (parentSubagents, error) {
	if transcript == "" {
		return parentSubagents{}, nil
	}
	f, err := os.Open(transcript)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return parentSubagents{}, nil
		}
		return parentSubagents{}, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return parentSubagents{}, err
	}

	type callSlot struct {
		isInvoke          bool
		typ, role, prompt string
	}
	var calls []callSlot
	results := 0
	var order []string
	byID := map[string]*subagentMeta{}

	r := bufio.NewReaderSize(f, 64<<10)
	err = agent.EachLine(r, func(line []byte) {
		if len(bytes.TrimSpace(line)) == 0 {
			return
		}
		if len(calls) == 0 &&
			!bytes.Contains(line, invokeSubagentMark) &&
			!bytes.Contains(line, createdSubagentMark) &&
			!bytes.Contains(line, msgTimestampMark) {
			return
		}
		var e struct {
			Type      string `json:"type"`
			Content   string `json:"content"`
			ToolCalls []struct {
				Name string         `json:"name"`
				Args adapter.Fields `json:"args"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(line, &e) != nil {
			return
		}
		switch e.Type {
		case "PLANNER_RESPONSE", "USER_INPUT":
			calls, results = calls[:0], 0
			for _, tc := range e.ToolCalls {
				if tc.Name == "invoke_subagent" {
					calls = append(calls, callSlot{
						isInvoke: true,
						typ:      toolArg(tc.Args, "TypeName"),
						role:     toolArg(tc.Args, "Role"),
						prompt:   toolArg(tc.Args, "Prompt"),
					})
				} else {
					calls = append(calls, callSlot{})
				}
			}
			for len(calls) > 0 && !calls[len(calls)-1].isInvoke {
				calls = calls[:len(calls)-1]
			}
		case "SYSTEM_MESSAGE":
			if matches := msgHeaderRe.FindStringSubmatch(e.Content); len(matches) == 3 {
				if m, ok := byID[matches[1]]; ok {
					m.result = strings.TrimSpace(matches[2])
				}
			}
		default:
			var call callSlot
			if results < len(calls) {
				call = calls[results]
				results++
				if results >= len(calls) {
					calls, results = calls[:0], 0
				}
			}
			if e.Type != "GENERIC" {
				return
			}
			id := extractCreatedSubagentID(e.Content)
			if id == "" {
				return
			}
			m, exists := byID[id]
			if !exists {
				m = &subagentMeta{id: id}
				byID[id] = m
				order = append(order, id)
			}
			if call.isInvoke {
				if m.typ == "" {
					m.typ = call.typ
				}
				if m.role == "" {
					m.role = call.role
				}
				if m.prompt == "" {
					m.prompt = call.prompt
				}
			}
		}
	})
	if err != nil {
		return parentSubagents{}, err
	}
	byIDVal := make(map[string]subagentMeta, len(order))
	for _, id := range order {
		m := *byID[id]
		m.prompt = truncBytes(m.prompt)
		m.result = truncBytes(m.result)
		byIDVal[id] = m
	}
	return parentSubagents{
		size:    st.Size(),
		modTime: st.ModTime(),
		order:   order,
		byID:    byIDVal,
	}, nil
}

func extractCreatedSubagentID(content string) string {
	idx := strings.Index(content, "Created the following subagent:")
	if idx < 0 {
		return ""
	}
	rest := content[idx:]
	start := strings.IndexByte(rest, '{')
	if start < 0 {
		return ""
	}
	var obj struct {
		ConversationID string `json:"conversationId"`
	}
	if json.NewDecoder(strings.NewReader(rest[start:])).Decode(&obj) != nil {
		return ""
	}
	return obj.ConversationID
}

// SubagentIDs lists the conversation IDs of the subagents below transcript:
// its children first, then theirs, level by level.
func (Agy) SubagentIDs(transcript string) ([]string, error) {
	ps, err := cachedParentSubagents(transcript)
	if err != nil {
		return nil, err
	}
	ids := slices.Clone(ps.order)
	// Transcripts that name each other must not list a conversation twice.
	seen := map[string]bool{}
	if _, session := brainDir(transcript); session != "" {
		seen[session] = true
	}
	for _, id := range ids {
		seen[id] = true
	}
	for i := 0; i < len(ids); i++ {
		child, err := cachedParentSubagents(childTranscriptPath(transcript, ids[i]))
		if err != nil {
			continue // ReadSubagent reports it; the other subagents still count
		}
		for _, id := range child.order {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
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
	return readerContains(f, needle)
}

func readerContains(r io.Reader, needle []byte) bool {
	found := false
	_ = agent.EachLineUntil(bufio.NewReaderSize(r, 64<<10), func(line []byte) bool {
		if bytes.Contains(line, needle) {
			found = true
			return false
		}
		return true
	})
	return found
}

func outcomeFromLines(lines [][]byte, modTime time.Time) agent.Outcome {
	outcome := agent.Outcome("")
	for _, line := range lines {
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
	if outcome == "" && time.Since(modTime) >= subagentStaleAfter {
		return agent.OutcomeUnknown
	}
	return outcome
}

// SubagentEnded reports how a child subagent ended from its transcript alone;
// "" while it still runs.
func (Agy) SubagentEnded(transcript, id string) agent.Outcome {
	childPath := childTranscriptPath(transcript, id)
	if childPath == "" {
		return ""
	}
	f, err := os.Open(childPath)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	return outcomeFromLines(adapter.ReadTailLines(f, st.Size(), contextTail), st.ModTime())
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
	childPath := childTranscriptPath(transcript, id)
	if childPath == "" {
		return agent.Subagent{ID: id}, nil
	}
	f, err := os.Open(childPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agent.Subagent{ID: id}, nil
		}
		return agent.Subagent{}, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return agent.Subagent{}, err
	}
	tail := adapter.ReadTailLines(f, st.Size(), contextTail)
	outcome := outcomeFromLines(tail, st.ModTime())
	if outcome == "" {
		return agent.Subagent{ID: id}, nil
	}
	starter, depth := subagentStarter(transcript, id)
	sub := agent.Subagent{
		ID:         id,
		Transcript: childPath,
		Depth:      depth,
		Outcome:    outcome,
		Size:       st.Size(),
	}

	// Merge parent invoke_subagent metadata if available.
	if ps, err := cachedParentSubagents(starter); err == nil {
		if m, ok := ps.byID[id]; ok {
			sub.Type = m.typ
			sub.Description = m.role
			sub.Prompt = m.prompt
			sub.Result = m.result
		}
	}

	seen := map[string]bool{}
	var totals agent.Tokens
	var hasTokens bool
	var lastMsg, lastAnswer string

	parseLine := func(line []byte) {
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
				Name string         `json:"name"`
				Args adapter.Fields `json:"args"`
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
					k := stepKey(*e.StepIndex, e.CreatedAt)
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
					if msg := toolArg(tc.Args, "Message"); msg != "" {
						lastMsg = msg
					}
				}
			}
			if len(e.ToolCalls) == 0 && strings.TrimSpace(e.Content) != "" {
				lastAnswer = strings.TrimSpace(e.Content)
			}
		}
	}

	if st.Size() <= contextTail {
		for _, line := range tail {
			if len(line) > 0 {
				parseLine(line)
			}
		}
	} else {
		if err := agent.EachLine(bufio.NewReaderSize(f, 64<<10), parseLine); err != nil {
			return agent.Subagent{}, err
		}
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
