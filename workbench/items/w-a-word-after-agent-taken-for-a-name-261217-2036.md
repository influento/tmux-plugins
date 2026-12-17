# w-a-word-after-agent-taken-for-a-name-261217-2036 — a word after agent taken for a name

## Why

From the backlog:

A word after "agent" taken for a name (bug): the user's prompt "that
agent cannot end his session" got the line `no agent named cannot runs`
(2026-12-16). `notNames` in `agent/roster.go` has `can` but not
`cannot`, nor other verbs that follow a subject: `must`, `may`, `might`,
`can't`, `won't`, `doesn't`, `needs`, `runs`, `ends`.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

User: we need to go through bugs one by one and either solve them or remove. go through bugfix protocol. (2026-12-17)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
