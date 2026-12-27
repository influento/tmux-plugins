package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/parallel"
)

// Subagent is what is kept about one subagent: an agent that a session's
// agent started to work beside it, in the same session and pane.
type Subagent struct {
	Agent       string `json:"agent"`
	Session     string `json:"session_id"` // the session that started it
	ID          string `json:"subagent_id"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	Result      string `json:"result,omitempty"` // its final report
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"` // the effort it ran at
	Depth       int    `json:"depth,omitempty"`  // 1 for one the session's agent started
	Transcript  string `json:"transcript,omitempty"`
	Started     int64  `json:"started,omitempty"`
	Ended       int64  `json:"ended,omitempty"`
	// Outcome is how it ended: done, stopped (by the user) or unknown;
	// empty while it runs.
	Outcome string  `json:"outcome,omitempty"`
	Tokens  *Tokens `json:"tokens,omitempty"`
	// Complete marks a record filled from the agent's files after the
	// subagent ended.
	Complete bool `json:"complete,omitempty"`
	// Size is how many bytes of history the record was filled from. A pass
	// reads a complete record's files again when they have another size.
	Size int64 `json:"size,omitempty"`
	// Version is the reader's version that filled the record; a pass
	// fills a complete record of an older one again.
	Version int   `json:"version,omitempty"`
	Updated int64 `json:"updated,omitempty"`
}

// Tokens are the tokens a subagent's model calls used, by kind.
type Tokens struct {
	Input      int64 `json:"input"`
	CacheWrite int64 `json:"cache_write"`
	CacheRead  int64 `json:"cache_read"`
	Output     int64 `json:"output"`
	// CacheWrite1h are the cache writes that last an hour; the others last
	// five minutes.
	CacheWrite1h int64 `json:"cache_write_1h,omitempty"`
	// Long are the tokens of the calls whose context has a price of its own.
	Long LongTokens `json:"long,omitzero"`
}

// LongTokens are Tokens' kinds without their own Long.
type LongTokens struct {
	Input        int64 `json:"input"`
	CacheWrite   int64 `json:"cache_write"`
	CacheWrite1h int64 `json:"cache_write_1h"`
	CacheRead    int64 `json:"cache_read"`
	Output       int64 `json:"output"`
}

// Context is all the input of one call.
func (t Tokens) Context() int64 { return t.Input + t.CacheWrite + t.CacheRead }

// AsLong counts a call's tokens as Long too.
func (t Tokens) AsLong() Tokens {
	t.Long = LongTokens{Input: t.Input, CacheWrite: t.CacheWrite, CacheWrite1h: t.CacheWrite1h, CacheRead: t.CacheRead, Output: t.Output}
	return t
}

// Total is all the tokens together.
func (t Tokens) Total() int64 { return t.Input + t.CacheWrite + t.CacheRead + t.Output }

func (s *Store) subagentDir(agent, session string) (string, error) {
	p, err := s.path(agent, session)
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSuffix(p, ".json"), "subagents"), nil
}

func (s *Store) subagentPath(agent, session, id string) (string, error) {
	if !ValidName(id) {
		return "", errors.New("store: invalid subagent id " + id)
	}
	dir, err := s.subagentDir(agent, session)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".json"), nil
}

// LoadSubagent reads a subagent's record. ok is false when there is none.
func (s *Store) LoadSubagent(agent, session, id string) (sub Subagent, ok bool, err error) {
	p, err := s.subagentPath(agent, session, id)
	if err != nil {
		return Subagent{}, false, err
	}
	ok, err = load(p, &sub)
	if err != nil || !ok {
		return Subagent{}, false, err
	}
	return sub, true, nil
}

// UpdateSubagent reads a subagent's record, or starts one, applies fn and
// writes it back. The caller holds the lock.
func (s *Store) UpdateSubagent(agent, session, id string, fn func(*Subagent)) error {
	sub, _, err := s.LoadSubagent(agent, session, id)
	if err != nil {
		if _, ok := errors.AsType[*json.SyntaxError](err); !ok {
			return err
		}
		sub = Subagent{} // a damaged record is replaced
	}
	sub.Agent, sub.Session, sub.ID = agent, session, id
	fn(&sub)
	sub.Updated = time.Now().Unix()
	p, err := s.subagentPath(agent, session, id)
	if err != nil {
		return err
	}
	return writeJSON(p, sub)
}

// numbers returns the records of a session's subagents, by id, without
// their texts. A damaged record is left out and logged.
func (s *Store) numbers(agent, session string) ([]Subagent, error) {
	dir, err := s.subagentDir(agent, session)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Subagent
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !ValidName(id) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		var r numbers
		ok, err := load(p, &r)
		if err != nil {
			if isBadJSON(err) {
				s.logf("skip damaged subagent record: %v", err)
				continue
			}
			return nil, err
		}
		if ok {
			out = append(out, r.Subagent)
		}
	}
	return out, nil
}

// unread takes a JSON value and keeps nothing of it.
type unread struct{}

func (*unread) UnmarshalJSON([]byte) error { return nil }

// numbers is a record without its texts: they are most of its bytes.
type numbers struct {
	Subagent
	Prompt unread `json:"prompt"`
	Result unread `json:"result"`
}

// AllSubagents returns every subagent record of an agent, session by
// session, without its Prompt and Result. A damaged record is left out
// and logged.
func (s *Store) AllSubagents(agent string) ([]Subagent, error) {
	if !ValidName(agent) {
		return nil, errors.New("store: invalid agent name " + agent)
	}
	dirs, err := os.ReadDir(filepath.Join(s.Dir, "sessions", agent))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type read struct {
		subs []Subagent
		err  error
	}
	reads := parallel.Map(dirs, func(d fs.DirEntry) read {
		if !d.IsDir() || !ValidName(d.Name()) {
			return read{}
		}
		subs, err := s.numbers(agent, d.Name())
		return read{subs, err}
	})
	var out []Subagent
	for _, r := range reads {
		if r.err != nil {
			return nil, r.err
		}
		out = append(out, r.subs...)
	}
	return out, nil
}

// SubagentSession finds the session whose records hold subagent id. ok is
// false when none does; of several, it is the one that started it first.
func (s *Store) SubagentSession(agent, id string) (session string, ok bool, err error) {
	if !ValidName(agent) || !ValidName(id) {
		return "", false, errors.New("store: invalid name " + agent + " " + id)
	}
	dirs, err := os.ReadDir(filepath.Join(s.Dir, "sessions", agent))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var first int64
	for _, d := range dirs {
		if !d.IsDir() || !ValidName(d.Name()) {
			continue
		}
		n := filepath.Join(s.Dir, "sessions", agent, d.Name(), "subagents", id+".json")
		var sub Subagent
		found, err := load(n, &sub)
		if err != nil || !found {
			continue // a damaged or vanished record names no session
		}
		if !ok || (sub.Started != 0 && (first == 0 || sub.Started < first)) {
			session, first, ok = d.Name(), sub.Started, true
		}
	}
	return session, ok, nil
}
