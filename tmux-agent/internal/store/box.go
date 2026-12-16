package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// BoxMeta keeps what tmux-agent knows about an agent's systemd scope after the
// agent exits and clears its pane options.
type BoxMeta struct {
	Box       string `json:"box"`
	Agent     string `json:"agent,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Window    string `json:"window,omitempty"`
	WindowID  string `json:"window_id,omitempty"`
	ReviveID  string `json:"revive_id,omitempty"`
	Server    string `json:"server,omitempty"`
	Session   string `json:"session,omitempty"`
	Pane      string `json:"pane,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Started   int64  `json:"started,omitempty"`
}

func (s *Store) boxPath(box string) (string, error) {
	if !ValidName(box) {
		return "", fmt.Errorf("store: invalid box name %q", box)
	}
	return filepath.Join(s.Dir, "boxes", box+".json"), nil
}

// SaveBox writes m atomically to <state>/boxes/<box>.json.
func (s *Store) SaveBox(m BoxMeta) error {
	p, err := s.boxPath(m.Box)
	if err != nil {
		return err
	}
	return writeJSON(p, m)
}

// LoadBox reads a box metadata record. ok is false when none exists.
func (s *Store) LoadBox(box string) (BoxMeta, bool, error) {
	p, err := s.boxPath(box)
	if err != nil {
		return BoxMeta{}, false, err
	}
	var m BoxMeta
	ok, err := load(p, &m)
	if err != nil || !ok {
		return BoxMeta{}, false, err
	}
	return m, true, nil
}

// DeleteBox removes a box metadata record if it exists.
func (s *Store) DeleteBox(box string) error {
	p, err := s.boxPath(box)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ListBoxes returns every saved box metadata record.
func (s *Store) ListBoxes() ([]BoxMeta, error) {
	dir := filepath.Join(s.Dir, "boxes")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: list boxes: %w", err)
	}
	var out []BoxMeta
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var m BoxMeta
		ok, err := load(filepath.Join(dir, e.Name()), &m)
		if err != nil || !ok || m.Box == "" {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// PruneBoxes deletes box metadata files whose box is not in live.
func (s *Store) PruneBoxes(live map[string]bool) error {
	dir := filepath.Join(s.Dir, "boxes")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: prune boxes: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || live[name] {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
	return nil
}
