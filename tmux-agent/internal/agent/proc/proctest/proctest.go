// Package proctest makes process tables and a tmux client for the tests of
// package proc and of the packages that use it.
package proctest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Server is a tmux server as a box's record names it.
const Server = "/tmp/tmux-1000/default:1234"

// Tmux answers what the box operations ask of a tmux client.
type Tmux struct {
	ListPanesOut string
	DisplayOut   string
	Server       string // what "#{socket_path}:#{pid}" alone gives
}

// Run does nothing.
func (Tmux) Run(context.Context, ...string) (string, error) { return "", nil }

// Option finds every option unset.
func (Tmux) Option(context.Context, string, string, string) (value string, ok bool, err error) {
	return "", false, nil
}

// LoadBuffer does nothing.
func (Tmux) LoadBuffer(context.Context, string, []byte) error { return nil }

// Output gives the fields' text.
func (f Tmux) Output(_ context.Context, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "list-panes" {
		return f.ListPanesOut, nil
	}
	if len(args) > 0 && args[0] == "display-message" {
		if args[len(args)-1] == "#{socket_path}:#{pid}" {
			return f.Server, nil
		}
		return f.DisplayOut, nil
	}
	return "", nil
}

// Table makes a process table and returns its folder, for proc.Root.
// Each process is pid: {ppid, state, comm, argv...}.
func Table(t *testing.T, procs map[int][]string) string {
	t.Helper()
	root := t.TempDir()
	for pid, p := range procs {
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		stat := fmt.Sprintf("%d (%s) %s %s 1 1 0 -1", pid, p[2], p[1], p[0])
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600); err != nil {
			t.Fatal(err)
		}
		cmdline := strings.Join(p[3:], "\x00") + "\x00"
		if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// SetStarts gives the processes of the table in root a start time and the
// table a boot time, so a process's start is btime + ticks/100 seconds.
func SetStarts(t *testing.T, root string, btime int64, ticks map[int]int64) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "stat"), []byte("cpu 0 0 0\nbtime "+strconv.FormatInt(btime, 10)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	for pid, tk := range ticks {
		name := filepath.Join(strconv.Itoa(pid), "stat")
		b, err := dir.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		line := string(b) + strings.Repeat(" 0", 13) + " " + strconv.FormatInt(tk, 10)
		if err := dir.WriteFile(name, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
