// Package agentbox puts an agent in a box of its own: a systemd scope under
// the user's agents slice, which holds every process the agent starts. It
// is the contract between tmux-agent, which makes the boxes, and jobgate,
// which reads them and caps them for a measurement.
package agentbox

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Slice is the systemd slice the boxes are in.
const Slice = "agents.slice"

// appSlice is the systemd slice of the user's own programs.
const appSlice = "app.slice"

// CgroupRoot is where the cgroup v2 tree is mounted.
const CgroupRoot = "/sys/fs/cgroup"

// prefix starts every box's unit name.
const prefix = "agent-"

// cpuWeight is each box's share of the CPU beside the others: systemd's
// default. Asking for it turns the CPU controller on for the boxes, which
// a cap needs.
const cpuWeight = "100"

// movePoll is how often Create looks whether systemd moved the process.
const movePoll = 10 * time.Millisecond

// killGrace is how long Kill waits after SIGTERM before writing cgroup.kill.
const killGrace = 500 * time.Millisecond

// killPoll is how often Kill checks whether the box emptied after SIGTERM.
const killPoll = 25 * time.Millisecond

// Name is the box of the process pid.
func Name(pid int) string { return prefix + strconv.Itoa(pid) + ".scope" }

// Valid reports whether name is a box unit name (agent-<pid>.scope).
func Valid(name string) bool {
	_, ok := BoxPID(name)
	return ok
}

// BoxPID returns the launcher pid from a box unit name (agent-<pid>.scope).
func BoxPID(name string) (int, bool) {
	mid, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return 0, false
	}
	mid, ok = strings.CutSuffix(mid, ".scope")
	if !ok || mid == "" {
		return 0, false
	}
	pid, err := strconv.Atoi(mid)
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// Create makes the box Name(pid) and moves pid into it, through systemd's
// D-Bus interface: systemd-run starts a process of its own, and cannot move
// a running one. It returns once the process is in the box, or ctx ends,
// with the cgroup the process left, for Leave. proc is the proc folder
// (/proc).
func Create(ctx context.Context, proc string, pid int) (name, from string, err error) {
	name = Name(pid)
	from, err = CgroupOf(proc, strconv.Itoa(pid))
	if err != nil {
		return "", "", err
	}
	if err := scope(ctx, proc, pid, name, Slice, "CPUWeight", "t", cpuWeight); err != nil {
		return "", "", err
	}
	return name, from, nil
}

