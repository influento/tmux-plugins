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

func (s *Store) boxFolder() folder[BoxMeta] {
	return folder[BoxMeta]{dir: filepath.Join(s.Dir, "boxes"), kind: "box"}
}

// LoadBox reads a box metadata record; ok is false when there is none.
func (s *Store) LoadBox(id string) (m BoxMeta, ok bool, err error) {
	return s.boxFolder().load(id)
}

// SaveBox writes a box metadata record whole.
func (s *Store) SaveBox(m BoxMeta) error {
	return s.boxFolder().save(m.Box, m)
}

// DeleteBox removes a box metadata record; ok is false when there was none.
func (s *Store) DeleteBox(id string) (ok bool, err error) {
	return s.boxFolder().remove(id)
}

// ListBoxes returns every saved box metadata record. The error
// names each record it cannot read; the others are there all the same.
func (s *Store) ListBoxes() ([]BoxMeta, error) {
	return s.boxFolder().list()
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
