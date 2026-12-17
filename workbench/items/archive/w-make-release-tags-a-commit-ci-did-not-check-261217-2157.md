# w-make-release-tags-a-commit-ci-did-not-check-261217-2157 — make release tags a commit CI did not check

## Why

From the backlog:

`make release` tags a commit CI did not check (bug): it waits for CI on
HEAD (`scripts/ci-passed.sh`), then tags HEAD as it is then. Two items
that ship close together race: on 2026-12-17 one item's release, waiting
on CI for `7e18311`, tagged `v0.8.9` on the next item's merge, which was
not pushed and had no CI run (the tag was not pushed: deleted by hand),
and a third release waited for the same version. Tag the commit that
`ci-passed.sh` checked, and refuse when HEAD moved meanwhile.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

Ship one item at a time: other items run beside this one, and `make release` races when two ship at once. Before `workbench merge --yes`, wait until no `make release` runs (`pgrep -f 'make release'`).

User: go on run agents for them. claude for odds agy for even (2026-12-17)

## Entries

### bug: make release tags a commit CI did not check

What was wrong: `make release` checks CI for `HEAD` via `scripts/ci-passed.sh`, then runs `git tag -a "$(V)" -m "$(V)"` without a commit argument and without checking whether `HEAD` moved while waiting. If another commit lands on `main` during the CI wait, `make release` tags and pushes the new, unchecked `HEAD`.

Root cause: Each line of the `release` recipe in `Makefile` runs in its own shell and re-resolves `HEAD` independently (`origin/main` check, `ci-passed.sh`, and implicit `HEAD` in `git tag`), so the commit SHA checked by CI is neither pinned for `git tag` nor re-verified after `ci-passed.sh` returns.

Checks:
- `go test -race ./scripts -run TestReleaseRefusesWhenHEADMoved` — passes: when `HEAD` advances to a new commit while `scripts/ci-passed.sh` is running, `make release` exits non-zero, reports that `HEAD` moved, and creates/pushes no tag.
  Test: TestReleaseRefusesWhenHEADMoved
- `go test -race ./scripts -run TestReleaseTagsCheckedCommit` — passes: when `HEAD` stays on the commit `scripts/ci-passed.sh` checked, `make release` exits 0 and tags and pushes that exact commit.
  Test: TestReleaseTagsCheckedCommit

Failed before:
- `TestReleaseRefusesWhenHEADMoved`: `release_test.go:149: make release succeeded after HEAD moved; tagged b381e9ecb8255bcbe65fbfb1477f45091043084f (checked 7f6f2a8b435ada61ff2b7d660f5705ec46140bd3)`

## Review

Review 1 (at `ffd752d`): no bugs found.

## Notes
