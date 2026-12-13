# w-tmux-agent-a-log-of-what-agents-did-261213-1906 — tmux-agent: a log of what agents did

## Why

One timeline of what tmux-agent saw and did around the agent sessions,
for debugging: when a flag was wrong, a message between agents got lost or
a move stopped, the user and the agents read what happened, in order. The
agents keep each session's content themselves (Claude Code's and agy's
transcripts on disk); this log is tmux-agent's metadata beside it, and each
line names its session, so it points to the transcript.

User: "Approve, as an item" (2026-12-13), to the Why, the two entries and
their checks, as proposed with tmux-plugins-agy; `--follow` later (the
event stream entry stays in the backlog).

## Entries

### feature: the event log

What changes: tmux-agent appends one JSON line per event to
`$XDG_STATE_HOME/tmux-agent/events.jsonl`: flag changes (from, to, reason,
which part changed it), a session's start and end (with its transcript
path), sends between agents (typed, held, dropped, received), start, close,
adopt, orphaned, task bind and end, a move's steps, compactions, warm
pings and renames. Each line carries its time, pane, window name, agent
and session. No prompt or answer text, and no line for a hook that changes
nothing (a tool call while working). Past 16 MiB the file moves to
`events.jsonl.old`. `handoffs.jsonl` and the text log stay as they are.

Checks (contract tests with the stub agent):

1. A stub agent's session start, a prompt and the turn's end give, in
   that order, a session start line with the transcript path, a flag line
   working and a flag line done, each with the pane, window, agent and
   session.
   `TestEventsTurn` (contract). pass 2026-12-13 bb60f41
2. A send from one agent to another gives a send line with from and to;
   a send held behind a draft gives a held line, then a typed line when
   it goes in.
   `TestEventsTurn`, `TestEventsHeld` (contract). pass 2026-12-13 bb60f41
3. The hooks make no more tmux calls than before: `TestHookTmuxCalls*`
   keeps its limits.
   `TestHookTmuxCallsClaude`, `TestHookTmuxCallsAgy`. pass 2026-12-13 bb60f41
4. The text of a sent prompt is nowhere in `events.jsonl`.
   `TestEventsTurn` (contract). pass 2026-12-13 bb60f41
5. An append past the size limit moves the log to `events.jsonl.old`
   and starts a new one.
   `TestAppendMovesOld` (events). pass 2026-12-13 bb60f41

Failed before: `events_test.go:57: session start -1, working -1, done -1; want all, in that order`
Failed before: `events_test.go:98: held -1, typed -1; want a held line, then a typed line`
Failed before: `events_test.go:16:7: undefined: Log` (TestAppendMovesOld)
Decision: a flag line is written at a change of the flag's state or look
(failed, awaiting), not of its reason alone.
Decision: a session's end has a line from each part that tells it (the hook,
the launcher, the sweep), so one session can have two end lines.
Decision: `agent.close` names the closed window, not its panes, and is
written only for a window that closed; the caller's own window, closed at
once, gets it before the close, as the caller ends with it.
Decision: a part that knows only the pane (a hook or launcher whose pane is
gone, a watcher's move, compaction or warm step) writes no window; `log`
gives such a line its pane's last window, and the pane's session until that
session's end (`events.Fill`). `--json` prints the lines as written.
Decision: a flag line names the look: `failed` for a failed done,
`awaiting` for a working flag that awaits.
Decision: `tmux-agent log` is left out of the commands a session's start
tells an agent of, as `tokens` is: it costs every session's context.
Old test: tmux-agent/internal/cli/tools_test.go — `leftOut` lists `log`, the new command, as the test asks of every new command

### feature: `tmux-agent log` reads it

What changes: `tmux-agent log [--window W] [--session ID] [--since D]
[--tail N] [--json]` prints the events, oldest first, from `.old` and the
current file: one aligned line each, or the JSON lines with `--json`.

Checks:

1. `tmux-agent log --window W` prints only that window's lines;
   `--session ID` only that session's; `--since 1h` only the last hour's.
   `TestLogFilters` (cli). pass 2026-12-13 bb60f41
2. `--json` prints lines that parse as JSON, each with `v`, `at` and
   `event`.
   `TestLogJSON` (cli). pass 2026-12-13 bb60f41

Failed before: `eventlog_test.go:52:15: a.logCommand undefined`
Decision: `--since` takes the forms of `tokens --since` (7d, Nh, a date, all),
default all; `--session` takes the start of an id, as the aligned lines
show 8 characters of it.

User: "ask tmux-plugins-agy to approve" (2026-12-13), to the Decision lines
of both entries; tmux-plugins-agy approved each (flag look, an end line per
part, `events.Fill`, closes that happened, `log` left out of the agents'
commands, `--since` and `--session` forms), 2026-12-13.

User: "yes" (2026-12-13), to the merge.

## Review

Review 1 (wb-reviewer):
1. Real: `start` without `--name` wrote `agent.start` with no window. Fixed:
   the line takes the window's name from the read start makes after the
   wait. Guard `TestEventsStartClose` (red: no agent.start line).
2. Real: a closed window's session got no end line with a window (the
   launcher returned when the pane was gone; the hook's line had no window).
   Fixed: the launcher writes its end line also then, and `log` fills a
   pane-only line's window (`events.Fill`). Guard `TestEventsStartClose`
   (red: timed out waiting for session.end), `TestLogFillsWindow`.

A second read by tmux-plugins-agy (the user's second brain, not the review):
1. Real: move, compaction, warm and held-dropped lines had no window. Fixed
   by `events.Fill`.
2. Real: `agent.close` was written when the core refused to close the last
   session's window. Fixed: written only for a window gone after the close.
   Edge left: the caller's own window closed at once still gets its line
   before the close, refused or not.
3. Real: `move` and `agent.orphaned` lines were written before their step,
   `send.typed` after an interrupted typing. Fixed: written after.
4. Not a bug: `send.dropped` from a timed-out wait names the caller right:
   `noReceipt` reads it in a fresh context (`WithoutCancel`).
5. Real: the same as review finding 1.
6. Edge, fixed: a look-only change logged `working → working`; now
   `working → awaiting`.
7. Edge, left: at a restore or a `/clear` the flag line comes before
   `session.start` and names the old session: the flag changes before the
   pane holds the new session.
8. Edge, fixed: the `agent.close` comment named a `from` it never had.

## Notes

Advice from tmux-plugins-agy (2026-12-13), to check, not taken as given:
- Flags: an `OnFlag` callback on `attention.Core` (beside `Notify` and
  `Changed`), called from `Set`, `Clear` and `sweep` only on a real change;
  read `#{window_name}`, `#{@agent}` and the session in the reads `Core`
  makes already (`read`, `scanFormat`), so no tmux call is added. A source
  on `Core` per entry point (hook, watch, send, seen, sweep, run, flag).
- Other events: one `Emit` on `agent.Env`, and the same writer in `cli`
  for start, close and task.
- Writer: as `internal/applog`: `O_APPEND|O_NOFOLLOW`, one write per line,
  no fsync, no lock, never fails the caller. Not `store.AppendRows` (it
  reads the last byte and fsyncs).
- About 1,000-3,000 lines a day; 16 MiB keeps 2-6 weeks.
- `log --json` names its fields as the future event stream will
  (`v`, `at`, `event`, `pane`, `window`, `agent`, `session`, `by`, ...).
