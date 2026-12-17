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

### bug: the dashboard columns test reads a half-drawn frame

What was wrong: `TestDashboardColumns` (contract), which checks that
`tmux-agent dashboard` lays its blocks out in three columns at 300
columns, two at 200, and fits 300×60, passed and failed on the same
code, and was deleted. The layout it checked has no test now.

Root cause: the test took the screen as the whole first frame because
block 8's title showed, but the title comes five lines before the frame's
end. The dashboard writes a frame in one write, and tmux takes it from the
pty in parts. A capture loop from the Enter caught a first frame at 17 of
its 43 lines (2026-12-17, three runs at load 9). The reported screen had 40
lines and its last was a row of block 8. Only a frame read mid-draw does
that: every frame ends with block 8's full-width foot, and a frame taller
than the screen fills all 60 lines. A run with the tmux server's CPU capped,
to catch the old test's failure at will, was blocked by the machine's guard
hook and was not tried another way. The fix is in the test: it waits until
the frame's last line is block 8's foot at the width under test, and only
then checks the rows. The check at 200 also waits for the foot at 200. The
old test's check there passed on the 300-column frame that tmux had cut
to 200, before the redraw.

Failed before:

- check 1: `ok  	github.com/influento/tmux-plugins/tmux-agent/internal/contract	1.030s [no tests to run]`
- the old test, as reported (2026-12-17, load 26): `dashboard_test.go:177: at 300×60 the screen has 40 lines, the last "│  ✦ proj-a · task of proj-a …"; want block 8's foot on line 60 at most`

Checks:

1. `go test -race -run '^TestDashboardColumns$' -v ./tmux-agent/internal/contract/`
   prints `--- PASS: TestDashboardColumns`, in each of 20 runs, one at a
   time.
   Test: TestDashboardColumns
   20 of 20 passed, 2026-12-17, 82c4a21. A mutation (three columns from 350) failed it: `at 300 columns the first
   row of blocks is "╭─ 1 Runway ─…╮  ╭─ 2 Spend by day and repository ─…╮";
   want blocks 1, 2 and 3`.
2. The test reads the screen only once the whole frame is drawn: a
   capture of the dashboard's first frame that shows block 8's title but
   not its foot (a frame tmux took only in part) does not end its wait.
   Shown by the narrow repro of step 3 on the captures it catches.
   pass, 2026-12-17, 82c4a21: the capture loop applied the test's wait to
   each capture. The 17-line half frame did not end it, and the complete
   43-line frame did.

Decision: `TestDashboardClick` reads the header once `last 7d` shows. Its
chips are drawn to the right of that text, so a header taken in part
would have none. A capture loop caught no such header (3 runs at load 9):
the header, about 1 KB, comes in the frame's first chunk. With no red there
is no fix. It goes to `workbench/BACKLOG.md`.

## Review

Review 1 (at 317d75f): no bug shown. Its one note was right: the Decision
line named a backlog entry that the branch did not add, because the edit
did not match the backlog's headings. Fixed: the entry is now in a new
section, `tmux-agent: bugs`. Check 1 ran again: 20 of 20 passed.

## Notes

User: go on (2026-12-17, merge and ship)
