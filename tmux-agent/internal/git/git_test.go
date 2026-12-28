package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestHeadOf(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root, err := filepath.EvalSymlinks(t.TempDir()) // git names its folders resolved
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "proj-a")
	gitIn(t, root, "init", "-q", "-b", "main", repo)
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "one")
	wt := filepath.Join(root, "proj-a-wt")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "feat-a", wt)
	ctx := context.Background()
	for _, c := range []struct {
		dir  string
		want Head
	}{
		{repo, Head{Branch: "main", Dir: filepath.Join(repo, ".git"), Repo: "proj-a"}},
		{wt, Head{Branch: "feat-a", Worktree: true, Dir: filepath.Join(repo, ".git", "worktrees", "proj-a-wt"), Repo: "proj-a"}},
	} {
		got, err := HeadOf(ctx, c.dir)
		if err != nil || got != c.want {
			t.Errorf("HeadOf(%s) = %+v, %v; want %+v", filepath.Base(c.dir), got, err, c.want)
		}
	}
	gitIn(t, repo, "checkout", "-q", "--detach")
	if got, err := HeadOf(ctx, repo); err != nil || !got.Detached || len(got.Branch) < 4 {
		t.Errorf("detached: %+v, %v", got, err)
	}
	for _, dir := range []string{root, "relative/path"} {
		if _, err := HeadOf(ctx, dir); !errors.Is(err, ErrNotARepo) {
			t.Errorf("HeadOf(%s) = %v, want ErrNotARepo", dir, err)
		}
	}
}

// A git that does not answer in time is told from a folder outside git.
// Serial: it puts a stub git on the process's PATH.
func TestSlowGit(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if _, err := HeadOf(t.Context(), t.TempDir()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a slow git: %v, want context.DeadlineExceeded", err)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Ahead and Behind count against the branch's upstream, else against the
// repository's default branch (a worktree's branch has no upstream); Dirty
// is any change git status shows: staged, unstaged or untracked.
func TestHeadOfAheadBehindDirty(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	counts := func(name, dir string, ahead, behind int, dirty bool) {
		t.Helper()
		h, err := HeadOf(ctx, dir)
		if err != nil || h.Ahead != ahead || h.Behind != behind || h.Dirty != dirty {
			t.Errorf("%s: %+v, %v; want ↑%d ↓%d dirty %v", name, h, err, ahead, behind, dirty)
		}
	}

	origin := filepath.Join(root, "origin.git")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", origin)
	seed := filepath.Join(root, "seed")
	gitIn(t, root, "clone", "-q", origin, seed)
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "one")
	gitIn(t, seed, "push", "-q", "origin", "main")
	repo := filepath.Join(root, "proj-a")
	gitIn(t, root, "clone", "-q", origin, repo)
	counts("clean, in sync", repo, 0, 0, false)

	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "two")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "three")
	counts("ahead of upstream", repo, 2, 0, false)
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "other")
	gitIn(t, seed, "push", "-q", "origin", "main")
	gitIn(t, repo, "fetch", "-q")
	counts("ahead and behind upstream", repo, 2, 1, false)

	wt := filepath.Join(root, "proj-a-wt")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "feat-a", wt, "HEAD~1")
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "feat")
	counts("worktree branch against main", wt, 1, 1, false)

	writeFile(t, filepath.Join(wt, "new.txt"), "x")
	counts("untracked", wt, 1, 1, true)
	gitIn(t, wt, "add", "new.txt")
	counts("staged", wt, 1, 1, true)
	gitIn(t, wt, "commit", "-q", "-m", "add")
	counts("committed", wt, 2, 1, false)
	writeFile(t, filepath.Join(wt, "new.txt"), "y")
	counts("unstaged", wt, 2, 1, true)

	gitIn(t, repo, "checkout", "-q", "--detach")
	counts("detached", repo, 0, 0, false)

	// No origin and no upstream: local main is the default branch, and on
	// main itself there is nothing to count against.
	local := filepath.Join(root, "proj-b")
	gitIn(t, root, "init", "-q", "-b", "main", local)
	counts("unborn", local, 0, 0, false)
	writeFile(t, filepath.Join(local, "a.txt"), "x")
	if h, err := HeadOf(ctx, local); err != nil || h.Branch != "main" || !h.Dirty || h.Ahead != 0 {
		t.Errorf("unborn, untracked: %+v, %v", h, err)
	}
	gitIn(t, local, "add", "a.txt")
	gitIn(t, local, "commit", "-q", "-m", "one")
	counts("main without upstream", local, 0, 0, false)
	gitIn(t, local, "checkout", "-q", "-b", "feat-b")
	gitIn(t, local, "commit", "-q", "--allow-empty", "-m", "two")
	counts("branch without upstream", local, 1, 0, false)
}

