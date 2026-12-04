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

### spike: does a moved job fire in the new session?

`check-move.sh` already moves a cron (its Stop lists it in the new
session) and a held prompt and peer's message (since 2026-11-30). It never
sees a moved job fire: its cron is yearly. A wakeup goes as a one-shot
cron that tmux-agent writes, and no move has carried one.

Questions:

1. A one-shot cron due a few minutes after a move: does it fire in the
   new session, the old one, both, or neither?
2. A `/loop` wakeup due after a move: the same.
3. Does the loop go on in the new session after its wakeup fires?

Findings (a run on Claude Code 2.1.336, Haiku, a private tmux server,
2026-12-04; the script was a scratch copy of `check-move.sh`):

1. A one-shot cron made 5 min ahead (`46 4 4 12 *`) moved, and fired in
   the new session at 04:46:00; the old session got no fire.
2. A `/loop` wakeup (ScheduleWakeup, 240 s) moved as Claude Code lists it,
   `46 4 * * *` once, and fired in the new session at 04:46:01; the old
   session got none.
3. The loop goes on: the fired turn scheduled its next wakeup in the new
   session.
4. At that turn's end the pane got a false alarm: `handoff: scheduled jobs
   did not move: 2e05db78`, the wakeup that had just fired (bug below).
   The same run with the fix (04:49 to 04:54): both fired in the new
   session, the loop went on there, and no alarm.

User: "I think it worth to prove the problem first" (2026-12-04), after
the proposal of two feature entries that add these jobs to
`check-move.sh`.

### bug: a moved wakeup that fired raises the alarm that it did not move

What was wrong: after a move, the first turn end of the new session
flagged the pane needs-you, `handoff: scheduled jobs did not move: <id>`,
for a `/loop` wakeup that had fired there (spike finding 4). And a move
did not wait for a wakeup due within 2 min, as it does for a dated
one-shot, so one could fire into the old session during the move.

Root cause: `Job.due` reads a one-shot's time only from a full date
(minute, hour, day, month), because Claude Code lists a wakeup as a
one-shot with no day or month (`46 4 * * *`). For a wakeup `due` reports no
time, so `came` is never true. `jobsMissing` then names a wakeup that
fired as lost, and `jobsToMove` never waits for one.

Checks:

1. `go test ./tmux-agent/internal/agent -run 'TestJobsMissing|TestJobsToMove' -v`
   prints `--- PASS` for each test, and `ok`. Its new cases: a wakeup
   whose time came is not missing; a wakeup due in a minute makes the move
   wait; one due in 10 min, and one due after midnight, move; one that
   names no day and comes in 13 hours moves, and is missing if it does
   not come (review 1).
   pass, 2026-12-04, f89488a
   pass, 2026-12-04, 3cd943d (after review 1)

Failed before: `a wakeup in a minute: stay true, wait 0s; want false, 3m0s`
Failed before: `jobsMissing = "fired, due", want due`
Failed before: the spike's run: `handoff %0: alarm: scheduled jobs did not move: 2e05db78`

### feature: check-move.sh moves jobs that fire after the move

What changes: `check-move.sh` gets a last section on pane a: a one-shot
cron and a `/loop` wakeup, both due about 5 min ahead, then a move. It
checks that each fires in the new session, that the old one gets no fire,
and that the move raises no alarm once they fired. A run takes about 5 min
longer.

No Go test: only the real Claude Code fires its jobs; the contract tests
run a stub agent.

Checks:

1. `make build && tmux-agent/scripts/check-move.sh` prints
   `ok: the moved cron fired in the new session`,
   `ok: the moved wakeup fired in the new session`,
   `ok: the old session got no fire` and
   `ok: no alarm once the jobs fired`, and exits 0.
   pass, 2026-12-04, 1b4a740 (5 of 5 runs)
   pass, 2026-12-04, 3cd943d (after review 1, 1 run)

Failed before: the script before this entry, 2026-12-04: none of the four
lines (it exited 0 without them)

User: chose "Add it" when asked whether check-move.sh also runs this case
(2026-12-04).

### bug: a moved session resumed before its first prompt does not show the handoff

What was wrong: `check-move.sh` failed "a resumed session shows the
handoff" in 3 of 5 runs on 2026-12-04 (from the backlog), and again on
2026-12-04 13:59 in this item's run after the jobs section (`shown:`
empty: the screen, scrolled to its start, had no `tmux-agent auto-handoff`
header); the run before it passed. A user who restarts an agent (an
upgrade, tmux-revive) after a move and before its first prompt sees no
handoff in the session. Found: the fault is the script's, not
tmux-agent's; a resumed moved session does show the handoff (4 of 4
narrow runs of a move, `/exit` and a resume, 2026-12-04).

Root cause: the script resumed b with `--resume ""`, which opens Claude
Code's session picker, because its wait `moved_to` passed before the move
was over: it compares the `moved` log line's new session with the pane's
`@agent_session`, and in the `/resume` switch the pane has no session for
a moment (the old one ended, the new one not started) while the line is
not written yet, so both are empty. `new` was then empty, and `resumed`
passed on the empty session too. Now `moved_to` needs a session.

Failed before: run 3 of 3 of the script without its jobs section:
`FAILED: a resumed session shows the handoff`, then
`cp: cannot stat '…-src-b/.jsonl'` and a screen of `Resume session ❯ mv2930110-b`
Failed before: the script's `moved_to` with no session and no moved line:
`moved_to: passes with no moved line and no session`

Checks:

1. `make build && tmux-agent/scripts/check-move.sh` prints
   `ok: a resumed session shows the handoff`, in each of 5 runs.
   User: "5 runs" (2026-12-04)
   pass, 2026-12-04, 1b4a740 (5 of 5 runs, each exit 0)
   pass, 2026-12-04, 3cd943d (after review 1, 1 run; that fix is in the
   Go code, not on this path)

User: "take it here and find cause" (2026-12-04), when the check's exit
1 came from this bug.

## Review

Review 1 (on d6ae472):

1. real, fixed: the first fix read a one-shot that names no day as the
   one within 12 h of now, so one due more than 12 h ahead (a reminder
   for tomorrow, as a cron with no day) counted as past: the move left
   it out and raised no alarm (shown on the real Claude Code: main
   carried it, the branch did not). Now its time is its first from the
   moment the Stop listed it, which it had not reached then; guard
   `no day, in 13 hours` (red: `stay false, wait 0s; want true, 0s`) and
   `tomorrow` in `TestJobsMissingWakeup`.
2. Old tests: none changed in what they check; `TestJobsToMove` and
   `TestJobsMissing` pass the listing time, the same as now.

## Notes

User: "yes" to the merge (2026-12-04).
