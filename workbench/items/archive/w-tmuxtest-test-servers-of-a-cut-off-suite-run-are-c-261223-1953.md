# w-tmuxtest-test-servers-of-a-cut-off-suite-run-are-c-261223-1953 — tmuxtest: test servers of a cut-off suite run are cleaned up

## Why

A test suite run that is cut off, or that ends while the machine is too busy
to clean up, leaves nothing running on the user's machine once the next run
makes a sandbox: no tmux servers, stub agents or folders.

User: "go on" (2026-12-24), to "Keep both tests, and merge the fix?": the two
tests of the backlog entry that fail on an overloaded machine stay.
User: "Note them, retry merge" (2026-12-24), on `TestKilledSampleUncaps` and
`TestPanelKeyBackDuringGo`, which failed in the merge's test run: both go in
the backlog entry, and the merge runs again when the machine is calmer.

## Entries

### bug: a sandbox whose cleanup ran out of time stays for good

What was wrong: 23 test servers, with their stub agents and folders, ran for
12 hours after two suite runs, though later runs made sandboxes. The runs
were not cut off: their tests failed with `processes [...] outlived the
sandbox`, naming those servers, while jobgate held the runs at 5% of a core.

Root cause: `stopAll` checks its 5 s deadline between the scan of `/proc` and
the kill. A scan that takes longer than 5 s, as on a throttled run, finds the
processes and returns them without a signal. The sandbox's cleanup then
removes the runtime folder all the same, and with it the lock and the file
that `reapDead` finds a sandbox by, so no later run can stop them.

Checks:

1. Run `TestDisplay` of `internal/tmux` in a systemd scope with a `TMPDIR` of
   its own, and set the scope's `cpu.max` to `1000 500000` once its server
   runs. Then run `TestOption` with the same `TMPDIR`.
   `pgrep -af "^tmux -S $TMPDIR/"; ls $TMPDIR` prints nothing.
   Test: TestSandboxOutOfTimeGoes

Failed before:

- 1: `1122181 tmux -S /tmp/r0t8h/t/tt1968605434/s -f /tmp/r0t8h/t/TestDisplay62644117/001/tmux.conf new-session -d -s s1 -x 120 -y 40`
- `TestSandboxOutOfTimeGoes`: `the sandbox's process was not killed`

## Review

Review 1 (d9b215d) found no bug. It did not get main's code to leave a
server behind in the one run where its CPU cap applied; the output under
"Failed before" is from this item's own run.
