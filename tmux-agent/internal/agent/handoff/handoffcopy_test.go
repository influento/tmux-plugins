package handoff

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A file that gives more bytes than its Stat told, as one that grows while
// it is copied does, is not copied. The kernel tells 0 bytes for a /proc
// file, whatever a read of it gives.
func TestCopyRegularLongerThanStat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, src string
		room      int64
	}{
		{"over the room", "/proc/self/status", 16},
		{"over the file limit", "/proc/kallsyms", copyTotalMax},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			limit := min(copyFileMax, tt.room)
			if st, err := os.Stat(tt.src); err != nil || st.Size() > limit {
				t.Skipf("%s: no file whose Stat fits: %v", tt.src, err)
			}
			if n := readUpTo(t, tt.src, limit+1); n <= limit {
				t.Skipf("%s gives %d bytes, within %d", tt.src, n, limit)
			}
			dst := filepath.Join(t.TempDir(), "copy")
			if n, err := copyRegular(tt.src, dst, tt.room); err == nil {
				t.Errorf("copied %d bytes, over the limit of %d", n, limit)
			}
			if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a copy was left: Lstat: %v", err)
			}
		})
	}
}

// readUpTo is how many of the file's first limit bytes a read gives.
func readUpTo(t *testing.T, path string, limit int64) int64 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }() // read only
	n, err := io.Copy(io.Discard, io.LimitReader(f, limit))
	if err != nil {
		t.Fatal(err)
	}
	return n
}
