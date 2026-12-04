# w-auto-handoff-check-move-sh-covers-jobs-and-a-held-261204-0101 — auto-handoff: check-move.sh covers jobs and a held message

## Why

`tmux-agent/scripts/check-move.sh` is the check that a Claude Code
update still lets a move work. The live watch of 2026-12-03/04 saw no
move with a scheduled job (every move had 0), and one held message
(hand 00:41, delivered). Both rest on Claude Code behaviour that is not
documented (the jobs' carry row, the hook that holds a prompt), so the
check runs a move with a cron or wakeup and a prompt sent during the
move, and shows both arrive in the new session.
User: "what new items you suggest?" then "go on with all 3" (2026-12-04)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
