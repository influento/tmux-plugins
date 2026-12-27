// Package git reads the facts tmux-agent shows about a folder's checkout:
// its branch, whether it is a linked worktree, how far it is from its base
// and whether it has uncommitted changes. It is the one place that runs git.
package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Head is a checkout's current branch.
type Head struct {
	// Branch is the branch's short name; for a detached HEAD, the commit's
	// short hash.
	Branch   string
	Detached bool
	// Worktree is true for a linked worktree (git worktree add), false
	// for a repository's main checkout.
	Worktree bool
	// Dir is the checkout's git folder, the one that holds its HEAD.
	Dir string
	// Repo is the repository's name: its main checkout's folder, for a
	// linked worktree too (a bare repository's, without .git).
	Repo string
	// Ahead and Behind count the commits HEAD has that its base has not,
	// and the other way round. The base is the branch's upstream, else the
	// repository's default branch; none for a detached HEAD, an unborn
	// branch or the default branch itself.
	Ahead, Behind int
	// Dirty is a change git status shows: staged, unstaged or untracked.
	Dirty bool
}

// Timeout bounds each git call.
const Timeout = time.Second

// ErrNotARepo is a folder outside any git checkout, or one git cannot read;
// with context.DeadlineExceeded, one git did not read in time.
var ErrNotARepo = errors.New("git: not a checkout")

// HeadOf reads dir's checkout. dir must be absolute. Ahead, Behind and
// Dirty stay zero when git cannot read them.
func HeadOf(ctx context.Context, dir string) (Head, error) {
	h, err := BranchOf(ctx, dir)
	if err != nil {
		return Head{}, err
	}
	h.state(ctx, dir)
	return h, nil
}

// BranchOf is HeadOf without Ahead, Behind and Dirty, whose git status
// takes long in a large checkout.
func BranchOf(ctx context.Context, dir string) (Head, error) {
	if !filepath.IsAbs(dir) {
		return Head{}, ErrNotARepo
	}
	h, ref, err := headRef(ctx, dir)
	if err != nil {
		return Head{}, err
	}
	if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		h.Branch = b
	} else {
		sha, err := run(ctx, dir, "rev-parse", "--short", "HEAD")
		if err != nil {
			return Head{}, err
		}
		h.Branch, h.Detached = sha, true
	}
	return h, nil
}

// headRef reads the checkout's folders, and the full name of the ref HEAD
// points at: "HEAD" when detached. An unborn branch, whose HEAD names no
// commit, takes a second call.
func headRef(ctx context.Context, dir string) (Head, string, error) {
	out, err := run(ctx, dir, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir", "--symbolic-full-name", "HEAD")
	if err != nil {
		out, err = run(ctx, dir, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
		if err != nil {
			return Head{}, "", err
		}
		ref, err := run(ctx, dir, "symbolic-ref", "-q", "HEAD")
		if err != nil {
			return Head{}, "", err
		}
		out += "\n" + ref
	}
	f := strings.Split(out, "\n")
	if len(f) != 3 {
		return Head{}, "", ErrNotARepo
	}
	return Head{Worktree: filepath.Clean(f[0]) != filepath.Clean(f[1]), Dir: filepath.Clean(f[0]), Repo: repoName(f[1])}, f[2], nil
}

// state reads Dirty, and Ahead and Behind against the upstream, from one
// git status; a branch with no upstream counts against the default branch.
func (h *Head) state(ctx context.Context, dir string) {
	out, err := run(ctx, dir, "status", "--porcelain=v2", "--branch")
	if err != nil {
		return
	}
	upstream, unborn := false, false
	for line := range strings.SplitSeq(out, "\n") {
		switch {
		case line == "":
		case line == "# branch.oid (initial)":
			unborn = true
		case strings.HasPrefix(line, "# branch.upstream "):
			upstream = true
		case strings.HasPrefix(line, "# branch.ab "):
			// # branch.ab +<ahead> -<behind>
			if _, err := fmt.Sscanf(line, "# branch.ab +%d -%d", &h.Ahead, &h.Behind); err != nil {
				h.Ahead, h.Behind = 0, 0
			}
		case !strings.HasPrefix(line, "#"):
			h.Dirty = true
		}
	}
	if upstream || unborn || h.Detached {
		return
	}
	base := defaultBranch(ctx, dir)
	if base == "" || base == "refs/heads/"+h.Branch {
		return
	}
	counts, err := run(ctx, dir, "rev-list", "--left-right", "--count", base+"...HEAD")
	if err != nil {
		return
	}
	if _, err := fmt.Sscanf(counts, "%d\t%d", &h.Behind, &h.Ahead); err != nil {
		h.Ahead, h.Behind = 0, 0
	}
}

// defaultBranch is the full name of the repository's default branch: local
// main or master, where a worktree's branch is merged, else the branch
// origin/HEAD names. "" when there is none.
func defaultBranch(ctx context.Context, dir string) string {
	out, err := run(ctx, dir, "for-each-ref", "--format=%(refname) %(symref)", "refs/heads/main", "refs/heads/master", "refs/remotes/origin/HEAD")
	if err != nil {
		return ""
	}
	refs := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if name, target, ok := strings.Cut(line, " "); ok {
			refs[name] = target
		}
	}
	for _, b := range []string{"refs/heads/main", "refs/heads/master"} {
		if _, ok := refs[b]; ok {
			return b
		}
	}
	return refs["refs/remotes/origin/HEAD"]
}

// run runs git in dir, without the caller's GIT_* settings, which would
// point it at another repository, and without taking optional locks.
// repoName is the name of the repository whose common git folder is dir.
func repoName(dir string) string {
	dir = filepath.Clean(dir)
	if filepath.Base(dir) == ".git" {
		return filepath.Base(filepath.Dir(dir))
	}
	return strings.TrimSuffix(filepath.Base(dir), ".git")
}

func run(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		// A killed git's own error does not name the timeout.
		return "", errors.Join(ErrNotARepo, err, ctx.Err())
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}
