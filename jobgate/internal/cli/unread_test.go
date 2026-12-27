package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// corrupt puts a live job with a file that is no JSON among the jobs.
func corrupt(t *testing.T, sb *tmuxtest.Sandbox) {
	t.Helper()
	d := gate.Dir{Path: filepath.Join(sb.RuntimeDir, "jobgate")}
	l, err := d.Join(gate.Job{ID: "0-bad"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Leave)
	if err := os.WriteFile(filepath.Join(d.Path, "0-bad.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Beside a job that cannot be read, a heavy job still waits for a sample,
// and status still shows both and names the bad one.
func TestCorruptJobKeepsOthers(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	began, end := filepath.Join(sb.Dir, "began"), filepath.Join(sb.Dir, "end")
	start(t, sb, "run", "--exclusive", "--", "sh", "-c",
		"touch "+began+"; while ! test -e "+end+"; do sleep 0.05; done")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	corrupt(t, sb)
	h := start(t, sb, "run", "--", "echo", "ran")
	waiting(t, sb, gate.Heavy)
	out, err := sb.Cmd(t, "jobgate", "status").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "job 0-bad: ") {
		t.Errorf("status: %v, %q; want exit 0 and the bad job named", err, out)
	}
	if err := os.WriteFile(end, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := h.wait(t, 5*time.Second); out != "ran" || code != 0 {
		t.Errorf("heavy job: %q, exit %d; want ran, 0", out, code)
	}
	errs := 0
	for _, e := range logged(t, sb) {
		if e.Event == gate.EventError && e.Where == "read the jobs" {
			errs++
		}
	}
	if errs != 1 {
		t.Errorf("%d error events for the bad job in one wait, want 1", errs)
	}
}

// An unread job may run, and would spoil a measurement.
func TestExclusiveRefusesBesideCorruptJob(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	corrupt(t, sb)
	out, code := start(t, sb, "run", "--exclusive", "--", "echo", "RAN").wait(t, 5*time.Second)
	if code != exitNoExclusive || strings.Contains(out, "RAN") || !strings.Contains(out, "0-bad") {
		t.Errorf("exclusive: %q, exit %d; want exit 1 naming 0-bad, the command not run", out, code)
	}
}

// The guard lifts a killed sample's caps beside a job that cannot be read,
// and leaves them while the unread job is the sample's own.
func TestCorruptJobGuard(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	began := filepath.Join(sb.Dir, "began")
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	corrupt(t, sb)
	own := filepath.Join(sb.RuntimeDir, "jobgate", status(t, sb)[0].ID+".json")
	if err := os.WriteFile(own, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A heavy job's decision recovers a dead sample's caps: not this one's.
	if out, code := start(t, sb, "run", "--", "true").wait(t, 5*time.Second); code != 0 {
		t.Fatalf("heavy job: %q, exit %d", out, code)
	}
	if v := b.cpuMax(t, "agent-2.scope"); v != gate.CapValue {
		t.Errorf("agent-2's cpu.max while the sample runs: %q, want %q", v, gate.CapValue)
	}
	if err := x.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the caps to go", func() bool {
		return b.cpuMax(t, "agent-2.scope") == uncapped
	})
}
