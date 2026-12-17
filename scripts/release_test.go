package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeGHScript = `#!/usr/bin/env bash
set -euo pipefail
sha=""
while [[ $# -gt 0 ]]; do
  if [[ "$1" == "--commit" ]]; then
    sha="$2"
    shift 2
  else
    shift
  fi
done
printf '%s\n' "$sha" > "$GH_COMMIT_OUT"
if [[ -n "${GH_ADVANCE_REPO:-}" ]]; then
  git -C "$GH_ADVANCE_REPO" commit --allow-empty -m "concurrent merge" >/dev/null
fi
printf '123 completed success\n'
`

type releaseRepo struct {
	origin      string
	work        string
	binDir      string
	commitOut   string
	checkedSHA  string
	isolatedEnv []string
}

func setupReleaseRepo(t *testing.T) releaseRepo {
	t.Helper()

	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	work := filepath.Join(root, "work")
	binDir := filepath.Join(root, "bin")
	commitOut := filepath.Join(root, "gh-commit.txt")

	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(fakeGHScript), 0o755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}

	baseEnv := append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	)

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = baseEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	runGit(root, "init", "--bare", "-b", "main", origin)
	runGit(root, "clone", origin, work)
	runGit(work, "checkout", "-B", "main")
	runGit(work, "config", "user.name", "test")
	runGit(work, "config", "user.email", "test@example.com")

	copyFile := func(src, dst string, mode os.FileMode) {
		t.Helper()
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("read %s: %v", src, err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", dst, err)
		}
		if err := os.WriteFile(dst, data, mode); err != nil {
			t.Fatalf("write %s: %v", dst, err)
		}
	}

	copyFile(filepath.Join("..", "Makefile"), filepath.Join(work, "Makefile"), 0o644)
	copyFile("ci-passed.sh", filepath.Join(work, "scripts", "ci-passed.sh"), 0o755)

	runGit(work, "add", "Makefile", "scripts/ci-passed.sh")
	runGit(work, "commit", "-m", "initial")
	runGit(work, "push", "-u", "origin", "main")
	checkedSHA := runGit(work, "rev-parse", "HEAD")

	return releaseRepo{
		origin:      origin,
		work:        work,
		binDir:      binDir,
		commitOut:   commitOut,
		checkedSHA:  checkedSHA,
		isolatedEnv: baseEnv,
	}
}

func (r releaseRepo) runRelease(t *testing.T, version string, advanceDuringCI bool) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "make", "release", "V="+version)
	cmd.Dir = r.work
	env := make([]string, 0, len(r.isolatedEnv)+3)
	for _, kv := range r.isolatedEnv {
		if pathVal, ok := strings.CutPrefix(kv, "PATH="); ok {
			env = append(env, "PATH="+r.binDir+string(os.PathListSeparator)+pathVal)
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GH_COMMIT_OUT="+r.commitOut)
	if advanceDuringCI {
		env = append(env, "GH_ADVANCE_REPO="+r.work)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r releaseRepo) tagCommit(t *testing.T, repoDir, tag string) (string, bool) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "-q", "--verify", "refs/tags/"+tag+"^{commit}")
	cmd.Dir = repoDir
	cmd.Env = r.isolatedEnv
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func TestReleaseRefusesWhenHEADMoved(t *testing.T) {
	t.Parallel()
	r := setupReleaseRepo(t)

	out, err := r.runRelease(t, "v0.1.0", true)
	if err == nil {
		gotLocal, _ := r.tagCommit(t, r.work, "v0.1.0")
		t.Fatalf("make release succeeded after HEAD moved; tagged %s (checked %s)\noutput:\n%s", gotLocal, r.checkedSHA, out)
	}
	if !strings.Contains(out, "HEAD moved") {
		t.Errorf("expected output to mention HEAD moved, got:\n%s", out)
	}
	checked, err := os.ReadFile(r.commitOut)
	if err != nil {
		t.Fatalf("read gh commit log: %v", err)
	}
	if got := strings.TrimSpace(string(checked)); got != r.checkedSHA {
		t.Errorf("ci-passed.sh checked %q, want %q", got, r.checkedSHA)
	}
	if got, ok := r.tagCommit(t, r.work, "v0.1.0"); ok {
		t.Errorf("local tag v0.1.0 was created pointing to %s", got)
	}
	if got, ok := r.tagCommit(t, r.origin, "v0.1.0"); ok {
		t.Errorf("remote tag v0.1.0 was pushed pointing to %s", got)
	}
}

func TestReleaseTagsCheckedCommit(t *testing.T) {
	t.Parallel()
	r := setupReleaseRepo(t)

	out, err := r.runRelease(t, "v0.1.0", false)
	if err != nil {
		t.Fatalf("make release failed: %v\noutput:\n%s", err, out)
	}
	checked, err := os.ReadFile(r.commitOut)
	if err != nil {
		t.Fatalf("read gh commit log: %v", err)
	}
	if got := strings.TrimSpace(string(checked)); got != r.checkedSHA {
		t.Errorf("ci-passed.sh checked %q, want %q", got, r.checkedSHA)
	}
	gotLocal, ok := r.tagCommit(t, r.work, "v0.1.0")
	if !ok || gotLocal != r.checkedSHA {
		t.Errorf("local tag v0.1.0 = (%q, %v), want (%q, true)", gotLocal, ok, r.checkedSHA)
	}
	gotRemote, ok := r.tagCommit(t, r.origin, "v0.1.0")
	if !ok || gotRemote != r.checkedSHA {
		t.Errorf("remote tag v0.1.0 = (%q, %v), want (%q, true)", gotRemote, ok, r.checkedSHA)
	}
}
