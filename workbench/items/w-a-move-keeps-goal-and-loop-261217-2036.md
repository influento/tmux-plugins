# w-a-move-keeps-goal-and-loop-261217-2036 — a move keeps goal and loop

## Why

From the backlog:

A move and Claude Code's `/goal` and `/loop` (spike, then bug if lost):
a goal lives in its session (the transcript's `goal_status`
attachments), so the new session likely starts with none, and an unmet
goal stops being followed; the handoff carries it only as prose. Does
a move keep an unmet `/goal`, and a fixed-interval `/loop` (its
recurring cron fires in the new session)? If not, carry them, or skip
the move with a label. A dynamic `/loop` is kept: its wakeup moves and
fires in the new session, which goes on with it (`check-move.sh`, Claude
Code 2.1.336). Seen 2026-12-04: the coordinator's goal was met at 03:00, before
its move at 03:50, so nothing was lost that time.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

User: we need to go through bugs one by one and either solve them or remove. go through bugfix protocol. (2026-12-17)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
