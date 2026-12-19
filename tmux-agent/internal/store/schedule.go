package store

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Schedule is a prompt that goes to an agent at a set time. Its
// record goes when the agent took the prompt, or when it is removed.
type Schedule struct {
	ID  string `json:"id"`
	Due int64  `json:"due"` // unix seconds
	// Every is how it repeats, "" for a schedule that runs once, and First
	// the time its times count from, unix seconds.
	Every   string `json:"every,omitempty"`
	First   int64  `json:"first,omitempty"`
	Text    string `json:"text"`
	Created int64  `json:"created"` // unix seconds
	// By is the window of the agent that set it; "" for the user.
	By string `json:"by,omitempty"`
	// Agent and Session are the conversation it goes to; the session is
	// followed to the one that replaces it. With no session, a new agent
	// starts for it in the folder Dir.
	Agent   string `json:"agent"`
	Session string `json:"session,omitempty"`
	Dir     string `json:"dir,omitempty"`
	// Before is the last session with a prompt before Session, which an
	// empty chat can still be: that one cannot be resumed.
	Before string `json:"before,omitempty"`
	// Window and TmuxSession are where the agent ran when it was set; for a
	// new agent, the name its window gets ("" for the launcher's choice) and
	// where that opens.
	Window      string `json:"window"`
	TmuxSession string `json:"tmux_session"`
	// Pane is the pane the prompt was given to last, and Given when, unix
	// ms: no receipt came yet.
	Pane  string `json:"pane,omitempty"`
	Given int64  `json:"given,omitempty"`
	// Tries counts the times it did not arrive. Failed says why no look
	// tries again.
	Tries  int    `json:"tries,omitempty"`
	Failed string `json:"failed,omitempty"`
}

func (s *Store) schedulePath(id string) (string, error) {
	if !ValidName(id) {
		return "", errors.New("store: invalid schedule id " + id)
	}
	return filepath.Join(s.Dir, "schedules", id+".json"), nil
}

// LoadSchedule reads a schedule; ok is false when there is none.
func (s *Store) LoadSchedule(id string) (sc Schedule, ok bool, err error) {
	p, err := s.schedulePath(id)
	if err != nil {
		return Schedule{}, false, err
	}
	ok, err = load(p, &sc)
	if err != nil || !ok {
		return Schedule{}, false, err
	}
	return sc, true, nil
}

// SaveSchedule writes a schedule whole.
func (s *Store) SaveSchedule(sc Schedule) error {
	p, err := s.schedulePath(sc.ID)
	if err != nil {
		return err
	}
	return writeJSON(p, sc)
}

// DeleteSchedule removes a schedule; ok is false when there was none.
func (s *Store) DeleteSchedule(id string) (ok bool, err error) {
	p, err := s.schedulePath(id)
	if err != nil {
		return false, err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Schedules lists the schedules, the one due first first. The error names
// each record it cannot read; the others are there all the same.
func (s *Store) Schedules() ([]Schedule, error) {
	files, err := os.ReadDir(filepath.Join(s.Dir, "schedules"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Schedule
	var errs []error
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !ValidName(id) {
			continue
		}
		switch sc, ok, err := s.LoadSchedule(id); {
		case err != nil:
			errs = append(errs, err)
		case ok:
			out = append(out, sc)
		}
	}
	slices.SortFunc(out, func(a, b Schedule) int {
		return cmp.Or(cmp.Compare(a.Due, b.Due), cmp.Compare(a.ID, b.ID))
	})
	return out, errors.Join(errs...)
}
