# w-auto-handoff-an-idle-move-typed-into-a-pane-a-clie-261204-0101 — auto-handoff: an idle move typed into a pane a client shows

## Why

An idle move types "/handoff auto" and "/resume" into the pane; a user
who looks at the pane sees the session change under their eyes, and a key
they press meanwhile goes into the move. The full trigger waits while a
focused client shows the pane; the idle trigger looks at no client. On
2026-12-03 19:00:19 ts-go %353 moved idle while client /dev/pts/0 had it
as its current pane (attached, not focused).
User: "what new items you suggest?" then "go on with all 3" (2026-12-04)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

Open question for the user: does an idle move wait while any attached
client shows the pane, or only while a focused one does (as the full
trigger)?
