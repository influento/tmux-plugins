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

func (s *Store) usagePath(agent, session string) (string, error) {
	p, err := s.path(agent, session)
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSuffix(p, ".json"), "usage.json"), nil
}

// LoadUsage reads a session's tally. ok is false when there is none.
func (s *Store) LoadUsage(agent, session string) (u Usage, ok bool, err error) {
	p, err := s.usagePath(agent, session)
	if err != nil {
		return Usage{}, false, err
	}
	ok, err = load(p, &u)
	if err != nil || !ok {
		return Usage{}, false, err
	}
	return u, true, nil
}

// SaveUsage writes a session's tally whole. The caller holds the lock.
func (s *Store) SaveUsage(u Usage) error {
	p, err := s.usagePath(u.Agent, u.Session)
	if err != nil {
		return err
	}
	u.Updated = time.Now().Unix()
	// Compact: a report reads every tally whole, and indented, each of a
	// tally's contexts takes a line of its own.
	data, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return writeFile(p, data)
}

// AllUsage returns the tally of every session of an agent. A damaged
// tally is left out: the next pass reads its transcript again.
func (s *Store) AllUsage(agent string) ([]Usage, error) {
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
		u   Usage
		ok  bool
		err error
	}
	reads := parallel.Map(dirs, func(d fs.DirEntry) read {
		if !d.IsDir() || !ValidName(d.Name()) {
			return read{}
		}
		u, ok, err := s.LoadUsage(agent, d.Name())
		if IsDamagedJSON(err) {
			return read{}
		}
		return read{u, ok, err}
	})
	var out []Usage
	for _, r := range reads {
		if r.err != nil {
			return nil, r.err
		}
		if r.ok {
			out = append(out, r.u)
		}
	}
	return out, nil
}
