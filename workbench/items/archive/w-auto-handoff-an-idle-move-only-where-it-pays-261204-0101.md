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
User: approved the spike; the fix entries come from its findings, with their checks (2026-12-04)

## Entries

### spike: when an idle pane's next prompt comes, and which panes a move should leave alone

Questions:

1. On all the user's transcripts, each idle stretch where a move fires
   today (50 min without a call, context at least 120k, a 1-hour cache):
   the gap from the last call to the next prompt, by kind of pane (its
   prompts from the user, from another agent's `send`, from a background
   job, task notice or cron): median, p90, p99, worst, and the share that
   came in the 50 to 60 min window (a move loses), after it (a move pays),
   and never.
2. What each logged idle move cost against no move: the handoff turn and
   the new session's first cache write, against the old session's read or
   rewrite at the next prompt; and what the smaller context saves on the
   calls after it.
3. Does the move itself bring the next prompt (a held message, a moved
   job that fires, an answer to its notice)?
4. What can the watcher know at fire time that parts the moves that lose
   from those that pay, on the tails (the pane's recent prompt sources and
   their intervals, a cron or wakeup due before the cache goes cold, an
   owner waiting on `send --wait`, a background task that runs)?

Findings:

1. 574 stretches in 363 interactive sessions, 2026-10-29 to 2026-12-04
   (`/handoff` prompts and new sessions' handoff text are no next prompt;
   a moved session's next prompt is the new session's first; scratchpad
   sessions left out). Priced at list price, a move = the handoff turn
   (the old context read, 1.5k output) + a 50k write at the next prompt;
   no move = the old context read before cold, else written again. Gap in
   minutes from the last call, by the next prompt's source:

   | source            |   n | median | p90 |  p99 | worst | 50-60 (loses) | 60+ (pays) | never | net $ |
   | ----------------- | --: | -----: | --: | ---: | ----: | ------------: | ---------: | ----: | ----: |
   | typed             | 106 |    114 | 742 | 2734 |  2851 |            13 |         93 |       |   114 |
   | `send`            |  18 |    329 |1644 | 2460 |  2460 |             3 |         15 |       |    14 |
   | peer message      | 168 |    143 | 983 | 2647 |  3882 |            37 |        131 |       |   199 |
   | task notice       |  30 |     95 | 405 |  642 |   642 |             8 |         22 |       |    27 |
   | limit reset       |   7 |    163 | 220 |  220 |   220 |             0 |          7 |       |    15 |
   | none              | 241 |        |     |      |       |               |            |   241 |   -21 |
   | all               | 574 |    136 | 785 | 2647 |  3882 |     63 (11 %) |  270 (47 %) |  241 |   350 |

   By the session's kind (most prompts typed or not) and by its last 6 h
   (only typed, messaged, task notices) no kind nets below 0: messaged
   sessions lose most often (57 of 466) and pay most (+$301). A loser costs
   $0.2 to $0.5, a payer gains $0.8 to $2.5. Leaving a kind of pane alone
   gives up more than it saves.
2. The logged idle moves that kept their new session: 20 had a next
   prompt, 14 paid $21.49, 6 lost $1.74 (each $0.19 to $0.47), net
   +$19.75. All 6 losers' next prompt came 1 to 7 min after the move,
   before cold (4 from other agents, 2 typed). The smaller context saves
   another ~$0.04 a call after a move; with the next hour's calls the
   modelled net is +$636, not +$350.
3. Not shown either way: since moves exist, 6 of 35 stretches with a
   handoff typed got their next prompt in 50 to 60 min (17 %), against 11
   of 137 without (8 %) and 46 of 402 before moves (11 %); too few to tell.
4. Nothing in a pane's history parts losers from payers: a session that
   lost before loses at the same rate (19 of 146 against 44 of 428). What
   parts them is the lead: the losers' next prompts spread evenly over the
   10 min from fire to cold. Net over the 574, by lead: 10 min $350 (63
   losers), 5 min $364 (32), 3 min $370 (19), 2 min $378 (6), 1 min $379
   (2). The expiry counts from the last call's line, written when the
   answer ends; the request is earlier: median 3.4 s, p90 10 s, p99 33 s,
   p99.9 71 s, worst 644 s (24,772 calls). A lead shorter than that fires
   after the cache went cold.


