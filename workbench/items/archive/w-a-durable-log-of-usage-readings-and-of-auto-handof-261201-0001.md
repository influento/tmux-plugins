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
  pass, 2026-12-01, a5390ce
- `TestUsageLog/stale`: pane A tells 56, pane B 57, pane A 56 again: the last
  line stays B's.
  pass, 2026-12-01, a5390ce
- `TestUsageLog/same`: two panes tell the same reading: one line.
  pass, 2026-12-01, a5390ce
- `TestUsageLog/reset`: a lower percent with a later reset time: a line.
  pass, 2026-12-01, a5390ce
- A person: on a dev build, after a prompt, the percents of the last line of
  that prompt's session are those that `/usage` shows.
  pass, 2026-12-01, 35599bf: the line and the user's screenshot of `/usage`
  both say 15 and 61.

User: "compare yourself" (2026-12-01, with a screenshot of `/usage`). The
file's last line was another pane's first reading, an older 14. Asked to fix
that in the code, or to let the reports skip it and change the check's "the
file's last line" to the session's: "option 2 is fine" (2026-12-01), the
second.

Failed before: `TestUsageLog/change`, `/stale`, `/same`, `/reset`: each
`usage_test.go: usage.jsonl:` empty, where its lines are wanted.

Decision: only what an interactive session's status line tells. A `claude -p`
run's use shows with the next reading of such a session. The Fable weekly
limit is left out (the user, 2026-12-01: "lets leave it out for now").

Decision: the first reading that a pane tells counts, also when another pane
told a newer one. A status line outside tmux logs nothing.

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
  pass, 2026-12-01, a5390ce
- `TestHandoffLog/full`: a move at a full context has trigger `full`.
  pass, 2026-12-01, a5390ce
- `TestHandoffLog/stopped`: a stop, and an agent that ends in the middle of
  a move: a line each, with why.
  pass, 2026-12-01, a5390ce
- `TestHandoffLog/skipped`: a skip (context under the least): a line with why.
  pass, 2026-12-01, a5390ce
- `TestHandoffLog/lost`: a switch typed and not seen: a line with why.
  pass, 2026-12-01, a5390ce
- `TestHandoffLog/undone`: an undo: a line with both sessions.
  pass, 2026-12-01, a5390ce
- `tmux-agent/scripts/check-move.sh` on the real Claude Code prints
  `ok: the handoff log has the move, its first prompt, the undo and the stop`.
  pass, 2026-12-01, a5390ce

Decision: what Claude Code's transcripts hold (tokens, the 1h/5m split, idle
gaps) is not copied: a later report computes it from them.

Decision: a move whose pane closes is logged as stopped, `the pane closed`. A
scheduled job that sends the first prompt is `a scheduled job`. A first turn
with no model call has no context after. An agent that ends before that turn
does adds no line for it.

Decision: a first prompt that `tmux-agent prompt` typed is another agent's.
One whose text a draft in the input box joined is the user's.

User: on `tmux-agent prompt`: "I never use it myself in fact. so that whole
pipe can be counted as part of agents/crossagents workflow in analytics"
(2026-12-01). A case of `TestHandoffLog/moved` shows it.

Failed before: `TestHandoffLog/moved/tmux-agent_prompt`: `prompt … from=the
user`, want `from=another agent or a background job`.

Failed before: each `TestHandoffLog` check: `timed out after 10s waiting for N
lines of handoffs.jsonl`. `check-move.sh` had no such line.

Old test: tmux-agent/internal/contract/launcher_test.go — only its stub agent
grows: the file `tokens` and the step `tokens N` set a call's tokens, for the
context after a move. No expectation changes.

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
  pass, 2026-12-01, a5390ce

Failed before: `tokens mark ["reviews on model-b"]: exit 2, want 0: usage:`.

### feature: the analytics are in the backlog

What changes: an entry in `workbench/BACKLOG.md`: a spike on what makes the
biggest spenders cost (session, role, skill, tool result, cache miss reason,
context per call, idle gap), then `tokens` reports for spenders and for
before and after a mark. It has the method of the hand-made baseline, without
the user's figures or folders.

Checks:
- `grep -c 'Analytics of techniques and biggest spenders' workbench/BACKLOG.md`
  prints `1`.
  pass, 2026-12-01, a5390ce

Failed before: `0`.

No test: the check reads a file of the workbench, which no test reads.

### bug: check-move.sh reads an answer before Claude Code writes it

What was wrong: `check-move.sh` failed on a move that was right: the new
session's answer named KIWI, and the script read the answer before it.

Root cause: `ask` counts the session's `turn_duration` rows before it types its
prompt, and waits for one more. Claude Code writes the row of a turn after its
Stop hooks, so the count can miss the turn before, whose late row then ends the
wait at once. In the kept run: the first turn's flag was done at 22.019 s, its
row came at 22.108 (count 0), and the second turn's flag at 23.854 found 1 row
while its own came at 23.945.

Failed before: `FAILED: it knows KIWI`, in both runs (the second with
`MOVE_KEEP=1`).

User: one run with the files kept, to see the cause: "Run once, keep files"
(2026-12-01).

User: asked to approve the entry and its check: "yes" (2026-12-01).

Checks:
- `tmux-agent/scripts/check-move.sh` prints `ok: it knows KIWI` and no
  `FAILED`.
  pass, 2026-12-01, a5390ce

No test: the script needs the real Claude Code, which no test uses.

### bug: a move is skipped, or its context after is wrong, when a call is written during a look

What was wrong: a turn's last call written while the watcher looks made it
skip the move (`the cache is cold already`), and the pane lost the move. The
same order in this item's `turn` line gave it the context of the call before.

Root cause: the look read what the last call tells (`CacheExpiry`, the
context), then asked whether that call is written (`LastCallWritten`): a call
written between the two reads made an old answer count. Seen: the skip is 3 ms
after the line on which `TestHandoffLateCall` writes the call.

Escaped from: w-auto-handoff-at-200k-the-turn-s-own-call-and-draft-261130-2322

Failed before: the Stop hook's `--- FAIL: TestHandoffLateCall/tool (5.94s)`,
`timed out after 5s waiting for @agent_handoff_at`, log `skipped: the cache is
cold already`; the same code had passed in `make test` (`ok
tmux-agent/internal/contract 97.980s`). `TestCallWrittenDuringALook`: `armed
and fires at: " 1796137169", want "1 1796137169"`; `After:200000`, `want one
line with the context 30000`.

Decision: the guard is the watcher's two steps with an agent whose call comes
between two reads; no higher level controls that order.

User: asked to approve the entry and its check: "yes" (2026-12-01).

Checks:
- `go test ./tmux-agent/internal/agent -run TestCallWrittenDuringALook -v`
  prints `--- PASS: TestCallWrittenDuringALook`.
  pass, 2026-12-01, a5390ce

## Review

1. After a 5-hour reset an idle session tells its old 7-day percent alone, and
   `usage.jsonl` took it as news. Fixed: `@agent_usage` keeps a limit that is
   not told, and a reading is news only when it tells a limit that the pane,
   and the last line, did not. Test: `TestUsageLog/a_limit_dropped`.
2. A first turn that ended as needs-you (an alarm at its end) got its `turn`
   line only at the end of the second turn. Fixed: the agent's own state tells
   whether it waits in a turn. Test:
   `TestHandoffLog/a_turn_that_ends_as_needs-you`.

User: one `check-move.sh` run on the last code: "go on"; asked if the item
merges when it passes: "once we finish yes" (2026-12-01).

## Notes
