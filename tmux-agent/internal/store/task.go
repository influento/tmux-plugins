package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Task is an open task: a unit of work a tool (its source) runs agents
// for, such as workbench's item. Its windows are the panes bound to it
// (the pane option the agent layer sets); the record keeps only what a
// restart needs to put the task back on them. It is deleted at the task's
// end: tmux-agent keeps no history of tasks.
type Task struct {
	Source  string `json:"source"`
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Started int64  `json:"started,omitempty"` // unix seconds
}

// Key is the task's name in a pane's binding: source/id.
func (t Task) Key() string { return t.Source + "/" + t.ID }

// ParseTaskKey splits a binding into its source and id; ok is false for
// one that names no valid task.
func ParseTaskKey(key string) (source, id string, ok bool) {
	source, id, ok = strings.Cut(key, "/")
	return source, id, ok && ValidName(source) && ValidName(id)
}

func (s *Store) taskFolder(source string) (folder[Task], error) {
	if !ValidName(source) {
		return folder[Task]{}, fmt.Errorf("store: invalid task source %q", source)
	}
	return folder[Task]{dir: filepath.Join(s.Dir, "tasks", source), kind: "task"}, nil
}

// LoadTask reads an open task; ok is false when there is none.
func (s *Store) LoadTask(source, id string) (t Task, ok bool, err error) {
	f, err := s.taskFolder(source)
	if err != nil {
		return Task{}, false, err
	}
	return f.load(id)
}

// SaveTask writes a task whole.
func (s *Store) SaveTask(t Task) error {
	f, err := s.taskFolder(t.Source)
	if err != nil {
		return err
	}
	return f.save(t.ID, t)
}

// DeleteTask removes a task; ok is false when there was none.
func (s *Store) DeleteTask(source, id string) (ok bool, err error) {
	f, err := s.taskFolder(source)
	if err != nil {
		return false, err
	}
	return f.remove(id)
}

// Tasks lists the open tasks by source, then id. The error names each
// record or source it cannot read; the others are there all the same.
func (s *Store) Tasks() ([]Task, error) {
	sources, err := os.ReadDir(filepath.Join(s.Dir, "tasks"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Task
	var errs []error
	for _, src := range sources {
		f, err := s.taskFolder(src.Name())
		if err != nil || !src.IsDir() {
			continue // not a source's folder
		}
		tasks, err := f.list()
		out = append(out, tasks...)
		errs = append(errs, err)
	}
	slices.SortFunc(out, func(a, b Task) int { return strings.Compare(a.Key(), b.Key()) })
	return out, errors.Join(errs...)
}
