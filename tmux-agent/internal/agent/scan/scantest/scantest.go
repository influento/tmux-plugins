// Package scantest makes agents whose files the tests of package scan, and of
// the packages that use it, read.
package scantest

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// SessionA is the session of the agents' files.
const SessionA = "11111111-2222-4333-8444-555555555555"

// UsageAgent stands in for an adapter whose transcripts hold one call per
// line: "<RFC 3339 time> <model> <output tokens> [<effort>]".
type UsageAgent struct {
	Dir   string
	Reads int
	// OneShot and Interactive are what a read tells.
	OneShot, Interactive bool
	During               func() // runs in each read, as another pass could
}

// Name is fakeagent.
func (*UsageAgent) Name() string { return "fakeagent" }

// Command is fakeagent.
func (*UsageAgent) Command() string { return "fakeagent" }

// Transcripts gives the one transcript of SessionA in Dir.
func (u *UsageAgent) Transcripts(func(string) string) ([]spec.SessionFiles, error) {
	return []spec.SessionFiles{{Session: SessionA, Transcript: filepath.Join(u.Dir, SessionA+".jsonl")}}, nil
}

// ReadUsage reads the calls of the transcript's whole lines after from.
func (u *UsageAgent) ReadUsage(transcript string, from int64, recent []string) (spec.UsageRead, error) {
	u.Reads++
	if u.During != nil {
		u.During()
	}
	f, err := os.Open(transcript)
	if err != nil {
		return spec.UsageRead{}, err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(from, 0); err != nil {
		return spec.UsageRead{}, err
	}
	read := spec.UsageRead{To: from, Cwd: "/proj-a", OneShot: u.OneShot, Interactive: u.Interactive}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadString('\n')
		if err == io.EOF {
			return read, nil // a line still being written waits
		}
		if err != nil {
			return read, err
		}
		read.To += int64(len(line))
		fields := strings.Fields(line)
		at, _ := time.Parse(time.RFC3339, fields[0])
		n, _ := strconv.ParseInt(fields[2], 10, 64)
		c := spec.Call{At: at, Model: fields[1], Tokens: spec.Tokens{Output: n}}
		if len(fields) > 3 {
			c.Effort = fields[3]
		}
		read.Calls = append(read.Calls, c)
	}
}

// Title is always the same, and not a sure one.
func (*UsageAgent) Title(string) (string, bool) { return "fix the build", false }

// SubAgent stands in for an adapter that reads its subagents' files.
type SubAgent struct {
	mu    sync.Mutex
	files map[string]spec.Subagent // by id
	reads []string
}

// Name is fakeagent.
func (*SubAgent) Name() string { return "fakeagent" }

// Command is fakeagent.
func (*SubAgent) Command() string { return "fakeagent" }

// SubagentIDs gives the ids that were Set.
func (f *SubAgent) SubagentIDs(string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for id := range f.files {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

// ReadSubagent gives what was Set for id, and notes the read.
func (f *SubAgent) ReadSubagent(_, id string) (spec.Subagent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, id)
	return f.files[id], nil
}

// SubagentSessions gives SessionA alone.
func (f *SubAgent) SubagentSessions(func(string) string) ([]spec.SessionFiles, error) {
	return []spec.SessionFiles{{Session: SessionA, Transcript: "/proj-a/" + SessionA + ".jsonl"}}, nil
}

// SubagentEnded gives the outcome that was Set for id.
func (f *SubAgent) SubagentEnded(_, id string) spec.Outcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[id].Outcome
}

// SubagentSize gives the size that was Set for id.
func (f *SubAgent) SubagentSize(_, id string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[id].Size, nil
}

// Set makes s what the files tell of subagent id.
func (f *SubAgent) Set(id string, s spec.Subagent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string]spec.Subagent{}
	}
	f.files[id] = s
}

// TakeReads gives the ids of the subagents read since the last call.
func (f *SubAgent) TakeReads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := f.reads
	f.reads = nil
	return ids
}

// WriteLines writes lines to the file at path, or adds them to it.
func WriteLines(t *testing.T, path string, appendTo bool, lines ...string) {
	t.Helper()
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendTo {
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}
