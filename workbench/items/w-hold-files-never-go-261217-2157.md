# w-hold-files-never-go-261217-2157 — hold files never go

## Why

From the backlog:

Hold files never go (bug): `prompts-<server>-<pane>.json` in the
runtime folder stays after its pane closes (a launcher's end drops the
held prompts only while the pane lives), and a typed prompt stays in it
until the next hold on that pane. On 2026-12-17 the folder had 55 such
files back to 2026-12-04, three with prompts never typed (%88, %222,
%271, all panes now gone). Not shown whether those three were stranded
by a second watcher, as %188's were.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

Ship one item at a time: other items run beside this one, and `make release` races when two ship at once. Before `workbench merge --yes`, wait until no `make release` runs (`pgrep -f 'make release'`).

User: go on run agents for them. claude for odds agy for even (2026-12-17)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
