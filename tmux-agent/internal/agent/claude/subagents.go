package claude

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// Claude Code keeps each subagent of a session next to the session's
// transcript: <session>/subagents/agent-<id>.jsonl, its full history, and
// agent-<id>.meta.json, its type, description, depth and whether it
// finished or the user stopped it. A workflow's subagents are a folder
// deeper, in subagents/workflows/<workflow>. The history can run to
// gigabytes (it holds every request), so it is read a line at a time, and
// only the lines that matter are parsed.

var (
	_ agent.SubagentReader = Claude{}
	_ agent.SubagentSizer  = Claude{}
)

const (
	// maxLine is the longest history line read; longer ones (a request
	// with a whole file in it) carry nothing a record keeps.
	maxLine = 16 << 20
	// maxText bounds the prompt and the result a record keeps.
	maxText = 64 << 10
	// staleAfter is how long the files of a subagent that never said it
	// ended stay unwritten before it counts as over.
	staleAfter = time.Hour
)

// subagentsDir is the folder of a session's subagents.
func subagentsDir(transcript string) string {
	return filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
}

// subagentGlob lists the files that match name in a subagents folder and
// in its workflows' folders.
func subagentGlob(dir, name string) ([]string, error) {
	var out []string
	for _, d := range []string{"", filepath.Join("workflows", "*")} {
		names, err := filepath.Glob(filepath.Join(dir, d, name))
		if err != nil {
			return nil, err
		}
		out = append(out, names...)
	}
	return out, nil
}

// metaFile is a subagent's meta file.
func metaFile(transcript, id string) (string, error) {
	names, err := subagentGlob(subagentsDir(transcript), "agent-"+id+".meta.json")
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", os.ErrNotExist
	}
	return names[0], nil
}

// SubagentIDs lists the subagents in a session's folder, by their meta
// files; Claude Code's hidden helpers have none.
func (Claude) SubagentIDs(transcript string) ([]string, error) {
	if transcript == "" {
		return nil, nil
	}
	names, err := subagentGlob(subagentsDir(transcript), "agent-*.meta.json")
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(names))
	for _, n := range names {
		ids = append(ids, strings.TrimSuffix(strings.TrimPrefix(filepath.Base(n), "agent-"), ".meta.json"))
	}
	return ids, nil
}

// SubagentSessions lists the sessions with a subagents folder, in Claude
// Code's projects folder ($CLAUDE_CONFIG_DIR, else ~/.claude).
func (Claude) SubagentSessions(getenv func(string) string) ([]agent.SessionFiles, error) {
	base := getenv("CLAUDE_CONFIG_DIR")
	if !filepath.IsAbs(base) {
		base = filepath.Join(getenv("HOME"), ".claude")
	}
	dirs, err := filepath.Glob(filepath.Join(base, "projects", "*", "*", "subagents"))
	if err != nil {
		return nil, err
	}
	out := make([]agent.SessionFiles, 0, len(dirs))
	for _, d := range dirs {
		session := filepath.Dir(d)
		out = append(out, agent.SessionFiles{Session: filepath.Base(session), Transcript: session + ".jsonl"})
	}
	return out, nil
}

// WatchedFiles are the session's subagent files: their meta files say
// when one ends.
func (Claude) WatchedFiles(transcript string) []string {
	return []string{subagentsDir(transcript)}
}

// SubagentEnded reads how a subagent ended from its meta file alone.
func (Claude) SubagentEnded(transcript, id string) agent.Outcome {
	name, err := metaFile(transcript, id)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return ""
	}
	var m meta
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	switch {
	case m.Finished:
		return agent.OutcomeDone
	case m.StoppedByUser:
		return agent.OutcomeStopped
	}
	return ""
}

// meta is a subagent's meta file.
type meta struct {
	AgentType     string `json:"agentType"`
	Description   string `json:"description"`
	SpawnDepth    int    `json:"spawnDepth"`
	Finished      bool   `json:"finished"`
	StoppedByUser bool   `json:"stoppedByUser"`
}

