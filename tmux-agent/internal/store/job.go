package store

import (
	"cmp"
	"path/filepath"
	"slices"
)

// ManagedJob is a background job owned by tmux-agent (run or watch) that
// delivers its completion or events to its target pane. It is deleted when
// the job ends or is cancelled.
type ManagedJob struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"` // "shell" or "watch"
	Pane       string   `json:"pane"`
	Name       string   `json:"name,omitempty"`
	Command    []string `json:"command,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	PID        int      `json:"pid,omitempty"`
	StartTicks string   `json:"start_ticks,omitempty"` // /proc/<pid>/stat field 22
	Started    int64    `json:"started,omitempty"`     // unix seconds
}

func (s *Store) jobFolder() folder[ManagedJob] {
	return folder[ManagedJob]{dir: filepath.Join(s.Dir, "jobs"), kind: "job"}
}

// LoadJob reads a managed job; ok is false when there is none.
func (s *Store) LoadJob(id string) (j ManagedJob, ok bool, err error) {
	return s.jobFolder().load(id)
}

// SaveJob writes a managed job whole.
func (s *Store) SaveJob(j ManagedJob) error {
	return s.jobFolder().save(j.ID, j)
}

// DeleteJob removes a managed job; ok is false when there was none.
func (s *Store) DeleteJob(id string) (ok bool, err error) {
	return s.jobFolder().remove(id)
}

// Jobs lists the managed jobs by start time, then id. The error
// names each record it cannot read; the others are there all the same.
func (s *Store) Jobs() ([]ManagedJob, error) {
	out, err := s.jobFolder().list()
	slices.SortFunc(out, func(a, b ManagedJob) int {
		return cmp.Or(cmp.Compare(a.Started, b.Started), cmp.Compare(a.ID, b.ID))
	})
	return out, err
}