### feature: an idle move fires 3 minutes before cold, the hour counted from the last call's request

What changes: `@agent_handoff_lead` defaults to 3m, not 10m. The Claude
adapter counts the cache's hour from the request of the last call that
wrote it (its `api-request` line before the call), else from the call's
line as before.

User: "3 minutes (Recommended)" (2026-12-04)

Checks:

1. `go test ./tmux-agent/internal/agent/claude -run TestCacheExpiryFromRequest`
   prints `ok`: a transcript whose last write's request is at 12:00:00
   and its line at 12:00:40 gives the expiry 13:00:00.
   pass 2026-12-04 45d6dfc
2. `go test ./tmux-agent/internal/agent -run TestIdleMoveDefaultLead`
   prints `ok`: with no lead set, a pane whose last call was requested at
   12:00:00 does not fire at 12:56:59 and fires at 12:57:00.
   pass 2026-12-04 45d6dfc

Failed before:

- `TestCacheExpiryFromRequest/the_request's_time: expiry = 2026-01-01 13:00:40 +0000 UTC true, want 2026-01-01T13:00:00Z`
- `TestIdleMoveDefaultLead: at 12:56:59: logged [{... What:skipped ... Why:the agent is gone}], want no fire yet`

Decision: a call with no api-request line before it (older Claude Code,
or a tail that cut it) counts from its own line, as before.

### feature: `tokens moves`: each move, stop and skip with what it cost against no move

What changes: `tmux-agent tokens moves [--since ...] --json` lists each
move or skip of `handoffs.jsonl`: time, pane, trigger, outcome and why,
context before and after, the minutes from the old session's last call to
the pane's next prompt, the handoff turn's cost, the new session's first
write, what no move would have cost, and the net. The table view is
decided with the user from the JSON. It takes over the backlog's "Before
and after a mark".

User: "Build it (Recommended)" (2026-12-04)

Checks:

1. `go test ./tmux-agent/internal/cli -run TestTokensMoves` prints `ok`:
   a fixture with an idle move whose next prompt came 55 min after the
   last call, one 90 min after, and a skip gives the first a net below $0,
   the second a net above $0 (the dollars from the fixture's tokens at
   list price), and the skip with its reason.
   pass 2026-12-04 45d6dfc
2. Person: the table view, from a run on the user's data.

Failed before:

- `TestTokensMoves: tokens [moves]: exit 2` (the usage: no such report)

User: on the table, 2026-12-04: full moves "Cost only, net apart"; skips
"One line per reason"; rows "Session title".
User: on the table's session column, 2026-12-04: "whats used for session
here? its definitely not its name. so basically it cannot be used as id".
It showed the tally's title, the first prompt cut short; it now shows the
session's name, the last `agent-name` line of its transcript, else the
first 8 of its id.
User: "merge" after the table with session names (2026-12-04): the table
check and the merge.

Decision: a full move shows its cost, no net: it pays by the smaller
context after it, which no single call shows. A stop or an undone move
costs its handoff turn and what the new session wrote, against nothing.
A move whose record is gone (or is of a later move of the session) is not
priced. Skip reasons count as one with their numbers left out.

## Review

Review 1 (on 8b6c067):

1. real, fixed: a session moved again after an undo or a stop keeps only
   its last move's record, so the earlier row's last call was the handoff
   turn's own and its gap ~50 min short (4 rows on the user's data). Now
   a row whose turn is not known has no last call and no gap.
2. real, fixed: a stopped or undone full move's cost went to "idle net",
   not "full cost"; the totals now split by trigger (on a copy with one
   stop made full: idle net $19.72 → $19.80, full cost $4.52 → $4.60).
   With it, a zero-cost row shows `$0.00`, not `$-0.00`.
3. CacheExpiry and the 3m lead: no finding. `check-move.sh` on aed9382:
   the move fired and switched, then stopped at b's SendMessage to a: "2
   agents are named 'mv3834015-a'", the known fault of item
   w-auto-handoff-a-peer-s-message-to-a-moving-pane-fin; its undo and
   stop steps did not run.
4. Old tests: none changed or deleted.

## Notes
