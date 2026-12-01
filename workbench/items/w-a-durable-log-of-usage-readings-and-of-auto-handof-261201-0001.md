# w-a-durable-log-of-usage-readings-and-of-auto-handof-261201-0001 — a durable log of usage readings and of auto-handoff moves

## Why

The user applies techniques and experiments with them (auto-handoff, another
model for a role, fewer `claude -p` runs, and whatever comes next), and wants
analytics on each: what it changed. The user also wants analytics on the
biggest spenders, to understand why they cost that much and how to bring them
down. Both read the same records. Most are in Claude Code's transcripts. This
item keeps what is in none of them and is lost today: how much of the
account's limits is used, what auto-handoff did and why, and when the user
applied what. The analytics themselves are the next item. It can start from
all transcripts that are left, so it loses nothing by coming second.

User: "its even wider why.. I want to be able to see analytics on any
techniques I apply or experiment with. also I want to be able to collect
analytics on biggest spenders to understand why it happens and how to optimize
those" (2026-12-01).

User: asked to approve this purpose, the four entries and their checks: "yes"
(2026-12-01). Two items: "go on with 2". Usage log and marks first, the
handoff log once the "auto-handoff at 200k+" item has merged: "go on".

## Entries

### feature: a log of usage readings

What changes: `tmux-agent statusline claude` appends a line to
`$XDG_STATE_HOME/tmux-agent/usage.jsonl` (mode 0600, never trimmed) when the
pane's reading of the 5-hour and 7-day limits changes and differs from the
file's last line: the time, the agent, the session, and each limit's percent
and reset time. A reading that the pane told before is no news: an idle
session repeats its last one at every run (seen 2026-12-01 on Claude Code
2.1.333: a session went on telling 56% after another had told 57%).

Checks (each `go test ./tmux-agent/internal/contract -run '<name>' -v`
prints `--- PASS: <name>`):
- `TestUsageLog/change`: a run with no limits, then one with limits, then one
  with a higher percent: two lines, with the values and the session; the
  file's mode is 0600; the command prints nothing.
- `TestUsageLog/stale`: pane A tells 56, pane B 57, pane A 56 again: the last
  line stays B's.
- `TestUsageLog/same`: two panes tell the same reading: one line.
- `TestUsageLog/reset`: a lower percent with a later reset time: a line.
- A person: on a dev build, after a prompt, the percents of the file's last
  line are those that `/usage` shows.

Decision: only what an interactive session's status line tells. A `claude -p`
run's use shows with the next reading of such a session. The Fable weekly
limit is left out (the user, 2026-12-01: "lets leave it out for now").

### feature: a log of auto-handoff moves

What changes: tmux-agent appends a line to
`$XDG_STATE_HOME/tmux-agent/handoffs.jsonl` (mode 0600, never trimmed) for
each move made, stopped, lost or undone and each skip: the time, the old and
new session, the trigger (`idle` or `full`), the context in tokens before,
and why for a stop, a lost switch or a skip. The first prompt that the new
session takes adds a line with who sent it (the user, another agent or a
background job, or tmux-agent's own prompt for held messages). The end of
that turn adds one with the context in tokens after. `move.json` holds only
the last move of a session, and the log that has the rest is trimmed.

Checks (as above):
- `TestHandoffLog/moved`: an idle move: a `moved` line with both sessions,
  trigger `idle` and the context before; then a prompt and its turn's end:
  the lines with who sent it and the context after.
- `TestHandoffLog/full`: a move at a full context has trigger `full`.
- `TestHandoffLog/stopped`: a stop, and an agent that ends in the middle of
  a move: a line each, with why.
- `TestHandoffLog/skipped`: a skip (context under the least): a line with why.
- `TestHandoffLog/lost`: a switch typed and not seen: a line with why.
- `TestHandoffLog/undone`: an undo: a line with both sessions.
- `tmux-agent/scripts/check-move.sh` on the real Claude Code prints
  `ok: the handoff log has the move, its first prompt, the undo and the stop`.

Decision: what Claude Code's transcripts hold (tokens, the 1h/5m split, idle
gaps) is not copied: a later report computes it from them.

### feature: marks

What changes: `tmux-agent tokens mark TEXT` appends the time and the text to
`$XDG_STATE_HOME/tmux-agent/marks.jsonl` (mode 0600, never trimmed), for
"from here on I do X". `--at TIME` sets another time, for a technique applied
earlier. `tokens mark` with no text lists the marks; `--json` gives them
whole.

Checks:
- `go test ./tmux-agent/internal/cli -run 'TestTokensMark' -v` prints
  `--- PASS: TestTokensMark`: two marks, one with `--at`, come back in order
  of time; a text with a newline or another control character is refused.

### feature: the analytics are in the backlog

What changes: an entry in `workbench/BACKLOG.md`: a spike on what makes the
biggest spenders cost (session, role, skill, tool result, cache miss reason,
context per call, idle gap), then `tokens` reports for spenders and for
before and after a mark. It has the method of the hand-made baseline, without
the user's figures or folders.

Checks:
- `grep -c 'Analytics of techniques and biggest spenders' workbench/BACKLOG.md`
  prints `1`.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
