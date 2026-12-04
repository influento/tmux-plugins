# w-auto-handoff-an-idle-move-typed-into-a-pane-a-clie-261204-0101 — auto-handoff: an idle move typed into a pane a client shows

## Why

An idle move types "/handoff auto" and "/resume" into the pane; a user
who looks at the pane sees the session change under their eyes, and a key
they press meanwhile goes into the move. The full trigger waits while a
focused client shows the pane; the idle trigger looks at no client. On
2026-12-03 19:00:19 ts-go %353 moved idle while client /dev/pts/0 had it
as its current pane (attached, not focused).
User: "what new items you suggest?" then "go on with all 3" (2026-12-04)
User: "go on" (2026-12-04), to the Why, the entry and its five checks.

## Entries

### feature: a move waits while a client shows the pane

What changes: a client shows a pane when the pane is in the window that
the client shows, and no other pane of that window is zoomed; any
attached client counts, focused or not. When an idle move's time comes
while a client shows the pane, the move waits. It fires at the first look
at which no client shows the pane: when the pane loses the focus, or at a
look every 10 s. If the cache goes cold first, the move is skipped with
the reason `a client showed the pane until the cache went cold`. The full
trigger uses the same rule in place of a focused client's active pane.

Checks:

1. `go test ./tmux-agent/internal/contract -run TestHandoffShown/unfocused -v`
   prints `--- PASS`: a client that is attached without the focus shows
   the pane past the move's time; no `/handoff auto` is typed in 3 s;
   after the client goes to another window, the pane moves.
   pass, 2026-12-04, 2f46286 (rebased on main)
2. `go test ./tmux-agent/internal/contract -run TestHandoffShown/split -v`
   prints `--- PASS`: the client's active pane is the other pane of the
   agent pane's window; no `/handoff auto` is typed in 3 s; after the
   client goes to another window, the pane moves.
   pass, 2026-12-04, 2f46286 (rebased on main)
3. `go test ./tmux-agent/internal/contract -run TestHandoffShown/zoomed -v`
   prints `--- PASS`: the other pane of the window is zoomed in the
   client; the pane moves.
   pass, 2026-12-04, 2f46286 (rebased on main)
4. `go test ./tmux-agent/internal/contract -run TestHandoffShown/cold -v`
   prints `--- PASS`: the cache is cold while a client shows the pane;
   `handoffs.jsonl` has a skip with the reason `a client showed the pane
   until the cache went cold`, and no `/handoff auto` is typed.
   pass, 2026-12-04, 2f46286 (rebased on main)
5. `go test ./tmux-agent/internal/contract -run TestHandoffShown/full -v`
   prints `--- PASS`: the context share is at `@agent_handoff_full` and
   an attached client without the focus shows the pane; no `/handoff
   auto` is typed in 3 s; after the client goes to another window, the
   pane moves.
   pass, 2026-12-04, 2f46286 (rebased on main)

Failed before:
1. `handoffshown_test.go:49: timed out after 10s waiting for the log to say handoff %0: waits: a client shows the pane`
2. `handoffshown_test.go:56: timed out after 10s waiting for the log to say handoff %0: waits: a client shows the pane`
3. Passed before the change: a pane behind a zoom was free to move then too.
4. `handoffshown_test.go:71: timed out after 10s waiting for the log to say handoff %0: skipped: a client showed the pane until the cache went cold`
5. `handoffshown_test.go:81: timed out after 10s waiting for the log to say handoff %0: waits: a client shows the pane`

Decision: the tests make the watcher look after the client leaves
(`renamed`, as the pane-focus-out hook does); the look every 10 s that
finds a client gone without a hook (another window of an unfocused
client, a detach) has no test: it would wait 10 s.

## Review

Review 1 (04f70e8): no real bug.

- Edge, not fixed: a move that waited for a client fires at the first look
  after the client leaves, which can be seconds before the cache goes cold
  (reviewer: typed 1.84 s before). A handoff turn that then misses the
  cache costs what the old session's next prompt would cost anyway, cold,
  and the move still leaves a small session.

User: "merge" (2026-12-04), to the final message: the zoomed check kept as
a guard, the review's edge left as it is, and the merge.

## Notes

User (2026-12-04), on three questions: which clients hold a move back:
"Any attached (Recommended)"; when the move's time comes while one shows
the pane: "Wait (Recommended)"; what counts as showing the pane: "On its
screen (Recommended)".
