# w-auto-handoff-at-200k-the-turn-s-own-call-and-draft-261130-2322 — auto-handoff at 200k+: the turn's own call, and drafts in braces

## Why

A session that comes back cold at 200k+ tokens pays about $1.5 to $2.5 to
read itself again. Auto-handoff is there to prevent that. In a measurement
on 2026-12-01 (five real sessions of 214k to 332k, copied, moved live), one
of the five was skipped, and the drafts that a handoff named were not
kept. In the user's transcripts (32 days, 120k+), 32 of 205 cold returns
and 9 of 44 returns after 50 to 60 minutes were answered in one model call;
these are the turns that can meet the first bug. 5 of the 11 handoffs that
named a scratchpad path named it with braces.

User: "ye I approve why" (2026-12-01). Asked about both entries, their checks
and the old test's change, the user picked "Both, start it" (2026-12-01).

## Entries

### bug: the turn's own model call is not in the transcript yet

What was wrong: Claude Code runs the Stop hooks before it writes the
turn's last call. A look in that moment reads an earlier turn's call as the
last one. After a cold return the move is skipped ("the cache is cold
already") and the pane is disarmed, so the session goes cold again. After
50 to 60 minutes the handoff is typed right after the user's turn.

Root cause: `armed` takes the last call in the transcript for the turn's,
whatever came to the agent after it. Now a look waits until the transcript
holds a call after every user row from before the turn's end
(`LastCallWritten`, the end in `@agent_turn_ended`); the write of the call
looks again. In the user's transcripts, 7,747 of 7,748 turn ends have such a
call. Real Claude Code 2.1.333 (2026-12-01): at the Stop of a prompt and of a
`!` turn the user's rows are written, the call is not.

Checks:
- After a turn of one call whose row comes after the turn's end, on a
  session whose call before is 2 hours old: no "skipped" in the log, the
  pane stays armed, and the panel's time is lead before the new call's
  hour. `go test ./tmux-agent/internal/contract -run 'TestHandoffLateCall/cold' -v`
  prints `--- PASS: TestHandoffLateCall/cold`.
  pass, 2026-12-01, 260a042
- The same with a call before that is 55 minutes old and a lead of 10m:
  nothing is typed. `go test ./tmux-agent/internal/contract -run
  'TestHandoffLateCall/warm' -v` prints `--- PASS: TestHandoffLateCall/warm`.
  pass, 2026-12-01, 260a042
- The first case with a `! command` in place of the prompt (review 1,
  finding 1). `go test ./tmux-agent/internal/contract -run
  'TestHandoffLateCall/bash' -v` prints `--- PASS: TestHandoffLateCall/bash`.
  pass, 2026-12-01, 260a042

User: "approve 1's new check, 3 and 4; merge" (2026-12-01).

Old test: tmux-agent/internal/contract/launcher_test.go — the stub agent, no
test: it learns a turn whose call is written later and a `! command`. Its one
code line that changes skips the call for the line `turn-late`.

Failed before, bash (at the review's commit): `handoff %0: skipped: the cache
is cold already`.

Decision: the old test TestHandoffSkips "a cold cache", whose change the user
approved, needs none: the rows' order tells, not their times.

Failed before (throwaway clone, 2026-12-01): `handoff %0: skipped: the cache
is cold already`; `handoff %0: typed "/handoff auto"`.

### bug: drafts named with braces are not kept

What was wrong: a handoff that names drafts as `<scratchpad>/{a.sh,b.sh}`
keeps none of them, and one named `<scratchpad>/x{1,2}.sh` is read as the
file `x`. The handoff still says that they are kept.

Root cause: `scratchPath` ends a path at a brace. Now it takes braces in, and
`SpellPaths` writes each path out in full before the files are copied, so
that each is then named by its kept path.

Checks:
- A handoff that names `<scratchpad>/{a.sh,b.sh}` and `<scratchpad>/x{1,2}.sh`
  keeps a.sh, b.sh, x1.sh and x2.sh in the session's handoff folder, and
  the new session's handoff names the kept paths. `go test
  ./tmux-agent/internal/contract -run TestHandoffBraces -v` prints
  `--- PASS: TestHandoffBraces`.
  pass, 2026-12-01, 260a042
- `go test ./tmux-agent/internal/agent/claude -run TestScratchFiles -v`
  prints `--- PASS: TestScratchFiles`, with a case for each of the two forms.
  pass, 2026-12-01, 260a042

Failed before (throwaway clone, 2026-12-01): `ScratchFiles` gave `[]` for the
first form and `[".../scratchpad/x"]` for the second.

Decision: what stays as it was written, and is not copied: a range
(`{1..3}`), braces in braces, a name with white space in it, and braces that
name more than 100 paths. None is in the user's handoffs. The new session is
told that they are not kept (last entry), but for braces in braces.

Outside: workshop's handoff skill could ask for one full path per draft.

### bug: a long tool run before the turn's last call

What was wrong: the bug of the first entry, inside one turn. A tool, a
permission prompt or a question that takes over 50 minutes lies between the
turn's last two calls; the call before it is after the prompt, so the
prompt's time does not tell it. In the user's transcripts (2,204 turns of
two calls or more at 120k+), 9 waited so: median 0.1 min, p90 0.7, p99 8.6,
worst 161 min (and one of 43 h).

Root cause: as in the first entry; the same change fixes it, as a tool's
result is a user row.

Checks:
- After a turn whose last call in the transcript is 2 hours old and comes
  after the prompt and before a tool's result: no "skipped" in the log, the
  pane stays armed, and the panel's time is lead before the hour of the call
  that comes then. `go test ./tmux-agent/internal/contract -run
  'TestHandoffLateCall/tool' -v` prints `--- PASS: TestHandoffLateCall/tool`.
  pass, 2026-12-01, 260a042

User: "approve 1's new check, 3 and 4; merge" (2026-12-01).

Failed before: `handoff %0: skipped: the cache is cold already`.

### bug: a handoff says that a draft is kept when it is not

What was wrong: a copy that fails, or a path in another session's scratchpad,
is at most a line in the log, while the block's text goes on naming the kept
path. Seen live (2026-12-01, relayed by the session tmux-plugins): the new
session answered with a kept path that did not exist. And: the path of a kept
file also replaces the start of a longer path that was not copied (review 1,
finding 2), and a draft named `context.json` or `block.json` is overwritten
by the files of the run that prepares the session.

Root cause: `saveHandoff` tells the new session nothing of what it did not
copy, replaces paths one by one as plain text, and gives that run its own
folder to write in. Now a section "Not kept" lists each scratchpad path that
was named and not copied, with the reason; the paths are replaced in one pass,
the longest that fits; and the run has the folder `prepare`.

Checks:
- A handoff names `out.json` with `out.jsonl` (over 1 MiB) in braces, a missing
  file, a folder, a range in braces, another session's file and
  `context.json`. The new session's text keeps the real path of each that was
  not copied and lists it under "Not kept", and `out.json` and `context.json`
  are kept as they were. `go test ./tmux-agent/internal/contract -run
  TestHandoffNotKept -v` prints `--- PASS: TestHandoffNotKept`.
  pass, 2026-12-01, 260a042

User: "approve 1's new check, 3 and 4; merge" (2026-12-01).

Failed before: `the handoff does not say what was not kept`; with only the
section in place, `kept context.json = "{\"hookSpecificOutput\":…`.

Old test: tmux-agent/internal/contract/handoff_test.go — TestHandoffCycle
compares the new session's whole text. Its handoff names a link and a file
over 1 MiB that are not copied, so the text now ends with "Not kept" and
these two.

Outside: workshop's handoff skill could say that the tool lists what it did
not keep.

## Review

Review 1 (2026-12-01, at ac8c194); the user chose both findings.
1. A `!` turn has no prompt hook, so the receipt did not tell its start: the
   first entry's bug stayed. Fixed: the rows tell (`LastCallWritten`); the
   receipt is not used any more. Check `bash`.
2. A kept path replaced the start of a longer, uncopied one. Fixed: one pass,
   the longest path first. Check `TestHandoffNotKept`.

## Notes
