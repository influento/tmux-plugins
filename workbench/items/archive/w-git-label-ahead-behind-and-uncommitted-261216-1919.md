# w-git-label-ahead-behind-and-uncommitted-261216-1919 — Git label: ahead, behind and uncommitted

## Why

Show commits ahead (`↑N`), commits behind (`↓N`), and uncommitted changes (`*`) on the `git` label in `tmux-agent`, so unpushed work, branches needing a rebase, and dirty checkouts are visible at a glance in the panel without adding git calls on every tool call.

User: Approve (2026-12-16)

## Entries

### feature: Read ahead, behind, and uncommitted state in `tmux-agent/internal/git`

What changes:
- Add `Ahead int`, `Behind int`, and `Dirty bool` to `git.Head` in `tmux-agent/internal/git/git.go`.
- In `git.HeadOf`, run `git rev-list --left-right --count <base>...HEAD` (comparing against `@{upstream}` when configured, otherwise falling back to the repository's default branch—local `main`/`master` or the branch named by `origin/HEAD`, skipped when already on that branch or detached) and `git status --porcelain` (non-empty ⇒ `Dirty: true`, covering staged, unstaged, and untracked files). If either extra call fails (e.g. unborn branch or bare repo), leave those fields zero/false rather than failing `HeadOf`.

Decision: Compare `↑↓` against `@{upstream}` when set; when no upstream is configured (such as workbench worktree branches), fall back to the repository's default branch (local `main`/`master` or the branch named by `origin/HEAD`, skipped when already on that branch or detached).
User: Option A, the branch's upstream when it has one, else the repo's default branch. (2026-12-16)
User: Approve (2026-12-16)

Checks:
- `go test -race ./tmux-agent/internal/git/...` passes, covering: clean synced branch, branch ahead and/or behind upstream, worktree branch without upstream against the default branch, dirty checkout (staged, unstaged, and untracked files), detached HEAD, and unborn branch.
  pass 2026-12-16 d248fc8

User: the git package's tests count as integration (they run real git): "Count as integration" (2026-12-16)
Failed before: `tmux-agent/internal/git/git_test.go:82:22: h.Ahead undefined (type Head has no field or method Ahead)`
Decision: An unborn branch (a new repository before its first commit) now gets a label, `⎇ main` (with `*` for untracked files); before, `HeadOf` failed there and the panel showed no branch. It costs one more git call only for a folder git cannot read.
Decision: The default branch is local `main`, else local `master` (where a worktree's branch is squash-merged), else the branch `origin/HEAD` names. An upstream that is gone counts nothing.

### feature: Show `↑N`, `↓N`, and `*` on the `git` label

What changes:
- Update `gitLabel` in `tmux-agent/internal/agent/place.go` to append `↑N` (`Ahead > 0`), `↓N` (`Behind > 0`), and `*` (`Dirty`) after the branch and optional ` wt` (e.g. `⎇ main ↑3`, `⎇ w-item wt ↑5 *`, `⎇ w-item wt ↑3 ↓1`), and add `ahead`, `behind`, and `dirty` to `Label.Tokens`.
- Keep the existing refresh cadence (session start, turn end, folder change, watcher `HEAD` change—not on every tool call).
- Update `AGENTS.md` and remove the backlog entry from `workbench/BACKLOG.md`.

User: Approve (2026-12-16)

Checks:
- `go test -race ./tmux-agent/internal/agent/... -run TestGitLabel` passes, covering label text and tokens for ahead, behind, dirty, and worktree combinations, and verifying git is still not called on every tool call.
  pass 2026-12-16 d248fc8
- `go test -race ./tmux-agent/internal/attention/... -run TestRenderLabels` passes with a case confirming `⎇ main ↑3` and `⎇ main *` stay visible on a closed panel row while clean `⎇ main` stays hidden.
  pass 2026-12-16 d248fc8

Failed before: `tmux-agent/internal/agent/place_test.go:82:29: unknown field Ahead in struct literal of type git.Head`
Decision: The `TestRenderLabels` check passed before the change: a closed row already hides the git label only when its text ends with the branch (`onMain`). It stays as a guard.
User: if all good you can merge (2026-12-16; keeps the check as written)

## Review

Review 1 found nothing.

## Notes
