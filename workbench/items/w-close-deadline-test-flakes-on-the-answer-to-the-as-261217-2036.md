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

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
