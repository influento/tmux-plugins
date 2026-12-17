# w-close-deadline-test-flakes-on-the-answer-to-the-as-261217-2036 — close deadline test flakes on the answer to the asks

## Why

From the backlog:

`TestCloseDeadlineFromTurn/answer_to_the_asks` fails now and then (bug):
on 2026-12-17, in `make test` at load average 40, `close_test.go:486:
flag and hold = "needs-you ", want "working "`; alone at once after, it
passed. The event log shows the stub took the prompt and the
UserPromptSubmit hook flagged working 0.2 s later: `stays` may read the
flag between `h.got` and the hook. Not shown.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

User: we need to go through bugs one by one and either solve them or remove. go through bugfix protocol. (2026-12-17)

## Entries

### bug: TestCloseDeadlineFromTurn checks the working flag before UserPromptSubmit runs

- What was wrong: `TestCloseDeadlineFromTurn/answer_to_the_asks` (and `TestCloseDeadlineFromTurn/next_turn_after_an_idle_close`) waited for `h.got(...)` and then called `e.stays(..., "working", "")`, which sleeps 300 ms and reads `@attention`. When `UserPromptSubmit` takes longer than 300 ms after the stub reads the prompt (e.g., on a loaded machine or behind `seen` from `select-window`), `stays` reads the old flag (`needs-you` or `""`) and fails.
- Root cause: The stub appends to `.lines` (what `h.got` reads) immediately upon reading stdin, before calling `turn()` (`status busy` and `hk UserPromptSubmit`). `TestCloseDeadlineFromTurn` synchronized on `h.got` instead of waiting for `@attention == "working"` before calling `e.stays`.
- Checks:
  - With a 500 ms delay in the stub before `turn()`, `go test ./tmux-agent/internal/contract -run TestCloseDeadlineFromTurn` fails before the fix and passes after the fix.
    pass 2026-12-17 (verified with temporary `sleep 0.5` at the start of `turn()` in `launcher_test.go`, then removed)
  - `go test -race ./tmux-agent/internal/contract -run TestCloseDeadlineFromTurn` passes.
    Test: `TestCloseDeadlineFromTurn`
- Failed before:
  - `close_test.go:486: flag and hold = "needs-you ", want "working "`
  - `close_test.go:500: flag and hold = " ", want "working "`

## Review

Review 1 (at `0742c28`): no bugs found; the change to `TestCloseDeadlineFromTurn` (both subtests) is right.

## Notes
