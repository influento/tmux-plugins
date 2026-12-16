package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ManagedJob is a background job owned by tmux-agent (run or watch) that
// delivers its completion or events to its target pane. It is deleted when
// the job ends or is cancelled.
type ManagedJob struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"` // "shell" or "watch"
	Pane    string   `json:"pane"`
	Name    string   `json:"name,omitempty"`
	Command []string `json:"command,omitempty"`
	Cwd     string   `json:"cwd,omitempty"`
	PID     int      `json:"pid,omitempty"`
	Started int64    `json:"started,omitempty"` // unix seconds
}

func (s *Store) jobPath(id string) (string, error) {
	if !ValidName(id) {
		return "", errors.New("store: invalid job id " + id)
	}
	return filepath.Join(s.Dir, "jobs", id+".json"), nil
}

// LoadJob reads a managed job; ok is false when there is none.
func (s *Store) LoadJob(id string) (j ManagedJob, ok bool, err error) {
	p, err := s.jobPath(id)
	if err != nil {
		return ManagedJob{}, false, err
	}
	ok, err = load(p, &j)
	if err != nil || !ok {
		return ManagedJob{}, false, err
	}
	return j, true, nil
}

// SaveJob writes a managed job whole.
func (s *Store) SaveJob(j ManagedJob) error {
	p, err := s.jobPath(j.ID)
	if err != nil {
		return err
	}
	return writeJSON(p, j)
}

// DeleteJob removes a managed job; ok is false when there was none.
func (s *Store) DeleteJob(id string) (ok bool, err error) {
	p, err := s.jobPath(id)
	if err != nil {
		return false, err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Jobs lists the managed jobs by start time, then id. A record it cannot
// read is left out.
func (s *Store) Jobs() ([]ManagedJob, error) {
	root := filepath.Join(s.Dir, "jobs")
	files, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []ManagedJob
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !ValidName(id) {
			continue
		}
		j, ok, err := s.LoadJob(id)
		if err == nil && ok {
			out = append(out, j)
		}
	}
	slices.SortFunc(out, func(a, b ManagedJob) int {
		if a.Started != b.Started {
			if a.Started < b.Started {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}
