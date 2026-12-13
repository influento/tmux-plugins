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
2. A send from one agent to another gives a send line with from and to;
   a send held behind a draft gives a held line, then a typed line when
   it goes in.
3. The hooks make no more tmux calls than before: `TestHookTmuxCalls*`
   keeps its limits.
4. The text of a sent prompt is nowhere in `events.jsonl`.
5. An append past the size limit moves the log to `events.jsonl.old`
   and starts a new one.

### feature: `tmux-agent log` reads it

What changes: `tmux-agent log [--window W] [--session ID] [--since D]
[--tail N] [--json]` prints the events, oldest first, from `.old` and the
current file: one aligned line each, or the JSON lines with `--json`.

Checks:

1. `tmux-agent log --window W` prints only that window's lines;
   `--session ID` only that session's; `--since 1h` only the last hour's.
2. `--json` prints lines that parse as JSON, each with `v`, `at` and
   `event`.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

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
