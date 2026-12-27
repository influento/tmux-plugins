package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/parallel"
)

// recentIDs is how many step indices a read hands to the next.
const recentIDs = 64

// inWarmTurn, among the ids a read hands to the next, says that the read
// ended in a warm ping's turn: its call can come in the next read.
const inWarmTurn = "warm"

// configDir is agy's state folder: $ANTIGRAVITY_CLI_DIR, else ~/.gemini/antigravity-cli.
func configDir(getenv func(string) string) string {
	if d := getenv("ANTIGRAVITY_CLI_DIR"); filepath.IsAbs(d) {
		return d
	}
	return filepath.Join(getenv("HOME"), ".gemini", "antigravity-cli")
}

// brainDir unpacks <brain>/<session>/.system_generated/logs/<file> into its
// brain directory and session ID, returning ("", "") for any other layout.
func brainDir(transcript string) (brain, session string) {
	if transcript == "" {
		return "", ""
	}
	logs := filepath.Dir(filepath.Clean(transcript))
	if filepath.Base(logs) != "logs" {
		return "", ""
	}
	sysgen := filepath.Dir(logs)
	if filepath.Base(sysgen) != ".system_generated" {
		return "", ""
	}
	sessionDir := filepath.Dir(sysgen)
	session = filepath.Base(sessionDir)
	if session == "." || session == ".." || session == "/" {
		return "", ""
	}
	return filepath.Dir(sessionDir), session
}

// Transcripts lists every top-level conversation's transcript in agy's brain
// folder, skipping child subagent conversations (whose usage is counted via
// SubagentReader so tokens does not double-count them).
func (Agy) Transcripts(getenv func(string) string) ([]agent.SessionFiles, error) {
	pattern := filepath.Join(configDir(getenv), "brain", "*", ".system_generated", "logs", "transcript.jsonl")
	names, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	files := parallel.Map(names, func(n string) agent.SessionFiles {
		_, session := brainDir(n)
		if session == "" || isSubagentTranscript(n) {
			return agent.SessionFiles{}
		}
		return agent.SessionFiles{Session: session, Transcript: n}
	})
	out := slices.DeleteFunc(files, func(f agent.SessionFiles) bool { return f.Session == "" })
	return out, nil
}

// UsageVersion is two past agent.UsageVersion: a tally of that version has
// no folder and no title, one of the next no idle returns and no gap
// returns, which a read again gives.
func (Agy) UsageVersion() int { return agent.UsageVersion + 2 }

// CacheLifeUnknown marks agy's cache as one whose lifetime the gap returns
// measure.
func (Agy) CacheLifeUnknown() {}

type plannerLine struct {
	StepIndex       *int              `json:"step_index"`
	Type            string            `json:"type"`
	CreatedAt       string            `json:"created_at"`
	Model           string            `json:"model"`
	InputTokens     int64             `json:"input_tokens"`
	CacheReadTokens int64             `json:"cache_read_tokens"`
	OutputTokens    int64             `json:"output_tokens"`
	ToolCalls       []json.RawMessage `json:"tool_calls"`
}

var plannerMark = []byte(`"PLANNER_RESPONSE"`)

// ReadUsage reads model calls (PLANNER_RESPONSE lines) from byte offset from
// up to the transcript's last whole line. Each call counts once by step_index;
// a call from the warm ping's USER_INPUT up to its answer (a call with no
// tool calls) is Warm: a turn agy starts by itself has no USER_INPUT.
func (Agy) ReadUsage(transcript string, from int64, recent []string) (agent.UsageRead, error) {
	read := agent.UsageRead{To: from, Recent: recent}
	f, err := os.Open(transcript)
	if err != nil {
		return read, err
	}
	defer func() { _ = f.Close() }()
	end, err := lastLineEnd(f, from)
	if err != nil || end <= from {
		return read, err
	}
	seen := make(map[string]bool, len(recent))
	for _, id := range recent {
		seen[id] = true
	}
	warm := slices.Contains(recent, inWarmTurn)
	ids := slices.DeleteFunc(slices.Clone(recent), func(id string) bool { return id == inWarmTurn })
	r := bufio.NewReaderSize(io.NewSectionReader(f, from, end-from), 64<<10)
	err = agent.EachLine(r, func(line []byte) {
		if bytes.Contains(line, userInputMark) {
			var u struct {
				Type    string `json:"type"`
				Source  string `json:"source"`
				Content string `json:"content"`
			}
			if json.Unmarshal(line, &u) == nil && u.Type == "USER_INPUT" && u.Source == "USER_EXPLICIT" {
				warm = isWarm(u.Content)
			}
			return
		}
		if !bytes.Contains(line, plannerMark) {
			return
		}
		var l plannerLine
		if json.Unmarshal(line, &l) != nil || l.Type != "PLANNER_RESPONSE" {
			return
		}
		inPing := warm
		if warm && len(l.ToolCalls) == 0 {
			warm = false // the ping's answer ends its turn
		}
		if l.Model == "" {
			return
		}
		if l.InputTokens == 0 && l.CacheReadTokens == 0 && l.OutputTokens == 0 {
			return
		}
		if l.StepIndex != nil {
			id := stepKey(*l.StepIndex, l.CreatedAt)
			if seen[id] {
				return
			}
			seen[id] = true
			ids = append(ids, id)
		}
		at, err := time.Parse(time.RFC3339Nano, l.CreatedAt)
		if err != nil {
			return
		}
		model, effort := splitModelEffort(l.Model)
		tok := agent.Tokens{
			Input:     l.InputTokens,
			CacheRead: l.CacheReadTokens,
			Output:    l.OutputTokens,
		}
		if longContext(model, tok.Context()) {
			tok = tok.AsLong()
		}
		read.Calls = append(read.Calls, agent.Call{
			At:     at,
			Model:  model,
			Effort: effort,
			Tokens: tok,
			Warm:   inPing,
		})
	})
	if err != nil {
		return agent.UsageRead{To: from, Recent: recent}, err
	}
	if len(ids) > recentIDs {
		ids = ids[len(ids)-recentIDs:]
	}
	if warm {
		ids = append(ids, inWarmTurn)
	}
	read.To, read.Recent = end, ids
	return read, nil
}

// stepKey identifies a PLANNER_RESPONSE line: after /rewind agy appends the
// next turn reusing the rewound turn's step_index with a new created_at.
func stepKey(stepIndex int, createdAt string) string {
	return strconv.Itoa(stepIndex) + ":" + createdAt
}

// lastLineEnd finds the offset just past the file's last newline at or after
// from; from when there is none.
func lastLineEnd(f *os.File, from int64) (int64, error) {
	fi, err := f.Stat()
	if err != nil {
		return from, err
	}
	const block = 64 << 10
	buf := make([]byte, block)
	for end := fi.Size(); end > from; {
		start := max(end-block, from)
		n, err := f.ReadAt(buf[:end-start], start)
		if err != nil && !errors.Is(err, io.EOF) {
			return from, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return from, nil
}

// tailLines are the whole lines in the last contextTail bytes of a transcript;
// none when it cannot be read.
func tailLines(transcript string) [][]byte {
	if transcript == "" {
		return nil
	}
	f, err := os.Open(transcript)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	return readTailLines(f, st.Size(), contextTail)
}

func readTailLines(r io.ReaderAt, size, n int64) [][]byte {
	off := max(0, size-n)
	buf := make([]byte, size-off)
	got, err := r.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	buf = buf[:got]
	if off > 0 {
		_, buf, _ = bytes.Cut(buf, []byte("\n"))
	}
	return bytes.Split(buf, []byte("\n"))
}
