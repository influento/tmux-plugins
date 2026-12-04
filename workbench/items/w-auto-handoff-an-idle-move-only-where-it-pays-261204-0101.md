# w-auto-handoff-an-idle-move-only-where-it-pays-261204-0101 — auto-handoff: an idle move only where it pays

## Why

An idle move pays only when the pane's next prompt comes after the old
session's cache went cold (an hour after its last call); a prompt before
that reads the old cache cheaper than the move's new session writes its
own. The live watch of 2026-12-03/04 (v0.3.53 to v0.3.59) saw three idle
moves that saved about $0.7 to $2.1 each, and three that lost $0.33 to
$0.45 each (hand, coordinator, analytics): panes that other agents
message, whose next prompt came within 30 minutes. The work measures, on
the user's transcripts and `handoffs.jsonl`, the gap from an idle move's
last call to the pane's next prompt by kind of pane (median, p90, p99,
worst), and from it which panes an idle move should leave alone or wait
longer for. It takes over the backlog's "Before and after a mark" (the
moves, skips and handoff costs side by side).
User: "what new items you suggest?" then "go on with all 3" (2026-12-04)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
