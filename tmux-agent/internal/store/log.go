package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// The logs that analytics read: what no transcript of an agent's holds. One
// JSON line each, never trimmed.
const (
	usageLog   = "usage.jsonl"
	handoffLog = "handoffs.jsonl"
	markLog    = "marks.jsonl"
)

// Reading is what an agent told of how much of its account's limits is
// used.
type Reading struct {
	At    time.Time `json:"at"`
	Agent string    `json:"agent"`
	// Group names the limits of an agent with more than one set (agy's
	// Gemini models, and its Claude and GPT models); "" for one set.
	Group    string `json:"group,omitempty"`
	Session  string `json:"session"`
	FiveHour *Limit `json:"five_hour,omitempty"`
	SevenDay *Limit `json:"seven_day,omitempty"`
}

// Limit is how much of a limit is used, and when it resets.
type Limit struct {
	Used   float64    `json:"used_percent"`
	Resets *time.Time `json:"resets_at,omitempty"`
}

// tells reports whether l tells what o does not; nil tells nothing.
func (l *Limit) tells(o *Limit) bool { return l != nil && (o == nil || !l.equal(o)) }

func (l *Limit) equal(o *Limit) bool {
	if l.Resets == nil || o.Resets == nil {
		return l.Used == o.Used && l.Resets == o.Resets
	}
	return l.Used == o.Used && l.Resets.Equal(*o.Resets)
}

// AddReading appends r to the usage log, unless the last line of its agent
// and group tells all it tells. The caller holds the lock.
func (s *Store) AddReading(r Reading) error {
	p := filepath.Join(s.Dir, usageLog)
	last, ok, err := lastRowOf(p, func(o Reading) bool { return o.Agent == r.Agent && o.Group == r.Group })
	if err != nil {
		return err
	}
	if ok && !r.FiveHour.tells(last.FiveHour) && !r.SevenDay.tells(last.SevenDay) {
		return nil
	}
	// No sync: every hook waits for the lock, and the agent tells a lost
	// reading again.
	f, err := appendRows(p, r)
	if err != nil {
		return err
	}
	return f.Close()
}

// Readings reads the usage log, the oldest line first.
func (s *Store) Readings() ([]Reading, error) {
	return ReadRows[Reading](filepath.Join(s.Dir, usageLog))
}

// Handoff is a line about auto-handoff: what came of a move or a skip, or
// what came after a move made.
type Handoff struct {
	At   time.Time   `json:"at"`
	What HandoffWhat `json:"what"`
	// Agent and Pane are where it happened.
	Agent string `json:"agent,omitempty"`
	Pane  string `json:"pane"`
	// Old and New are the sessions; New is empty when none was made yet.
	Old     string `json:"old"`
	New     string `json:"new,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	// Before and After are the context in tokens, when the move (or the
	// skip) began and after the first turn of the new session.
	Before int64  `json:"context_before,omitempty"`
	After  int64  `json:"context_after,omitempty"`
	From   string `json:"from,omitempty"` // who sent the first prompt
	Why    string `json:"why,omitempty"`  // of a stop, a lost switch or a skip
}

// HandoffWhat is what a line of the handoff log is about.
type HandoffWhat string

// What a line of the handoff log is about.
const (
	HandoffMoved   HandoffWhat = "moved"
	HandoffStopped HandoffWhat = "stopped"
	HandoffLost    HandoffWhat = "lost" // a switch not seen; moved comes after it when it was late
	HandoffUndone  HandoffWhat = "undone"
	HandoffSkipped HandoffWhat = "skipped"
	HandoffPrompt  HandoffWhat = "prompt" // the new session's first
	HandoffTurn    HandoffWhat = "turn"   // the end of that prompt's turn
)

// What starts a move: the cache is about to go cold, or the context is
// full.
const (
	TriggerIdle = "idle"
	TriggerFull = "full"
)

// AddHandoff appends h to the handoff log.
func (s *Store) AddHandoff(h Handoff) error {
	return AppendRows(filepath.Join(s.Dir, handoffLog), h)
}

// Handoffs reads the handoff log, the oldest line first.
func (s *Store) Handoffs() ([]Handoff, error) {
	return ReadRows[Handoff](filepath.Join(s.Dir, handoffLog))
}

// Mark is the user's note that something changed at a time.
type Mark struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// AddMark appends m to the marks.
func (s *Store) AddMark(m Mark) error {
	return AppendRows(filepath.Join(s.Dir, markLog), m)
}

// Marks are the marks, in the order they were made.
func (s *Store) Marks() ([]Mark, error) {
	return ReadRows[Mark](filepath.Join(s.Dir, markLog))
}

// AppendRows appends rows, a JSON line each, to the file at path, on disk
// before it returns. Folders are made 0700, the file 0600. No rows touch
// nothing.
func AppendRows[T any](path string, rows ...T) error {
	if len(rows) == 0 {
		return nil
	}
	f, err := appendRows(path, rows...)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// appendRows is AppendRows without the sync. The caller closes the file.
func appendRows[T any](path string, rows ...T) (_ *os.File, err error) {
	lines, err := EncodeRows(rows)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.Close())
		}
	}()
	cut, err := endsMidLine(f)
	if err != nil {
		return nil, err
	}
	if cut {
		lines = append([]byte{'\n'}, lines...)
	}
	if _, err := f.Write(lines); err != nil { // one write: rows of processes never mix
		return nil, err
	}
	return f, nil
}

// endsMidLine reports whether f ends in a line that a crash cut.
func endsMidLine(f *os.File) (bool, error) {
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return false, err
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], fi.Size()-1); err != nil {
		return false, err
	}
	return last[0] != '\n', nil
}

// EncodeRows are rows as AppendRows writes them.
func EncodeRows[T any](rows []T) ([]byte, error) {
	var lines []byte
	for _, r := range rows {
		b, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		lines = append(append(lines, b...), '\n')
	}
	return lines, nil
}

// ReadRows are the rows of the file at path, none when it is not there. A
// line that is no row, as one a crash cut, is left out.
func ReadRows[T any](path string) ([]T, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeRows[T](data), nil
}

func decodeRows[T any](data []byte) []T {
	var rows []T
	for line := range bytes.Lines(data) {
		var r T
		if json.Unmarshal(line, &r) == nil {
			rows = append(rows, r)
		}
	}
	return rows
}

// rowsTail is how much of a file's end lastRowOf reads first: many rows.
const rowsTail = 16 << 10

// lastRowOf is the last row of the file at path that match keeps; ok is
// false without one. It reads the file's end, then twice as much each time
// until it finds one or has read all.
func lastRowOf[T any](path string, match func(T) bool) (row T, ok bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	defer func() { _ = f.Close() }() // read only
	fi, err := f.Stat()
	if err != nil {
		return row, false, err
	}
	for tail := int64(rowsTail); ; tail *= 2 {
		data, err := io.ReadAll(io.NewSectionReader(f, max(0, fi.Size()-tail), tail))
		if err != nil {
			return row, false, err
		}
		rows := decodeRows[T](data)
		for _, r := range slices.Backward(rows) {
			if match(r) {
				return r, true, nil
			}
		}
		if tail >= fi.Size() {
			return row, false, nil
		}
	}
}