// Leave moves the process pid out of its box, back to the cgroup from that
// Create gave while it lives (a shell's scope, tmux's service), else to
// that cgroup's slice in a scope of its own: what the process becomes next
// (the login shell after a run) is not the agent's. The cgroup from is
// gone when the process was its last one, as the launcher is in the scope
// tmux makes for a pane. The box ends with its last process.
func Leave(ctx context.Context, proc, from string, pid int) error {
	if os.WriteFile(filepath.Join(CgroupRoot, from, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0) == nil {
		return nil
	}
	slice := filepath.Base(filepath.Dir(from))
	if !strings.HasSuffix(slice, ".slice") {
		return fmt.Errorf("leave: %s is in no slice", from)
	}
	return scope(ctx, proc, pid, "tmux-shell-"+strconv.Itoa(pid)+".scope", slice)
}

// Detach moves the process pid into the scope name in the user's app slice,
// outside every box: Kill of the box it was in does not reach it.
func Detach(ctx context.Context, proc string, pid int, name string) error {
	return scope(ctx, proc, pid, name, appSlice)
}

// scope starts the systemd scope name in slice with the process pid in
// it, with the unit's properties props (name, D-Bus type, value, ...), and
// returns once the process is in it.
func scope(ctx context.Context, proc string, pid int, name, slice string, props ...string) error {
	args := []string{
		"--user", "call", "org.freedesktop.systemd1", "/org/freedesktop/systemd1",
		"org.freedesktop.systemd1.Manager", "StartTransientUnit", "ssa(sv)a(sa(sv))", name, "fail",
		strconv.Itoa(2 + len(props)/3), "PIDs", "au", "1", strconv.Itoa(pid), "Slice", "s", slice,
	}
	args = append(append(args, props...), "0")
	out, err := exec.CommandContext(ctx, "busctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("start %s: %w: %s", name, err, bytes.TrimSpace(out))
	}
	// systemd answers with the job that moves the process, and moves it
	// a moment later: what the process starts before then stays out.
	if !bytes.Contains(out, []byte("/job/")) {
		return fmt.Errorf("start %s: no job in systemd's answer %q", name, bytes.TrimSpace(out))
	}
	tick := time.NewTicker(movePoll)
	defer tick.Stop()
	for {
		// Read before the look, so that one look follows the end of ctx: the
		// process can have moved since the last one.
		ended := ctx.Err()
		path, err := CgroupOf(proc, strconv.Itoa(pid))
		if err != nil {
			return fmt.Errorf("start %s: %w", name, err)
		}
		if filepath.Base(path) == name {
			return nil
		}
		if ended != nil {
			return fmt.Errorf("start %s: the process was not moved: %w", name, ended)
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// CgroupOf is the cgroup v2 path of the process who: a pid, or self.
func CgroupOf(proc, who string) (string, error) {
	b, err := os.ReadFile(filepath.Join(proc, who, "cgroup"))
	if err != nil {
		return "", err
	}
	s := bufio.NewScanner(bytes.NewReader(b))
	for s.Scan() {
		if path, ok := strings.CutPrefix(s.Text(), "0::"); ok {
			return path, nil
		}
	}
	return "", fmt.Errorf("no cgroup v2 path in %s", filepath.Join(proc, who, "cgroup"))
}

// InCgroup is the box a cgroup v2 path is in, such as
// /user.slice/.../agents.slice/agent-123.scope, or a cgroup below it; ""
// for none.
func InCgroup(path string) string {
	parts := strings.Split(path, "/")
	for i := 1; i < len(parts); i++ {
		if parts[i-1] == Slice && Valid(parts[i]) {
			return parts[i]
		}
	}
	return ""
}

// SliceDir returns the path to agents.slice under root from the cgroup path
// self (read from /proc/self/cgroup); "" when self is outside a user systemd
// manager or the slice directory does not exist.
func SliceDir(root, self string) string {
	parts := strings.Split(self, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, "user@") && strings.HasSuffix(p, ".service") {
			slice := filepath.Join(root, strings.Join(parts[:i+1], "/"), Slice)
			if fi, err := os.Stat(slice); err == nil && fi.IsDir() {
				return slice
			}
			return ""
		}
	}
	return ""
}

// List returns the sorted names of every agent-*.scope box in sliceDir.
// Returns nil, nil when sliceDir is "" or does not exist.
func List(sliceDir string) ([]string, error) {
	if sliceDir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(sliceDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("agentbox: list %s: %w", sliceDir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && Valid(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// PIDs returns the sorted unique PIDs in box (including any nested sub-cgroups).
// Returns nil, nil when sliceDir is "" or the box does not exist.
func PIDs(sliceDir, box string) ([]int, error) {
	if sliceDir == "" || !Valid(box) {
		return nil, nil
	}
	root, err := os.OpenRoot(filepath.Join(sliceDir, box))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("agentbox: pids %s: %w", box, err)
	}
	defer func() { _ = root.Close() }()
	seen := map[int]bool{}
	var pids []int
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || d.Name() != "cgroup.procs" {
			return nil
		}
		b, err := root.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		s := bufio.NewScanner(bytes.NewReader(b))
		for s.Scan() {
			pid, err := strconv.Atoi(strings.TrimSpace(s.Text()))
			if err == nil && pid > 0 && !seen[pid] {
				seen[pid] = true
				pids = append(pids, pid)
			}
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("agentbox: pids %s: %w", box, err)
	}
	slices.Sort(pids)
	return pids, nil
}

// Move moves pids into dstBox by writing each PID to dstBox's cgroup.procs.
// Processes that exited before being moved (ESRCH) are skipped.
func Move(sliceDir, dstBox string, pids []int) error {
	if sliceDir == "" || !Valid(dstBox) {
		return fmt.Errorf("agentbox: invalid target box %q", dstBox)
	}
	procsPath := filepath.Join(sliceDir, dstBox, "cgroup.procs")
	if _, err := os.Stat(procsPath); err != nil {
		return fmt.Errorf("agentbox: target box %s: %w", dstBox, err)
	}
	for _, pid := range pids {
		if pid <= 0 {
			continue
		}
		err := os.WriteFile(procsPath, []byte(strconv.Itoa(pid)), 0)
		if err == nil {
			continue
		}
		if errors.Is(err, syscall.ESRCH) {
			continue
		}
		return fmt.Errorf("agentbox: move pid %d to %s: %w", pid, dstBox, err)
	}
	return nil
}

// Kill stops every process in box: SIGTERM first, waiting briefly for them
// to exit, then cgroup.kill (falling back to SIGKILL), and verifies that no
// live processes remain.
func Kill(ctx context.Context, sliceDir, box string) error {
	if sliceDir == "" || !Valid(box) {
		return fmt.Errorf("agentbox: invalid box %q", box)
	}
	pids, err := PIDs(sliceDir, box)
	if err != nil {
		return err
	}
	if len(pids) == 0 {
		return nil
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	alive, err := waitEmpty(ctx, sliceDir, box, killGrace)
	if err != nil || len(alive) == 0 {
		return err
	}
	killPath := filepath.Join(sliceDir, box, "cgroup.kill")
	if err := writeCgroupKill(killPath); err != nil {
		var killErr error
		for _, pid := range alive {
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				if killErr == nil {
					killErr = err
				}
			}
		}
		if killErr != nil {
			pids, err := PIDs(sliceDir, box)
			if err != nil || len(pids) == 0 {
				return err
			}
			if len(alivePIDs(pids)) == 0 {
				return nil
			}
			return fmt.Errorf("agentbox: kill %s: %w", box, killErr)
		}
	}
	alive, err = waitEmpty(ctx, sliceDir, box, killGrace)
	if err != nil || len(alive) == 0 {
		return err
	}
	return fmt.Errorf("agentbox: kill %s: processes still alive: %v", box, alive)
}

// waitEmpty polls until box has no live processes, ctx ends, or wait elapses.
// When wait elapses with processes still alive, it returns those PIDs and nil.
func waitEmpty(ctx context.Context, sliceDir, box string, wait time.Duration) ([]int, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(killPoll)
	defer tick.Stop()
	for {
		pids, err := PIDs(sliceDir, box)
		if err != nil || len(pids) == 0 {
			return nil, err
		}
		alive := alivePIDs(pids)
		if len(alive) == 0 {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			pids, err := PIDs(sliceDir, box)
			if err != nil || len(pids) == 0 {
				return nil, err
			}
			return alivePIDs(pids), nil
		case <-tick.C:
		}
	}
}

// writeCgroupKill writes "1" to an existing cgroup.kill file without creating
// one on non-cgroup filesystems.
func writeCgroupKill(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString("1")
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// pidAlive reports whether pid is a live (non-zombie, non-dead) process.
// Only ESRCH and zombie/dead states in /proc/<pid>/stat count as dead;
// EPERM means the process still exists.
func pidAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	state, ok := procStatState(b)
	return !ok || (state != 'Z' && state != 'X' && state != 'x')
}

func procStatState(b []byte) (byte, bool) {
	i := bytes.LastIndexByte(b, ')')
	if i < 0 || i+2 >= len(b) || b[i+1] != ' ' {
		return 0, false
	}
	return b[i+2], true
}

func alivePIDs(pids []int) []int {
	var alive []int
	for _, pid := range pids {
		if pidAlive(pid) {
			alive = append(alive, pid)
		}
	}
	return alive
}
