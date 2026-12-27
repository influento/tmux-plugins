package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// homeless is a jobgate command in dir with neither HOME nor
// XDG_STATE_HOME in its environment.
func homeless(t *testing.T, sb *tmuxtest.Sandbox, dir string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := without(without(sb.Cmd(t, "jobgate", args...), "HOME"), "XDG_STATE_HOME")
	cmd.Dir = dir
	return cmd
}

func wantEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > 0 {
		t.Errorf("jobgate left %v in the folder it ran in, want nothing", entries)
	}
}

func TestNoHomeUsesAccountHome(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	home, work := t.TempDir(), t.TempDir()
	sb.Setenv(homeEnv, home)
	if out, err := homeless(t, sb, work, "run", "--", "true").CombinedOutput(); err != nil {
		t.Fatalf("jobgate run: %v: %s", err, out)
	}
	wantEmpty(t, work)
	for _, name := range []string{"runs.jsonl", "events.jsonl"} {
		if _, err := os.Stat(filepath.Join(home, ".local", "state", "jobgate", name)); err != nil {
			t.Errorf("the account's home has no %s: %v", name, err)
		}
	}
}

// With no home at all a job still runs, and what reads the logs says why
// it cannot.
func TestUnknownHome(t *testing.T) {
	t.Parallel()
	sb := sandbox(t)
	work := t.TempDir()
	if out, err := homeless(t, sb, work, "run", "--", "echo", "ran").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "ran" {
		t.Errorf("jobgate run: %v: %q, want ran", err, out)
	}
	for _, cmd := range []string{"stats", "log"} {
		out, err := homeless(t, sb, work, cmd).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "state folder") {
			t.Errorf("jobgate %s: %v: %q, want a failure that names the state folder", cmd, err, out)
		}
	}
	wantEmpty(t, work)
}
