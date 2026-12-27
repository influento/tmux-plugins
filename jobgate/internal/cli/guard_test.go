package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// A guard that can never read the jobs folder ends.
func TestGuardGivesUp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	jobs := filepath.Join(dir, "jobgate")
	if err := os.WriteFile(jobs, nil, 0o600); err != nil { // a file: no folder to read
		t.Fatal(err)
	}
	env := map[string]string{"XDG_RUNTIME_DIR": dir, "XDG_STATE_HOME": filepath.Join(dir, "state")}
	a := &App{
		Stdout: io.Discard, Stderr: io.Discard, Proc: filepath.Join(dir, "proc"),
		Getenv: func(k string) string { return env[k] },
	}
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		go func() { a.guard([]string{"1-1"}); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Hour):
			t.Error("the guard still runs after an hour of failed looks")
			if err := os.Remove(jobs); err != nil { // no folder, no caps: the guard ends
				t.Error(err)
			}
			<-done
		}
	})
}

// corruptCaps overwrites the sample's record with no JSON.
func corruptCaps(t *testing.T, sb *tmuxtest.Sandbox) string {
	t.Helper()
	caps := filepath.Join(sb.RuntimeDir, "jobgate", "gate.caps")
	if err := os.WriteFile(caps, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	return caps
}

// Caps whose record cannot be read stay while their sample runs, and the
// guard lifts them once its holder is killed.
func TestCorruptCapsGuard(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope")
	began := filepath.Join(sb.Dir, "began")
	x := b.in(t, sb, "agent-1.scope", "run", "--exclusive", "--", "sh", "-c", "touch "+began+"; sleep 30")
	tmuxtest.WaitFor(t, 3*time.Second, "the exclusive command", exists(began))
	caps := corruptCaps(t, sb)
	b.in(t, sb, "agent-2.scope", "run", "--", "true")
	waiting(t, sb, gate.Heavy) // it decided, beside the sample
	if v := b.cpuMax(t, "agent-2.scope"); v != gate.CapValue {
		t.Errorf("agent-2's cpu.max while the sample runs: %q, want %q", v, gate.CapValue)
	}
	if err := x.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the caps and their record to go", func() bool {
		return b.cpuMax(t, "agent-2.scope") == uncapped && !exists(caps)()
	})
}

// A decision lifts caps whose record cannot be read when no guard is left,
// and leaves a box that has a limit of its own.
func TestCorruptCapsDecision(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	b := newBoxTree(t, sb, "agent-1.scope", "agent-2.scope", "agent-3.scope")
	const own = "50000 100000"
	for box, v := range map[string]string{"agent-2.scope": gate.CapValue, "agent-3.scope": own} {
		if err := os.WriteFile(filepath.Join(b.slice, box, "cpu.max"), []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(sb.RuntimeDir, "jobgate"), 0o700); err != nil {
		t.Fatal(err)
	}
	caps := corruptCaps(t, sb)
	if out, code := b.in(t, sb, "agent-1.scope", "run", "--", "true").wait(t, 5*time.Second); code != 0 {
		t.Fatalf("heavy job: %q, exit %d", out, code)
	}
	for box, want := range map[string]string{"agent-2.scope": uncapped, "agent-3.scope": own} {
		if v := b.cpuMax(t, box); v != want {
			t.Errorf("%s's cpu.max after a decision: %q, want %q", box, v, want)
		}
	}
	if exists(caps)() {
		t.Error("the unreadable record is still there")
	}
}
