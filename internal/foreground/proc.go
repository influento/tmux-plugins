package foreground

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ClockTicks is USER_HZ, the unit of /proc/<pid>/stat starttime on Linux.
const ClockTicks = 100

// Stat holds fields parsed from /proc/<pid>/stat.
type Stat struct {
	PID   int
	PPID  int
	TPGID int
	State byte // R, S, T (stopped), Z (zombie) and so on
	Comm  string
	Start string // starttime in clock ticks after boot; "" if absent
}

// ReadStat reads /proc/<pid>/stat from root.
func ReadStat(root string, pid int) (Stat, error) {
	stat, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat"))
	if err != nil {
		return Stat{}, err
	}
	// The name sits in parentheses and may hold spaces and parentheses
	// itself; the fields after the last ")" are plain:
	// state ppid pgrp session tty_nr tpgid ... starttime (index 19).
	open, end := bytes.IndexByte(stat, '('), bytes.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return Stat{}, fmt.Errorf("process %d: malformed stat", pid)
	}
	rest := strings.Fields(string(stat[end+1:]))
	if len(rest) < 2 {
		return Stat{}, fmt.Errorf("process %d: malformed stat", pid)
	}
	ppid, err := strconv.Atoi(rest[1])
	if err != nil {
		return Stat{}, fmt.Errorf("process %d: parent: %w", pid, err)
	}
	s := Stat{
		PID:   pid,
		PPID:  ppid,
		State: rest[0][0],
		Comm:  string(stat[open+1 : end]),
	}
	if len(rest) >= 6 {
		if tpgid, err := strconv.Atoi(rest[5]); err == nil {
			s.TPGID = tpgid
		}
	}
	if len(rest) > 19 {
		s.Start = rest[19]
	}
	return s, nil
}

// ChildPIDs reads pid's direct child PIDs from /proc/<pid>/task/*/children
// under root. ok is false when task/*/children cannot be read, so a caller
// can fall back to scanning root.
func ChildPIDs(root string, pid int) ([]int, bool) {
	taskDir := filepath.Join(root, strconv.Itoa(pid), "task")
	tasks, err := os.ReadDir(taskDir)
	if err != nil || len(tasks) == 0 {
		return nil, false
	}
	var (
		out     []int
		seen    map[int]bool
		readAny bool
	)
	for _, t := range tasks {
		data, err := os.ReadFile(filepath.Join(taskDir, t.Name(), "children"))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, false
		}
		readAny = true
		for _, field := range strings.Fields(string(data)) {
			cpid, err := strconv.Atoi(field)
			if err != nil {
				continue
			}
			if seen == nil {
				seen = make(map[int]bool)
			}
			if seen[cpid] {
				continue
			}
			seen[cpid] = true
			out = append(out, cpid)
		}
	}
	if !readAny {
		return nil, false
	}
	return out, true
}

// HasChildren reports whether pid has any direct child process under root.
// It reads /proc/<pid>/task/*/children, falling back to scanning root for ppid.
func HasChildren(root string, pid int) bool {
	if kids, ok := ChildPIDs(root, pid); ok {
		return len(kids) > 0
	}
	des, err := os.ReadDir(root)
	if err != nil {
		return true
	}
	for _, de := range des {
		if !de.IsDir() {
			continue
		}
		cpid, err := strconv.Atoi(de.Name())
		if err != nil {
			continue
		}
		if st, err := ReadStat(root, cpid); err == nil && st.PPID == pid {
			return true
		}
	}
	return false
}
