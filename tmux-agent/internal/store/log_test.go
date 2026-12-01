package store

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A row that a crash cut costs only itself: the next one is on a line of
// its own, and the last whole row is the last.
func TestRowsAfterACut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "rows.jsonl")
	if rows, err := ReadRows[int](path); err != nil || rows != nil {
		t.Fatalf("no file: %v, %v", rows, err)
	}
	if err := AppendRows(path, 1, 2); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"cut`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if last, ok, err := lastRow[int](path); err != nil || !ok || last != 2 {
		t.Errorf("last row = %d, %v, %v; want 2", last, ok, err)
	}
	if err := AppendRows(path, 3); err != nil {
		t.Fatal(err)
	}
	if rows, err := ReadRows[int](path); err != nil || !slices.Equal(rows, []int{1, 2, 3}) {
		t.Errorf("rows = %v, %v; want 1 2 3", rows, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v; want 0600", fi, err)
	}
}
