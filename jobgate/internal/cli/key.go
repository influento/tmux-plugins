package cli

import (
	"os"
	"path/filepath"
	"strings"
)

// repoKey is the default key of a job: the main checkout of the git
// repository it runs in (a linked worktree counts as its repository), else
// the folder, then the command.
func repoKey(cmd []string) string {
	dir, err := os.Getwd()
	if err != nil {
		return strings.Join(cmd, " ")
	}
	return repoRoot(dir) + " " + strings.Join(cmd, " ")
}

func repoRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		git := filepath.Join(d, ".git")
		fi, err := os.Stat(git)
		if err == nil && fi.IsDir() {
			return d
		}
		if err == nil {
			// A linked worktree's .git names its gitdir in the main
			// checkout's .git/worktrees; a submodule's is a repository of
			// its own.
			b, err := os.ReadFile(git)
			if err == nil {
				gitdir := strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir:"))
				if !filepath.IsAbs(gitdir) {
					gitdir = filepath.Join(d, gitdir)
				}
				sep := string(filepath.Separator)
				if main, _, ok := strings.Cut(gitdir, sep+".git"+sep+"worktrees"+sep); ok {
					return main
				}
			}
			return d
		}
		if d == filepath.Dir(d) {
			return dir
		}
	}
}
