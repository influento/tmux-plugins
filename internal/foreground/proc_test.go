package foreground

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReadStat(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "42")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stat := "42 (a (b) c) T 7 42 42 34816 99 0 0 0 0 0 0 0 0 0 0 0 0 0 12345 0"
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStat(root, 42)
	if err != nil {
		t.Fatal(err)
	}
	if st.PID != 42 || st.PPID != 7 || st.TPGID != 99 || st.State != 'T' || st.Comm != "a (b) c" || st.Start != "12345" {
		t.Errorf("ReadStat = %+v", st)
	}
	if _, err := ReadStat(root, 999); err == nil {
		t.Error("ReadStat of missing pid succeeded")
	}
}

func TestChildPIDsAndHasChildren(t *testing.T) {
	t.Parallel()
	t.Run("task children", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		t1 := filepath.Join(root, "10", "task", "10")
		t2 := filepath.Join(root, "10", "task", "11")
		if err := os.MkdirAll(t1, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(t2, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(t1, "children"), []byte("20 21"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(t2, "children"), []byte("21 22"), 0o600); err != nil {
			t.Fatal(err)
		}
		kids, ok := ChildPIDs(root, 10)
		if !ok || !slices.Equal(kids, []int{20, 21, 22}) {
			t.Errorf("ChildPIDs = (%v, %v), want ([20 21 22], true)", kids, ok)
		}
		if !HasChildren(root, 10) {
			t.Error("HasChildren = false, want true")
		}
		if err := os.WriteFile(filepath.Join(t1, "children"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(t2, "children"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if HasChildren(root, 10) {
			t.Error("HasChildren = true for empty children files, want false")
		}
	})

	t.Run("fallback scan", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		for pid, stat := range map[string]string{
			"10": "10 (sh) S 1 10 10 0 10",
			"20": "20 (sleep) T 10 20 10 0 10",
		} {
			dir := filepath.Join(root, pid)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, ok := ChildPIDs(root, 10); ok {
			t.Error("ChildPIDs ok = true without task dir, want false")
		}
		if !HasChildren(root, 10) {
			t.Error("HasChildren fallback = false, want true")
		}
		if HasChildren(root, 20) {
			t.Error("HasChildren fallback = true for leaf, want false")
		}
	})
}
