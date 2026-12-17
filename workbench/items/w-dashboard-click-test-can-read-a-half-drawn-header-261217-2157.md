# w-dashboard-click-test-can-read-a-half-drawn-header-261217-2157 — dashboard click test can read a half-drawn header

## Why

From the backlog:

`TestDashboardClick` (contract) can read a header that tmux took only in
part (not seen): it waits until `last 7d` shows, then reads the header's
first line once for the chip `[30d]`. The chips are drawn to the right of
`last 7d`, in the same write. A capture loop from the Enter caught no
such header in 3 runs at load 9 (2026-12-17), as the header comes in the
frame's first chunk. If it fails with `the header … has no "[30d]"`, wait
for the chip in `click`.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

Ship one item at a time: other items run beside this one, and `make release` races when two ship at once. Before `workbench merge --yes`, wait until no `make release` runs (`pgrep -f 'make release'`).

User: go on run agents for them. claude for odds agy for even (2026-12-17)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
