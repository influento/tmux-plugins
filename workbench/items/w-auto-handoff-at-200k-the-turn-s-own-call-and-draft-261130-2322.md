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

Checks:
- After a turn of one call whose row comes after the turn's end, on a
  session whose call before is 2 hours old: no "skipped" in the log, the
  pane stays armed, and the panel's time is lead before the new call's
  hour. `go test ./tmux-agent/internal/contract -run 'TestHandoffLateCall/cold' -v`
  prints `--- PASS: TestHandoffLateCall/cold`.
- The same with a call before that is 55 minutes old and a lead of 10m:
  nothing is typed. `go test ./tmux-agent/internal/contract -run
  'TestHandoffLateCall/warm' -v` prints `--- PASS: TestHandoffLateCall/warm`.
Old test: tmux-agent/internal/contract/handoff_test.go — TestHandoffSkips
"a cold cache" makes the cache cold with a call from 2000 in a turn of now.
Such a call is now an earlier turn's, so the case puts the prompt back too.
It still expects "the cache is cold already".

Failed before (throwaway clone, 2026-12-01): `handoff %0: skipped: the cache
is cold already`; `handoff %0: typed "/handoff auto"`.

### bug: drafts named with braces are not kept

What was wrong: a handoff that names drafts as `<scratchpad>/{a.sh,b.sh}`
keeps none of them, and one named `<scratchpad>/x{1,2}.sh` is read as the
file `x`. The handoff still says that they are kept.

Checks:
- A handoff that names `<scratchpad>/{a.sh,b.sh}` and `<scratchpad>/x{1,2}.sh`
  keeps a.sh, b.sh, x1.sh and x2.sh in the session's handoff folder, and
  the new session's handoff names the kept paths. `go test
  ./tmux-agent/internal/contract -run TestHandoffBraces -v` prints
  `--- PASS: TestHandoffBraces`.
- `go test ./tmux-agent/internal/agent/claude -run TestScratchFiles -v`
  prints `--- PASS: TestScratchFiles`, with a case for each of the two forms.

Failed before (throwaway clone, 2026-12-01): `ScratchFiles` gave `[]` for the
first form and `[".../scratchpad/x"]` for the second.

Outside: workshop's handoff skill could ask for one full path per draft.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
