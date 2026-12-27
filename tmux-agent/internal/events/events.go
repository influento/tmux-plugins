// Package events keeps tmux-agent's timeline of what it saw and did around
// the agent sessions: one JSON line per event in events.jsonl, which moves
// to events.jsonl.old past a size. It holds no prompt or answer text: each
// line names its session, whose transcript the agent keeps.
package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
	"github.com/influento/tmux-plugins/tmux-agent/internal/parallel"
)

// version is the lines' v: a reader of a newer one knows of fields this
// one does not.
const version = 1

// File is the log's name in tmux-agent's state folder.
const File = "events.jsonl"

// Limit is the size past which the log moves to File.old: 2 to 6 weeks of
// 1,000 to 3,000 lines a day.
const Limit = 16 << 20

// The events.
const (
	FlagChanged   = "flag"           // From, To: states; Reason
	SessionStart  = "session.start"  // Transcript; Reason: how it started
	SessionEnd    = "session.end"    // Reason: how it ended
	SendTyped     = "send.typed"     // From, To: windows
	SendHeld      = "send.held"      // From, To: windows; Reason: what holds it
	SendDropped   = "send.dropped"   // From, To: windows; Reason
	SendReceived  = "send.received"  // From: the sender's window
	AgentStarted  = "agent.start"    // From: the owner's window; Task
	AgentClosed   = "agent.close"    // Window: the window closed; no pane
	AgentAdopted  = "agent.adopt"    // To: the new owner's window
	AgentOrphaned = "agent.orphaned" // From: the owner that ended
	TaskBound     = "task.bind"      // Task
	TaskEnded     = "task.end"       // Task
	MoveStep      = "move"           // Step; From, To: sessions; Reason
	Compaction    = "compact"        // Step; Reason
	WarmPing      = "warm"           // Step; Reason
	Renamed       = "rename"         // From, To: names
	BoxLeftover   = "box.leftover"   // Reason: commands left running at session end
	ScheduleAdded = "schedule.add"   // From: the window that set it; To: the agent's; Reason: its id and time
	ScheduleTaken = "schedule.taken" // From, To; Reason: its id
	ScheduleGone  = "schedule.rm"    // From, To; Reason: its id
	ScheduleFail  = "schedule.fail"  // From, To; Reason: its id and why
	LabelChanged  = "label"          // Source; From, To: the label shown before and after ("" for none); Tokens: after
)

