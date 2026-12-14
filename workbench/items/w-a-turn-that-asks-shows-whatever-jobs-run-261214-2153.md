# w-a-turn-that-asks-shows-whatever-jobs-run-261214-2153 — A turn that asks shows ?, whatever jobs run

## Why

If an agent's turn ends with a question for the user, the panel, the window
list and the status line show ?, even while its background jobs run. A
background job is not a fourth state: it can run while the agent works (●),
is free for input (✓) or asks (?), so it shows as a label on the panel row,
never as the flag. Seen on 2026-12-14: an agent asked "Do you approve these
rules and checks?" while an 8-hour capture loop of its own ran in a
background shell. The pane showed ⧗ "waiting on a task", and the user did
not see the question.

User: "why we cannot have both? ... if agents asks something on turn end
we have to display question mark" "is that icon for background job deserves
to be in status at all btw? ... background job in theory can be running in
all 3 states" (2026-12-14). The text mock of the panel, window list and
status line, the entries and their checks: "ok lgtm go on" (2026-12-14).

## Entries

### bug: a background job hides the turn's real state

What was wrong: a turn that ends while the agent awaits background work
(`Event.Awaits`) is flagged working with `Awaits` (⧗, "waiting on a task"),
and its asks are dropped. The pane shows ⧗ in the window list, the panel's
flag column and the status line counts, for as long as the job runs (hours
for a polling loop), and a question the turn asked never shows or
notifies.

Root cause: `tmux-agent/internal/agent/hook.go` (the turn's end, about line
870): with `ev.Awaits` the turn is held (`heldTasks`) and `optAsks` is set
to "", on the assumption that the job ends soon and the next turn carries
the asks.

What changes: the turn's end flags done, or needs-you with its asks, as a
turn with no job does, whatever jobs run. ⧗ leaves the flag, the window
list, the status line counts, and the panel's by-state view (its "Waiting
on a task" group goes; such agents are under Done or Needs you). The
panel's row gets a label on its second line, `⧗ N job` (`⧗ 1 job`, the
count of running jobs), in Yellow (#f9e2af), while the jobs run. Inside
tmux-agent a turn held by tasks stays as it is where nobody sees it (e.g.
`send --wait` and its answer).

Checks:

1. (test) A turn ends with no asks while one background job runs: the
   pane flags done, the status line counts it under ✓ and not under ⧗, and
   the panel row's second line has `⧗ 1 job`.
2. (test) A turn ends with a Needs-you section while one background job
   runs: the pane flags needs-you with the reason `<n> asks: <first
   point>`, and it notifies.
3. (test) The job ends and wakes the agent: the pane shows working. When
   that turn ends with no job left, the `⧗` label is gone.
4. (you judge) On a demo server, an agent with a background loop shows ✓,
   then ? when it asks, in the window list, the status line and the panel,
   with `⧗ 1 job` under its row in the panel.

### feature: a question in plain prose counts as an ask

What changes: a turn's last message with no Needs-you section asks the
user when its last paragraph, outside code fences, ends with `?`. The pane
flags needs-you with that sentence as the reason. A Needs-you section, a
blocked tool call and `workbench summary` keep their own reasons and come
first.

Checks:

1. (test) A turn whose answer ends "Do you approve these rules and
   checks?" flags needs-you with that sentence as the reason.
2. (test) A turn whose answer's last paragraph has no `?` (a `?` only in
   an earlier paragraph or in a code fence) flags done.
3. (you judge) On the same demo server, a stub agent that asks in prose
   while a background loop runs shows ? in the panel and the status line,
   and sends a notification.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
