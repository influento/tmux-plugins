// Package agentbox puts an agent in a box of its own: a systemd scope under
// the user's agents slice, which holds every process the agent starts. It
// is the contract between tmux-agent, which makes the boxes, and jobgate,
// which reads them and caps them for a measurement.
package agentbox

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Slice is the systemd slice the boxes are in.
const Slice = "agents.slice"

// prefix starts every box's unit name.
const prefix = "agent-"

// cpuWeight is each box's share of the CPU beside the others: systemd's
// default. Asking for it turns the CPU controller on for the boxes, which
// a cap needs.
const cpuWeight = "100"

// movePoll is how often Create looks whether systemd moved the process.
const movePoll = 10 * time.Millisecond

// cgroupRoot is where the cgroup v2 tree is mounted.
const cgroupRoot = "/sys/fs/cgroup"

// Name is the box of the process pid.
func Name(pid int) string { return prefix + strconv.Itoa(pid) + ".scope" }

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
	if os.WriteFile(filepath.Join(cgroupRoot, from, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0) == nil {
		return nil
	}
	slice := filepath.Base(filepath.Dir(from))
	if !strings.HasSuffix(slice, ".slice") {
		return fmt.Errorf("leave: %s is in no slice", from)
	}
	return scope(ctx, proc, pid, "tmux-shell-"+strconv.Itoa(pid)+".scope", slice)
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
		if path, _ := CgroupOf(proc, strconv.Itoa(pid)); filepath.Base(path) == name {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("start %s: the process was not moved: %w", name, ctx.Err())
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
		if parts[i-1] == Slice && strings.HasPrefix(parts[i], prefix) && strings.HasSuffix(parts[i], ".scope") {
			return parts[i]
		}
	}
	return ""
}