// Event is one line of the log.
type Event struct {
	V       int       `json:"v"`
	At      time.Time `json:"at"`
	Kind    string    `json:"event"`
	Pane    string    `json:"pane,omitempty"`
	Window  string    `json:"window,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Session string    `json:"session,omitempty"`
	// By is the part of tmux-agent that saw it: the subcommand (hook,
	// watch, send, run, ...), or sweep.
	By         string `json:"by,omitempty"`
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"`
	Step       string `json:"step,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Transcript string `json:"transcript,omitempty"`
	Task       string `json:"task,omitempty"`
	// Source and Tokens are a label's: its source, and the tokens it has
	// after the change.
	Source string            `json:"source,omitempty"`
	Tokens map[string]string `json:"tokens,omitempty"`
}

// Log is the log in Dir, which moves to .old past Limit bytes.
type Log struct {
	Dir   string
	Limit int64 // zero or less: the package's Limit
}

// Append writes e as a line, its version set. Best effort: a failure here
// never fails the caller.
func (l Log) Append(e Event) {
	if l.Dir == "" {
		return
	}
	e.V = version
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	limit := l.Limit
	if limit <= 0 {
		limit = Limit
	}
	applog.Append(filepath.Join(l.Dir, File), limit, string(b))
}

// Read returns the lines of File.old, then File's, oldest first, each
// with its text as written; a line that is no JSON is skipped.
func (l Log) Read() ([]Line, error) {
	f, lines, err := l.Follow()
	if err != nil {
		return nil, err
	}
	f.Close()
	return lines, nil
}

// Line is a line of the log, read.
type Line struct {
	Event
	Raw string
}

// Follower reads the lines added to the log since it read last: across
// the moves of File to File.old, and from a File made after it started.
type Follower struct {
	dir string
	// cur is File as opened last; nil until it exists. prev is the file
	// cur was before File moved: a writer that opened it before the move
	// still writes its line there.
	cur, prev *tailed
}

// tailed is an open file of the log, read up to its last whole line.
type tailed struct {
	f       *os.File
	partial []byte // the start of a line not yet written whole
}

// Follow opens the log to follow, and returns the lines it holds now, as
// Read does. Lines written later come from Next.
func (l Log) Follow() (*Follower, []Line, error) {
	fl := &Follower{dir: l.Dir}
	cur, err := openTailed(filepath.Join(l.Dir, File))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	old, err := openTailed(filepath.Join(l.Dir, File+".old"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		cur.close()
		return nil, nil, err
	}
	if cur != nil && old != nil && sameFile(cur.f, old.f) {
		// File moved between the two opens: cur is the old one now.
		old.close()
		old = nil
	}
	fl.cur, fl.prev = cur, old
	var out []Line
	for _, t := range []*tailed{old, cur} {
		lines, err := t.read()
		if err != nil {
			fl.Close()
			return nil, nil, err
		}
		out = append(out, lines...)
	}
	return fl, out, nil
}

// Next returns the whole lines written since the last read, oldest
// first. When File moved to File.old and a new one took its place, the
// rest of the old file comes first.
func (fl *Follower) Next() ([]Line, error) {
	var out []Line
	for _, t := range []*tailed{fl.prev, fl.cur} {
		lines, err := t.read()
		if err != nil {
			return out, err
		}
		out = append(out, lines...)
	}
	fi, err := os.Lstat(filepath.Join(fl.dir, File))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil // moved, and not made again yet
	}
	if err != nil {
		return out, err
	}
	if fl.cur != nil {
		if st, err := fl.cur.f.Stat(); err == nil && os.SameFile(st, fi) {
			return out, nil
		}
	}
	next, err := openTailed(filepath.Join(fl.dir, File))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil // moved again since the look above
	}
	if err != nil {
		return out, err
	}
	fl.prev.close()
	fl.prev, fl.cur = fl.cur, next
	// A writer can have added a line to the old file after the read above.
	for _, t := range []*tailed{fl.prev, fl.cur} {
		lines, err := t.read()
		if err != nil {
			return out, err
		}
		out = append(out, lines...)
	}
	return out, nil
}

// Close closes the files the follower holds.
func (fl *Follower) Close() {
	if fl == nil {
		return
	}
	fl.prev.close()
	fl.cur.close()
	fl.prev, fl.cur = nil, nil
}

// openTailed opens path to read from its start; nil with the error when
// it cannot.
func openTailed(path string) (*tailed, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	return &tailed{f: f}, nil
}

func (t *tailed) close() {
	if t != nil {
		_ = t.f.Close() // read only: the close tells nothing
	}
}

// read returns the whole lines written since the last read; a line not
// yet ended waits for the next.
func (t *tailed) read() ([]Line, error) {
	if t == nil {
		return nil, nil
	}
	b, err := io.ReadAll(t.f)
	if err != nil {
		return nil, err
	}
	t.partial = append(t.partial, b...)
	end := bytes.LastIndexByte(t.partial, '\n')
	if end < 0 {
		return nil, nil
	}
	read := parallel.Map(bytes.Split(t.partial[:end], []byte("\n")), func(raw []byte) Line {
		var e Event
		if json.Unmarshal(raw, &e) != nil {
			return Line{}
		}
		return Line{Event: e, Raw: string(raw)}
	})
	// A line that is no JSON has no text.
	out := slices.DeleteFunc(read, func(l Line) bool { return l.Raw == "" })
	// A copy: a slice of partial would keep the whole read, up to Limit, in memory.
	t.partial = bytes.Clone(t.partial[end+1:])
	return out, nil
}

func sameFile(a, b *os.File) bool {
	sa, errA := a.Stat()
	sb, errB := b.Stat()
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

// Filler gives each line of a pane the window of the pane's last line
// that named one, where it names none (a line written after the pane was
// gone, or by a part that knows only the pane), and the session and agent
// of the pane's session, from the last line that named it until its end.
// It keeps what it learned of each pane from one line to the next: give
// it every line, in order, also those a reader leaves out.
type Filler struct {
	panes map[string]known
}

type known struct{ window, agent, session string }

// Fill fills l from the lines before it.
func (f *Filler) Fill(l *Line) {
	if l.Pane == "" {
		return
	}
	if f.panes == nil {
		f.panes = map[string]known{}
	}
	k := f.panes[l.Pane]
	if l.Window == "" {
		l.Window = k.window
	}
	if l.Session == "" && k.session != "" && (l.Agent == "" || l.Agent == k.agent) {
		l.Session, l.Agent = k.session, k.agent
	}
	if l.Window != "" {
		k.window = l.Window
	}
	switch {
	case l.Kind == SessionEnd:
		k.session, k.agent = "", ""
	case l.Session != "":
		k.session, k.agent = l.Session, l.Agent
	}
	f.panes[l.Pane] = k
}