func writeStubGit(t *testing.T, body string) string {
	t.Helper()
	binDir := t.TempDir()
	path := filepath.Join(binDir, "git")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return binDir
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return 0
	}
	return len(strings.Split(s, "\n"))
}

func TestHeadOfErrorsAndSingleInvocation(t *testing.T) {
	dir := t.TempDir()

	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := HeadOf(ctx, dir)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
		if errors.Is(err, ErrNotARepo) {
			t.Errorf("err = %v, must not wrap ErrNotARepo", err)
		}
	})

	t.Run("missing git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := HeadOf(context.Background(), dir)
		if !errors.Is(err, exec.ErrNotFound) {
			t.Errorf("err = %v, want exec.ErrNotFound", err)
		}
		if errors.Is(err, ErrNotARepo) {
			t.Errorf("err = %v, must not wrap ErrNotARepo", err)
		}
	})

	t.Run("timeout does not masquerade or double-invoke", func(t *testing.T) {
		logFile := filepath.Join(t.TempDir(), "calls")
		stubDir := writeStubGit(t, fmt.Sprintf("echo call >> %q\nexec sleep 10", logFile))
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		_, err := HeadOf(ctx, dir)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want context.DeadlineExceeded", err)
		}
		if errors.Is(err, ErrNotARepo) {
			t.Errorf("err = %v, must not wrap ErrNotARepo", err)
		}
		if n := countLines(t, logFile); n != 1 {
			t.Errorf("git invoked %d times on timeout, want 1", n)
		}
	})

	t.Run("non-repo invokes git once", func(t *testing.T) {
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Skip("no git")
		}
		logFile := filepath.Join(t.TempDir(), "calls")
		stubDir := writeStubGit(t, fmt.Sprintf("echo call >> %q\nexec %q \"$@\"", logFile, realGit))
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		_, err = HeadOf(context.Background(), dir)
		if !errors.Is(err, ErrNotARepo) {
			t.Errorf("err = %v, want ErrNotARepo", err)
		}
		if n := countLines(t, logFile); n != 1 {
			t.Errorf("git invoked %d times on non-repo, want 1", n)
		}
	})

	t.Run("shared deadline bounds multi-call read", func(t *testing.T) {
		logFile := filepath.Join(t.TempDir(), "calls")
		gitDir := filepath.Join(dir, ".git")
		stubDir := writeStubGit(t, fmt.Sprintf(`printf '%%s\n' "$3" >> %q
sleep 0.4
case "$3" in
rev-parse)
	printf '%%s\n%%s\nrefs/heads/feat-a\n' %q %q
	;;
status)
	printf '# branch.head feat-a\n'
	;;
for-each-ref)
	printf 'refs/heads/main \n'
	;;
rev-list)
	printf '0\t1\n'
	;;
esac`, logFile, gitDir, gitDir))
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		h, err := HeadOf(context.Background(), dir)
		if err != nil {
			t.Fatalf("HeadOf() err = %v, want nil (Branch still read)", err)
		}
		if h.Branch != "feat-a" || h.Dirty || h.Ahead != 0 || h.Behind != 0 {
			t.Errorf("HeadOf() = %+v, want feat-a clean", h)
		}
		b, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		calls := strings.Fields(string(b))
		if len(calls) == 0 || calls[0] != "rev-parse" {
			t.Fatalf("logged calls = %v, want rev-parse first", calls)
		}
		for _, c := range calls {
			if c == "rev-list" {
				t.Errorf("rev-list was called (%v), expected shared deadline to stop earlier", calls)
			}
		}
	})

	t.Run("timeout does not hang on child holding pipes", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "child.pid")
		stubDir := writeStubGit(t, fmt.Sprintf("sleep 30 &\necho $! > %q\nexec sleep 30", pidFile))
		t.Cleanup(func() {
			b, err := os.ReadFile(pidFile)
			if err != nil {
				return
			}
			var pid int
			if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &pid); err == nil && pid > 0 {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		})
		t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := HeadOf(ctx, dir)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want context.DeadlineExceeded", err)
		}
		if elapsed >= 5*time.Second {
			t.Errorf("HeadOf() took %v, expected WaitDelay to bound pipe wait", elapsed)
		}
	})
}
