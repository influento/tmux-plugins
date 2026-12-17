# w-a-contract-test-agent-outlives-its-test-261217-2157 — a contract test agent outlives its test

## Why

From the backlog:

A contract test's agent outlived its test (bug): on 2026-12-17 a
`claude run claude` from 2026-11-29 (pid 3119811, `TMUX` a `tt*`
sandbox server) still ran; the sandbox's cleanup kills processes by its
`TMUXTEST_CALLS` marker, which this one did not stop.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

Ship one item at a time: other items run beside this one, and `make release` races when two ship at once. Before `workbench merge --yes`, wait until no `make release` runs (`pgrep -f 'make release'`).

User: go on run agents for them. claude for odds agy for even (2026-12-17)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
