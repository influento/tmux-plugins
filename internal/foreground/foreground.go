// Package foreground reads from the process table what runs in the
// foreground of a terminal: a shell at its prompt, or a program.
package foreground

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Of returns the leader of the process group in the foreground of the
// terminal that pid controls, and its command line, from the process table
// at root (/proc). leader is 0 when the terminal has no foreground group.
func Of(root string, pid int) (leader int, argv []string, err error) {
	b, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, nil, err
	}
	// The command name, in parentheses, may hold spaces; the fields after
	// it are: state ppid pgrp session tty_nr tpgid ...
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, nil, fmt.Errorf("stat of %d: no command name", pid)
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 6 {
		return 0, nil, fmt.Errorf("stat of %d: %d fields", pid, len(f))
	}
	tpgid, err := strconv.Atoi(f[5])
	if err != nil || tpgid <= 0 {
		return 0, nil, nil
	}
	argv, err = cmdline(root, tpgid)
	if err != nil {
		return 0, nil, err
	}
	return tpgid, argv, nil
}

// cmdline is a process's arguments, exactly as it was started.
func cmdline(root string, pid int) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return nil, err
	}
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return nil, nil
	}
	return strings.Split(string(b), "\x00"), nil
}

// Name is the program name in argv[0]: no folder, and no "-" that
// marks a login shell.
func Name(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return strings.TrimPrefix(filepath.Base(argv[0]), "-")
}

// shells are the shells a user types into.
var shells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true,
	"ksh": true, "mksh": true, "yash": true, "tcsh": true, "csh": true,
}

// IsShell reports whether an interactive shell is in the foreground of the
// pane whose process is pid. shell is the default-shell, which counts
// whatever its name. A shell running a -c command does not count: that is
// tmux starting the pane's command, not the shell a user types into.
func IsShell(root string, pid int, shell string) bool {
	leader, argv, err := Of(root, pid)
	if err != nil || leader == 0 || len(argv) == 0 || slices.Contains(argv[1:], "-c") {
		return false
	}
	name := Name(argv)
	return shells[name] || name == filepath.Base(shell)
}
