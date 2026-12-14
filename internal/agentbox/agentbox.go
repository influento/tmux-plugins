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

// Name is the box of the process pid.
func Name(pid int) string { return prefix + strconv.Itoa(pid) + ".scope" }

// Create makes the box Name(pid) and moves pid into it, through systemd's
// D-Bus interface: systemd-run starts a process of its own, and cannot move
// a running one. It returns once the process is in the box, or ctx ends.
// proc is the proc folder (/proc).
func Create(ctx context.Context, proc string, pid int) (string, error) {
	name := Name(pid)
	out, err := exec.CommandContext(ctx, "busctl", "--user", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
		"StartTransientUnit", "ssa(sv)a(sa(sv))", name, "fail",
		"3", "PIDs", "au", "1", strconv.Itoa(pid), "Slice", "s", Slice, "CPUWeight", "t", cpuWeight,
		"0").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("start %s: %w: %s", name, err, bytes.TrimSpace(out))
	}
	// systemd answers with the job that moves the process, and moves it
	// a moment later: what the process starts before then stays out.
	if !bytes.Contains(out, []byte("/job/")) {
		return "", fmt.Errorf("start %s: no job in systemd's answer %q", name, bytes.TrimSpace(out))
	}
	tick := time.NewTicker(movePoll)
	defer tick.Stop()
	for {
		if box, _ := Of(proc, pid); box == name {
			return name, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("start %s: the process was not moved: %w", name, ctx.Err())
		case <-tick.C:
		}
	}
}

// Of is the box the process pid runs in, from its cgroup; "" for none.
func Of(proc string, pid int) (string, error) {
	b, err := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return "", err
	}
	return InCgroup(string(b)), nil
}

// InCgroup is the box a /proc/PID/cgroup file names; "" for none.
func InCgroup(cgroupFile string) string {
	s := bufio.NewScanner(strings.NewReader(cgroupFile))
	for s.Scan() {
		// cgroup v2: "0::/user.slice/.../agents.slice/agent-123.scope"
		_, path, ok := strings.Cut(s.Text(), "::")
		if !ok {
			continue
		}
		dir, base := filepath.Split(path)
		if filepath.Base(dir) == Slice && strings.HasPrefix(base, prefix) && strings.HasSuffix(base, ".scope") {
			return base
		}
	}
	return ""
}
