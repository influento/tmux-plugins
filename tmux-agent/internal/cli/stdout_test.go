package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
)

// A hook or status line whose stdout is not the process's own leaves the
// process's fd 1 alone and no copy of it open. Serial: fd 1 is the whole
// process's.
func TestFromAgentLeavesProcessStdout(t *testing.T) {
	for _, cmd := range []string{"hook", "statusline"} {
		t.Run(cmd, func(t *testing.T) {
			// A file of the test's own: go test's stdout can be /dev/null.
			f, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			own, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			saved, err := syscall.Dup(1)
			if err != nil {
				t.Fatal(err)
			}
			syscall.CloseOnExec(saved)
			defer func() { _ = syscall.Close(saved) }()
			if err := syscall.Dup3(int(f.Fd()), 1, 0); err != nil {
				t.Fatal(err)
			}

			out, code := run(t, cmd)
			after, statErr := os.Stat("/proc/self/fd/1")
			open := openOn(t, own)
			// Back before any report: the test's own output goes to fd 1.
			if err := syscall.Dup3(saved, 1, 0); err != nil {
				t.Fatal(err)
			}

			if out != "" || code != 0 {
				t.Errorf("stdout %q, exit %d; want none and 0", out, code)
			}
			if statErr != nil || !os.SameFile(own, after) {
				t.Errorf("fd 1 is another file after the run (%v)", statErr)
			}
			if want := []string{"1", strconv.Itoa(int(f.Fd()))}; !slices.Equal(open, want) {
				t.Errorf("descriptors open on stdout's file: %v, want %v", open, want)
			}
		})
	}
}

// openOn gives the process's descriptors that are open on file.
func openOn(t *testing.T, file os.FileInfo) []string {
	t.Helper()
	fds, err := filepath.Glob("/proc/self/fd/*")
	if err != nil {
		t.Fatal(err)
	}
	var open []string
	for _, fd := range fds {
		// The glob's own descriptor is gone by now.
		if fi, err := os.Stat(fd); err == nil && os.SameFile(file, fi) {
			open = append(open, filepath.Base(fd))
		}
	}
	return open
}
