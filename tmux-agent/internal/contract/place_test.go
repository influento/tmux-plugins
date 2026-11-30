package contract

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// The git label of an agent whose shell went to a folder outside git, also
// at a turn's end there, is that of the folder the agent runs in, and
// follows its branch.
func TestGitLabelShellOutsideGit(t *testing.T) {
	t.Parallel()
	tmuxtest.Require(t, "git")
	e := newEnv(t)
	repo, outside := filepath.Join(e.Home, "repo-a"), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := e.Cmd(t, "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main", repo)
	git("-C", repo, "-c", "user.name=test", "-c", "user.email=test@test.invalid", "commit", "-q", "--allow-empty", "-m", "first")
	label := func() string {
		for _, l := range attention.ParseLabels(e.opt(t, "@labels"), 0) {
			if l.Source == "git" {
				return l.Text + " of " + l.Tokens["repo"]
			}
		}
		return ""
	}
	in := func(name, dir string, fields ...any) map[string]any {
		return hookEvent(name, sessionA, append(fields, "cwd", dir, "transcript_path", filepath.Join(e.dir, "s.jsonl"))...)
	}
	tool := in("PreToolUse", outside, "tool_name", "Read", "tool_input", map[string]any{})
	hooks := e.hooks(t, "start.jsonl", in("SessionStart", repo, "source", "startup"), tool)
	late := e.hooks(t, "late.jsonl", in("Stop", outside), tool)
	stub := "STUB_MODE=spawn STUB_INNER='claude -p inner' STUB_HOOK=" + shellQuote(hooks) + " STUB_LATE_HOOK=" + shellQuote(late)
	e.launch(t, "rc", "cd "+shellQuote(repo)+" && "+stub+" tmux-agent run claude")
	e.file(t, "agent.pid")
	if got, want := label(), "⎇ main of repo-a"; got != want {
		t.Errorf("label with the shell outside git = %q, want %q", got, want)
	}
	e.file(t, "late.sent")
	if got, want := label(), "⎇ main of repo-a"; got != want {
		t.Errorf("label after a turn's end there = %q, want %q", got, want)
	}
	// The look that finds the run came after the watcher knew the folder.
	tmuxtest.WaitFor(t, 5*time.Second, "the watcher's look", func() bool { return e.opt(t, "@agent_nested") != "" })
	git("-C", repo, "switch", "-q", "-c", "topic")
	tmuxtest.WaitFor(t, 5*time.Second, "the new branch", func() bool { return label() == "⎇ topic of repo-a" })
}
