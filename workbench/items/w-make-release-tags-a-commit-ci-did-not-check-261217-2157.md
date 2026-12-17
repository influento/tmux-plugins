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

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
