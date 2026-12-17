# w-a-move-keeps-goal-and-loop-261217-2036 — a move keeps goal and loop

## Why

From the backlog:

A move and Claude Code's `/goal` and `/loop` (spike, then bug if lost):
a goal lives in its session (the transcript's `goal_status`
attachments), so the new session likely starts with none, and an unmet
goal stops being followed; the handoff carries it only as prose. Does
a move keep an unmet `/goal`, and a fixed-interval `/loop` (its
recurring cron fires in the new session)? If not, carry them, or skip
the move with a label. A dynamic `/loop` is kept: its wakeup moves and
fires in the new session, which goes on with it (`check-move.sh`, Claude
Code 2.1.336). Seen 2026-12-04: the coordinator's goal was met at 03:00, before
its move at 03:50, so nothing was lost that time.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

User: we need to go through bugs one by one and either solve them or remove. go through bugfix protocol. (2026-12-17)
User: on a session with an unmet /goal, ping and move wake the goal: "Skip it (Recommended)": no ping and no move while the goal is open, the panel says why (cold · goal open). (2026-12-17)

## Entries

### spike: does a move keep an unmet /goal and a fixed-interval /loop

Questions:

1. After an auto-handoff move on the real Claude Code, does the new
   session still follow an unmet `/goal`: does its next turn's end
   evaluate the goal (a `goal_status` row, or the goal's Stop hook
   feedback, in the new session's transcript)?
2. After a move, does the recurring cron of a fixed-interval `/loop`
   fire in the new session, and not in the old one?

If either is lost, the spike becomes a bug entry with its checks.

Findings (2026-12-17, Claude Code 2.1.352, Haiku, the installed
tmux-agent, one pane with the move's options set on it alone):

1. A goal lives in its session's transcript: each check writes a
   `goal_status` row (`met`, the condition, the evaluator's reason);
   `/goal clear` writes one with `met: true`. A `/resume` of the goal's
   own session brings it back (`◎ /goal active`, checks run again); a
   `/resume` of another session in the same process drops it (no check
   on the next turn). A move's new session has no `goal_status` row, so
   a move that got through would drop the goal.
2. No move gets through with an open goal. An unmet goal pauses after 9
   blocked turn ends (Claude Code's `CLAUDE_CODE_STOP_HOOK_BLOCK_CAP`),
   and any prompt wakes it. The handoff prompt woke it: the answer held
   the handoff block, then 9 goal checks went on with "Still waiting…",
   and the move stopped: `↻ stopped: the answer has no handoff block`.
3. A warm ping (the default keep for Claude Code) wakes an open goal the
   same way: "Reply with only: ok", then up to 9 goal checks, each a
   model call on the whole context in which the agent acts on the goal.
   The first ping stayed in the session (the goal's "Stop hook feedback"
   row read as a prompt after the ping); later ones were rewound, which
   takes back whatever the agent did in them from its context.
4. A fixed-interval `/loop` is kept: its recurring cron (`*/5 * * * *`)
   came in each move's carry row and fired at 23:24:55 in the session
   after two moves, not in the old one.

No real session met this yet: no move and no warm ping ran during an
unmet goal in the transcripts (the moves of 2026-12-04 and the pings of
the coordinator of 2026-12-05 came after the goal was met).

### bug: a warm ping or a move wakes an open /goal

What was wrong: on a Claude Code session with an unmet `/goal`, the
warm ping and the move each type a prompt, which wakes the goal: up to
9 goal checks follow, each a model call on the whole context in which
the agent acts on the goal. A ping's rewind then takes back what the
agent did; a move always stops (`the answer has no handoff block`).

Root cause: keepOrMove types a ping or a handoff prompt into any idle
session because nothing reads the session's goal, which Claude Code
keeps in its transcript (`goal_status` rows) and wakes at every prompt.

Checks (each on a Haiku agent that `PATH=$PWD/bin:$PATH tmux-agent start`
opens, with `/goal The user has said the word MANGO-DONE in a prompt…`
set and paused, and on its pane alone `@agent_handoff_lead 59m55s`,
`@agent_warm_min_tokens 0`, `@agent_handoff_min_tokens 0`):

1. With `@agent_handoff` unset, a turn's end types no ping:
   `grep 'keep %P\|handoff %P' ~/.local/state/tmux-agent/log` shows
   `handoff %P: skipped: a goal is open` and no `keep %P: typed`, and
   `@agent_warm` ends with `goal open`.
   Test: TestOpenGoalSkips/ping,_goal_open
   pass 2026-12-17, on 7e18311 with this item's change (dev build):
   `handoff %285: skipped: a goal is open`, `@agent_warm` `… goal open`
   pass 2026-12-17 after review, on 291e900: `handoff %287: skipped: a goal is open`
2. With `@agent_handoff move`, a turn's end types no handoff prompt: the
   log shows `handoff %P: skipped: a goal is open` and no
   `handoff %P: typed`.
   Test: TestOpenGoalSkips/move,_goal_open
   pass 2026-12-17, on 7e18311 with this item's change (dev build):
   `handoff %285: skipped: a goal is open`, the pane stayed in its session
   pass 2026-12-17 after review, on 291e900: `handoff %287: skipped: a goal is open`

Failed before:

- 1: `keep %284: typed "Reply with only: ok" (session …, context 24%)`,
  with the goal open (`◎ /goal paused`), then 9 goal checks
- 2: `handoff %284: typed "Use no tools. …"`, then
  `handoff %284: stopped: the answer has no handoff block`
- TestOpenGoalSkips: `warm-now typed`, `handoff-now typed`, `logged [], want a skip: a goal is open`

Decision: a full session with an open goal still compacts: `/compact`
types no prompt the goal's checks follow (not tried live).
Decision: the goal is not carried into a move's new session: no move
starts while it is open.

## Review

Review 1 (291e900): no findings. The reviewer checked GoalOpen against
the goal_status rows of 8 real transcripts (a goal paused after 9
checks reads as open) and the skip in keepOrMove; it did not run Claude
Code live, nor try whether /compact wakes a goal.

User: Merge and ship? "merge no ship" (2026-12-17)
User: "merge with main dont ship" (2026-12-17): squashed onto main by hand, as workbench merge --yes always ships; not pushed, not released.

## Notes
