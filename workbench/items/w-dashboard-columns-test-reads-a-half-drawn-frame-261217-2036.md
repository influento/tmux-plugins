# w-dashboard-columns-test-reads-a-half-drawn-frame-261217-2036 — dashboard columns test reads a half-drawn frame

## Why

From the backlog:

`TestDashboardColumns` (contract) was deleted: it passes and fails on
the same code (2026-12-17: `dashboard_test.go:177: at 300×60 the screen
has 40 lines, the last "│  ✦ proj-a · task of proj-a …"; want block 8's
foot on line 60 at most` at load average 26, then a pass alone). Cause:
it waits until block 8's title shows, then reads the screen once; the
dashboard writes a frame in one write, which tmux takes from the pty in
chunks, so the read can catch the first frame half drawn. Write it again
waiting until the frame's last line (block 8's foot) shows, then check
the line count and the three columns at 300 and two at 200.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

User: we need to go through bugs one by one and either solve them or remove. go through bugfix protocol. (2026-12-17)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
