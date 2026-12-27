package sidebar

import (
	"os"
	"path/filepath"
	"testing"
)

// SetIsFresh overrides the freshness check on s for tests in package sidebar_test.
func SetIsFresh(s *Sidebar, fn func(pid int) bool) {
	s.isFresh = fn
}

func TestIsFreshPane(t *testing.T) {
	t.Parallel()
	// uptime is 100.00 s (10000 ticks at 100 Hz); adoptFreshAge is 2 s (200 ticks).
	for _, tc := range []struct {
		name   string
		stat   string
		uptime string
		want   bool
	}{
		{"fresh", "10 (sh) S 1 10 10 0 10 0 0 0 0 0 0 0 0 0 0 0 0 0 9950 0", "100.00 0.00\n", true},
		{"at boundary", "10 (sh) S 1 10 10 0 10 0 0 0 0 0 0 0 0 0 0 0 0 0 9800 0", "100.00 0.00\n", true},
		{"stale", "10 (sh) S 1 10 10 0 10 0 0 0 0 0 0 0 0 0 0 0 0 0 9799 0", "100.00 0.00\n", false},
		{"negative age", "10 (sh) S 1 10 10 0 10 0 0 0 0 0 0 0 0 0 0 0 0 0 10050 0", "100.00 0.00\n", true},
		{"missing start", "10 (sh) S 1 10 10 0 10", "100.00 0.00\n", false},
		{"no uptime", "10 (sh) S 1 10 10 0 10 0 0 0 0 0 0 0 0 0 0 0 0 0 9950 0", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := filepath.Join(root, "10")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(tc.stat), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.uptime != "" {
				if err := os.WriteFile(filepath.Join(root, "uptime"), []byte(tc.uptime), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := isFreshPane(root, 10); got != tc.want {
				t.Errorf("isFreshPane = %v, want %v", got, tc.want)
			}
		})
	}
}
