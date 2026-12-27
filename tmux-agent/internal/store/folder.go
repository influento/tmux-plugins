package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// folder is a folder of JSON records of one kind, each in <id>.json.
type folder[T any] struct {
	dir  string
	kind string // names a record in an error
}

func (f folder[T]) path(id string) (string, error) {
	if !ValidName(id) {
		return "", fmt.Errorf("store: invalid %s name %q", f.kind, id)
	}
	return filepath.Join(f.dir, id+".json"), nil
}

// load reads a record; ok is false when there is none.
func (f folder[T]) load(id string) (rec T, ok bool, err error) {
	var none T
	p, err := f.path(id)
	if err != nil {
		return none, false, err
	}
	ok, err = load(p, &rec)
	if err != nil || !ok {
		return none, false, err
	}
	return rec, true, nil
}

// save writes a record whole.
func (f folder[T]) save(id string, rec T) error {
	p, err := f.path(id)
	if err != nil {
		return err
	}
	return writeJSON(p, rec)
}

// remove deletes a record; ok is false when there was none.
func (f folder[T]) remove(id string) (ok bool, err error) {
	p, err := f.path(id)
	if err != nil {
		return false, err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// list returns the records by id. The error names each record it cannot
// read; the others are there all the same.
func (f folder[T]) list() ([]T, error) {
	files, err := os.ReadDir(f.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []T
	var errs []error
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !ValidName(id) {
			continue
		}
		switch rec, ok, err := f.load(id); {
		case err != nil:
			errs = append(errs, err)
		case ok:
			out = append(out, rec)
		}
	}
	return out, errors.Join(errs...)
}