// ReadSubagent reads a subagent's meta file and, once it ended, its
// history. One whose meta never says it ended counts as over, its outcome
// unknown, when its history has not been written for staleAfter.
//
// A subagent that runs across a /clear has its files split: the history
// up to the /clear in the old session's folder, under a meta that never
// says it ended, and the rest in the new session's. Its parts are the
// histories of its id in the sessions of the project's folder, oldest
// write first. Read from the first part, it is all of them; read from a
// later one, it is only Elsewhere, the session of the first.
func (c Claude) ReadSubagent(transcript, id string) (agent.Subagent, error) {
	name, err := metaFile(transcript, id)
	if err != nil {
		return agent.Subagent{}, err
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return agent.Subagent{}, err
	}
	var m meta
	if err := json.Unmarshal(data, &m); err != nil {
		return agent.Subagent{}, err
	}
	sub := agent.Subagent{ID: id, Type: m.AgentType, Description: m.Description, Depth: m.SpawnDepth, Transcript: strings.TrimSuffix(name, ".meta.json") + ".jsonl"}
	parts, err := historyParts(transcript, id)
	if err != nil {
		return sub, err
	}
	switch own := slices.Index(parts, sub.Transcript); {
	case own < 0:
		parts = nil // its history is gone: another session's copy of its meta keeps none
	case own > 0:
		sub.Elsewhere = partSession(transcript, parts[0])
		return sub, nil
	}
	last := sub.Transcript
	if len(parts) > 1 {
		last = parts[len(parts)-1]
		if data, err := os.ReadFile(strings.TrimSuffix(last, ".jsonl") + ".meta.json"); err == nil {
			_ = json.Unmarshal(data, &m) // a damaged meta of a later part: the first part's says how it ended
		}
	}
	switch {
	case m.Finished:
		sub.Outcome = agent.OutcomeDone
	case m.StoppedByUser:
		sub.Outcome = agent.OutcomeStopped
	default:
		fi, err := os.Stat(last)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return sub, err
		}
		if err == nil && time.Since(fi.ModTime()) < staleAfter {
			return sub, nil // it still runs
		}
		sub.Outcome = agent.OutcomeUnknown
	}
	if len(parts) == 0 {
		return sub, nil // Claude Code deleted its history
	}
	var h history
	seen := map[string]bool{}
	if sub.Size, err = partsSize(parts); err != nil {
		return sub, err
	}
	for i, p := range parts {
		ph, err := readHistoryFile(p, seen)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return sub, err
		}
		if i == 0 {
			h = ph
			continue
		}
		h.add(ph)
	}
	sub.Prompt, sub.Result, sub.Model, sub.Effort, sub.Tokens = h.prompt, h.result, h.model, h.effort, &h.tokens
	sub.Started, sub.Ended = h.first, h.last
	return sub, nil
}

// historyParts lists the histories of subagent id in the sessions of
// transcript's project folder, oldest write first: one part, or none
// when its history is gone, unless it ran across a /clear.
func historyParts(transcript, id string) ([]string, error) {
	paths, err := subagentGlob(filepath.Join(filepath.Dir(transcript), "*", "subagents"), "agent-"+id+".jsonl")
	if err != nil {
		return nil, err
	}
	type part struct {
		path string
		mod  time.Time
	}
	parts := make([]part, 0, len(paths))
	for _, p := range paths {
		fi, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		parts = append(parts, part{p, fi.ModTime()})
	}
	slices.SortFunc(parts, func(a, b part) int { return a.mod.Compare(b.mod) })
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = p.path
	}
	return out, nil
}

// partSession is the session whose folder holds a history, in the project
// folder of transcript.
func partSession(transcript, path string) string {
	rel, err := filepath.Rel(filepath.Dir(transcript), path)
	if err != nil {
		return ""
	}
	session, _, _ := strings.Cut(rel, string(filepath.Separator))
	return session
}

// partsSize is the bytes of the histories.
func partsSize(parts []string) (int64, error) {
	var n int64
	for _, p := range parts {
		fi, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		n += fi.Size()
	}
	return n, nil
}

// SubagentSize is the bytes of a subagent's history, in all its parts; 0
// in a session that does not hold the first one.
func (Claude) SubagentSize(transcript, id string) (int64, error) {
	parts, err := historyParts(transcript, id)
	if err != nil || len(parts) == 0 || partSession(transcript, parts[0]) != strings.TrimSuffix(filepath.Base(transcript), ".jsonl") {
		return 0, err
	}
	return partsSize(parts)
}

// readHistoryFile reads the history at path; seen holds the message ids
// already counted in its earlier parts.
func readHistoryFile(path string, seen map[string]bool) (history, error) {
	f, err := os.Open(path)
	if err != nil {
		return history{}, err
	}
	defer f.Close()
	return readHistory(f, seen)
}

// history is what a subagent's history tells.
type history struct {
	prompt, result, model, effort string
	first, last                   time.Time
	tokens                        agent.Tokens
}

