# w-jobgate-bring-back-teststartedjobshowsnowait-261220-2257 — jobgate: bring back TestStartedJobShowsNoWait

## Why

Restore test coverage for `jobgate status` clearing a job's wait reason (`Why`) once the job transitions from waiting to running, without the timing flake that caused `TestStartedJobShowsNoWait` to be deleted.

User: Merge? go on (2026-12-21).

## Entries

### bug: Restore TestStartedJobShowsNoWait without fixed-sleep flake

What was wrong:
`TestStartedJobShowsNoWait` in `jobgate/internal/cli/run_test.go` was deleted because it timed out waiting for the heavy job to enter the `waiting` state under load (`waiting` timed out after 3 s), leaving `jobgate` without a regression test for clearing `Why` when a waiting job starts.

Root cause:
`waiting(t, sb, gate.Heavy)` timed out under load because the exclusive job ended after a fixed `sleep 0.5`, which could expire before the heavy job started and `jobgate status` polled it; similarly the heavy job used a fixed `sleep 5` instead of staying running until the test checked `status`.

Checks:
- `go test -race -v -run '^TestStartedJobShowsNoWait$' ./jobgate/internal/cli` runs `TestStartedJobShowsNoWait` and prints `--- PASS: TestStartedJobShowsNoWait`.
  Test: TestStartedJobShowsNoWait
- `grep -q TestStartedJobShowsNoWait workbench/BACKLOG.md` exits non-zero (the backlog entry is removed).
  pass, 2026-12-21, e836a5b

Failed before: `testing: warning: no tests to run`; `! grep -q TestStartedJobShowsNoWait workbench/BACKLOG.md` exited 1.

## Review

- Review 1 (at 1c976d1): no bugs found; old test change (`run_test.go` only adds `TestStartedJobShowsNoWait`) judged right.

## Notes