// add puts a later part of the history after h.
func (h *history) add(later history) {
	if h.prompt == "" {
		h.prompt = later.prompt
	}
	if later.result != "" {
		h.result = later.result
	}
	if later.model != "" {
		h.model, h.effort = later.model, later.effort
	}
	if h.first.IsZero() {
		h.first = later.first
	}
	if !later.last.IsZero() {
		h.last = later.last
	}
	h.tokens = h.tokens.Plus(later.tokens)
}

// historyLine is the part of a history line a record keeps.
type historyLine struct {
	Type       string `json:"type"`
	Effort     loose  `json:"effort"`
	TurnEffort loose  `json:"perTurnEffort"`
	Message    struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *callUsage      `json:"usage"`
	} `json:"message"`
}

// block is one block of a message's content.
type block struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	Name  string `json:"name"`
	Input struct {
		Message string `json:"message"`
		Command string `json:"command"` // Bash's
	} `json:"input"`
}

var (
	assistantMark = []byte(`"type":"assistant"`)
	userMark      = []byte(`"type":"user"`)
	forkMark      = []byte(`"type":"fork-context-ref"`)
	timeMark      = []byte(`"timestamp":"`)
)

// readHistory reads a subagent's history: its prompt (the first user
// message), its result (the message of its SubagentHandback call, else
// its last text), its model and the effort it ran at, its first and last
// times, and its tokens.
// Claude Code writes one model call as several lines with one message id
// and the same usage, so each id counts once; seen holds the ids counted.
// A fork's history starts with the call of its parent that made it, before
// its first user line; the parent's transcript counts that one.
func readHistory(r io.Reader, seen map[string]bool) (history, error) {
	var h history
	lastText, parents := "", false
	err := eachLine(bufio.NewReaderSize(r, 64<<10), func(line []byte) {
		if t, ok := lineTime(line); ok {
			if h.first.IsZero() {
				h.first = t
			}
			h.last = t
		}
		if bytes.Contains(line, forkMark) {
			parents = true
		}
		isAssistant := bytes.Contains(line, assistantMark)
		if !isAssistant && (h.prompt != "" || !bytes.Contains(line, userMark)) {
			return
		}
		var l historyLine
		if json.Unmarshal(line, &l) != nil {
			return
		}
		switch l.Type {
		case "user":
			parents = false
			if h.prompt == "" {
				h.prompt = cut(contentText(l.Message.Content), maxText)
			}
		case "assistant":
			if l.Message.Model != "" && !strings.HasPrefix(l.Message.Model, "<") {
				h.model = l.Message.Model
				if e := cmp.Or(l.TurnEffort, l.Effort); e != "" {
					h.effort = string(e)
				}
			}
			if u := l.Message.Usage; u != nil && !parents && !seen[l.Message.ID] {
				seen[l.Message.ID] = l.Message.ID != ""
				h.tokens = h.tokens.Plus(u.tokens(l.Message.Model))
			}
			var blocks []block
			_ = json.Unmarshal(l.Message.Content, &blocks) // no blocks: nothing to read
			for _, b := range blocks {
				switch {
				case b.Type == "tool_use" && b.Name == "SubagentHandback":
					h.result = cut(b.Input.Message, maxText)
				case b.Type == "text" && strings.TrimSpace(b.Text) != "":
					lastText = b.Text
				}
			}
		}
	})
	if h.result == "" {
		h.result = cut(lastText, maxText)
	}
	return h, err
}

// contentText is a message's text: the content when it is a string, else
// its text blocks.
func contentText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []block
	_ = json.Unmarshal(content, &blocks) // neither: no text
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// lineTime reads a line's timestamp without parsing the line.
func lineTime(line []byte) (time.Time, bool) {
	i := bytes.Index(line, timeMark)
	if i < 0 {
		return time.Time{}, false
	}
	rest := line[i+len(timeMark):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, string(rest[:j]))
	return t, err == nil
}

// eachLine calls fn with each line of r up to maxLine bytes; longer lines
// are skipped whole.
func eachLine(r *bufio.Reader, fn func(line []byte)) error {
	var long []byte
	skipping := false
	for {
		chunk, err := r.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			if !skipping {
				long = append(long, chunk...)
				if len(long) > maxLine {
					long, skipping = nil, true
				}
			}
			continue
		case skipping:
			skipping = false
		case len(long) > 0:
			if len(long)+len(chunk) <= maxLine {
				fn(append(long, chunk...))
			}
			long = long[:0]
		case len(chunk) > 0:
			fn(chunk)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// cut bounds a text to n bytes at a rune, with an ellipsis when it cuts.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
