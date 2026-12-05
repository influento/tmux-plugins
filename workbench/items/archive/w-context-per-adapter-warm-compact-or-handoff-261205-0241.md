# w-context-per-adapter-warm-compact-or-handoff-261205-0241 — Context per adapter: warm, compact or handoff

## Why

An agent's session keeps its context as long as it can, at the lowest
cost, chosen per adapter, as the spike
w-idle-sessions-warm-vs-handoff-vs-compact-261204-1303 found. An idle
session is kept warm (its prompt cache renewed by a ping that is then
rewound) for a short while, up to 24 h, instead of being handed off; the
panel shows how long, so that the user decides what to do with it. A
session that ends a turn at the compaction threshold (90%) compacts then,
between turns, with the adapter's own compaction (Claude Code's
`/compact`); an agent that works is left to its own. The handoff stays
for an agent with neither, and where the compaction fails.

User (2026-12-05): "lets do that"; keep warm instead of compact until the
threshold.

User (2026-12-05), on a full session: "we should call tmux-agent compact
(or pick namefor it) and it should check that agent is claude then use
claude code compact. at the end of the turn at 90%+ of context. … if agent
define his state as done/idle then we need to apply auto compact .
otherwise if it works we should let it continue to work and autocompact
will be called by claude code automatically … so that way we wont
interrupt agent in the middle of something even if its context is almost
full." The rest is a spike in the backlog.

User (2026-12-05), on the warm cap: "we could make it 24hours. but overall
the idea is that it should not happen. so ideally I need to keep session
warm for some short period but then I have to do smthj with that or finish
it. so it will be important to think on how to show it in sidebar because
seeing how long agent is idled and kept warm should force me to make a
decision".

User (2026-12-05): "I approve" (the Why, the four entries and their
checks).

## Entries

### feature: `tmux-agent compact` compacts a pane's agent its adapter's way

What changes: a new subcommand, `tmux-agent compact [PANE]` (the caller's
pane when none), for the user. For an adapter with its own compaction
(Claude Code: `/compact`), it types the command when the agent idles at an
empty input box (as a rename waits: no draft, no mode, no client's key in
the last 1 to 2 s), and waits until the compaction is done (Claude Code's
compact boundary in the transcript). For an adapter without one, it starts
the handoff move at once. Exit 0: compacted, or the move started. Exit 3:
the agent works, waits on the user, has a draft, or moves; nothing typed.
Exit 4: no agent runs in the pane. Exit 6: the compaction was typed and
did not end within `--timeout` (default 5 min). The agents' list of
commands (`agentCommands`) leaves it out: it is the user's.

Checks:

1. `go test ./tmux-agent/internal/contract -run TestCompactCommand`
   prints `ok`: in a pane whose stub Claude Code idles, `tmux-agent
   compact` types exactly `/compact` and exits 0 after the stub writes its
   compact boundary; with the stub working it exits 3 and nothing is
   typed; in a pane with no agent it exits 4.
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178
2. `go test ./tmux-agent/internal/agent -run TestCompactWithoutOwn` prints
   `ok`: for a fake adapter that hands off and has no compaction, compact
   writes a move record and types the handoff prompt.
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178

Failed before: `keep_test.go:110: exit 2: usage:` (idle), `keep_test.go:125:
exit 2 (usage:` (working), `keep_test.go:137: exit 2 (usage:` (no agent);
`agent/keep_test.go:146:16: undefined: readKeep`.

### feature: a session full at a turn's end compacts, not moves

What changes: with `@agent_handoff on`, at a real turn's end with a
context share of `@agent_handoff_full` (90) or more, the watcher of an
adapter with its own compaction compacts the session as `compact` does,
instead of a move. It does so only when the agent is done or idle: no
subagents, nested runs, background shell, and no question to the user. An
agent that works is left to its own compaction. It waits while a client
shows the pane, and skips at a 5-hour limit of 95%, as a full move does.
A compaction that is not done within `@agent_handoff_timeout` (5 min), or
that the agent refuses, starts the handoff move. Each compaction logs a
line in `handoffs.jsonl` (`compacted`, or `compact-failed` and why). An
adapter without its own compaction moves as today.

Checks:

1. `go test ./tmux-agent/internal/agent -run TestFullCompacts` prints
   `ok`: at a turn end with share 92 and the agent idle, `/compact` is
   typed and no move record is written; at share 89 nothing is typed;
   with a subagent running at 92 nothing is typed.
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178
2. `go test ./tmux-agent/internal/agent -run TestFullCompactFails`
   prints `ok`: a `/compact` with no compact boundary after the timeout
   starts the handoff move, and `handoffs.jsonl` gets a `compact-failed`
   line.
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178

Failed before: `agent/keep_test.go:146:16: undefined: readKeep` (the
package's new tests do not build on main).

Decision: a compaction that the agent refuses is seen only as one that
did not end in `@agent_handoff_timeout`; then the move starts.

Decision: after a compaction the session is kept warm like any idle one;
it compacts again only after a new turn ends full.

### feature: an idle Claude Code session is kept warm up to 24 h, not moved

What changes: with `@agent_handoff on`, at the time an idle move fires
today (`@agent_handoff_lead`, 3 min, before the cache goes cold; the same
waits and skips: a client shows the pane, the 5-hour limit, subagents,
nested runs, a background shell, a 5-minute cache, a context under
`@agent_handoff_min_tokens`), the watcher of an adapter that keeps warm
(Claude Code) types a ping (`Reply with only: ok`), waits for its answer,
rewinds it (`/rewind`, the ping, Restore conversation) and empties the
input box. The ping leaves the pane as it was: its flag, its age, an
unread done flag, a turn's asks; it sends no notification, no roster and
no prompt receipt, and does not disarm the pane. Pings go on until
`@agent_warm_for` (24h) after the last real turn's end; then the session
goes cold with its whole context. `send` holds its text while a ping is
under way, as during a move. A ping that cannot be rewound stops the
warming, with a label `↻ stopped: <why>`. Each ping logs a `warmed` line
in `handoffs.jsonl`. An adapter that does not keep warm moves as today.

Checks:

1. `go test ./tmux-agent/internal/contract -run TestWarmPing` prints
   `ok`: a stub Claude Code done and unread, its fire due, gets the ping,
   then `/rewind` and the restore, and an empty input box; its flag is
   still done and unread, `notify-send` got no call, and no move record
   is written.
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178
2. `go test ./tmux-agent/internal/agent -run TestWarmCap` prints `ok`:
   with the last real turn 23 h 50 min ago a ping is typed; 24 h 10 min
   ago none is.
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178
3. `go test ./tmux-agent/internal/contract -run TestWarmRewindFails`
   prints `ok`: a stub that shows no rewind menu gets no second ping, and
   the pane's label says `↻ stopped`.
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178
4. `go test ./tmux-agent/internal/contract -run TestSendDuringPing`
   prints `ok`: a `send` while the ping runs is held and typed after the
   rewind, and the agent answers it.
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178
5. The user, by hand, on a real Claude Code (the ban: no scripted
   session): with `@agent_handoff_lead 55m` set on one idle pane, the
   pane gets a ping about 5 min after its last turn, the session's
   history shows no ping afterwards, and the next real prompt's
   `cache_creation_input_tokens` stays under 1,000.
   2026-12-06, a876178, on Claude Code 2.1.337 (window warm-test, the
   user's prompts; `@agent_handoff_min_tokens 0`, its context was 69k):
   the ping came at 00:09:06, 5 min after the last turn, and its read hit
   the cache (69,779 read, 171 written); at 00:09:09 the screen showed the
   conversation end at the last real answer, no ping, and an empty input
   box. The next prompt's cache writes: not run yet.
   User (2026-12-06): "yeah I see it now. its good. merge" (the next
   prompt's cache writes left unchecked).

Failed before: `keep_test.go:42: timed out after 10s waiting for the line
Reply with only: ok` (TestWarmPing), `keep_test.go:68: timed out after 10s
waiting for the line /rewind` (TestWarmRewindFails), `keep_test.go:83:
timed out after 10s waiting for the ping taken` (TestSendDuringPing);
`agent/keep_test.go:146:16: undefined: readKeep` (TestWarmCap).

Old test: tmux-agent/internal/contract/handoff_test.go — its move tests set
`@agent_handoff move`, not `on`: with `on`, Claude Code's idle session is
now kept warm and a full one compacted, and only `move` still moves it.

Old test: tmux-agent/scripts/check-move.sh — sets `@agent_handoff move`, not
`on`, for the same reason.

Decision: `@agent_handoff move` moves every agent's session as before this
item; `on` keeps it the adapter's way.

Decision: Claude Code's answers (`read`, `send --wait`) leave out the
answer to the ping, which a rewind took back but its transcript keeps.

Decision: while a session is kept warm, the panel shows no `↻` time to a
move: the next fire is a ping, not a move.

Decision: the rewind's keys come from Claude Code 2.1.337's code (the
dialog titled Rewind, `❯` on the row under the cursor, Restore
conversation); no real screen was read, under the ban. Check 5 shows it.

### feature: the panel shows how long an agent has been kept warm

What changes: a warm agent's row shows that it is kept warm and since
when, so that the user decides about it: the proposal is `♨ 5h` on the
row's second line, Peach (#fab387) from 4 h, Red (#f38ba8) from 12 h, and
`cold` once the 24 h are over. A live demo settles the look before any
layout question.

Checks:

1. `go test ./tmux-agent/internal/attention -run TestRowWarm` prints
   `ok`: an idle agent warm for 5 h shows `♨  5h` on its second line; one
   never warmed shows none.
   User (2026-12-05): "Yes, change it" (the package that draws the rows,
   and the space after ♨).
   pass 2026-12-05 3e77756; pass 2026-12-05 a876178

2. The user, in a demo: a warm agent's row says plainly how long it has
   idled warm, and pushes a decision about it.
   User (2026-12-05): "Yes, keep ♨" (with a space, as ghostty draws ♨
   wide); colours "Keep"; after 24 h "♨ cold".

Failed before: `attention/pick_test.go:725:5: r.WarmSince undefined`.

## Review

Review 1 (2026-12-05, at 7b58d1c):

- Real, fixed: a prompt the user (or a job) typed while the ping ran was
  rewound out of the session with the ping. Cause: the watcher rewound to
  before the ping because the hook ignored every other prompt, so nothing
  told it that a later prompt would be dropped too. Now the hook marks the
  ping kept at any other prompt (`Kept`), and the watcher ends it without
  a rewind. Shown red, then green, by `TestUserPromptDuringPing` (contract):
  `rewound after the user's prompt: lines ["hello" "Reply with only: ok"
  "my question" "/rewind"]`.
- Old tests: the reviewer found no wrong change (4 right).
- Not run by the reviewer: real Claude Code (the ban).

## Notes

From the backlog (the user, 2026-12-05: "for tmux-agents we need to have
some layer over compactions. so for each agent we use separate thing. like
adapter. and for claude we use built in compact. so maybe for some other
agent we will use handoff"; "ye make it an item"):

- Auto-handoff becomes a layer over what each agent does with an idle or
  full session, chosen by its adapter.
- Claude Code: keep an idle session warm (rewound pings up to a cap, about
  a day) instead of a move, and use its built-in `/compact` when full.
- The handoff stays for an agent without its own compaction, or when
  `/compact` can't run (workshop's rewritten handoff skill).
- Found in w-idle-sessions-warm-vs-handoff-vs-compact-261204-1303:
  - warm is the cheapest for an idle session and works on Opus;
  - the rewritten handoff skill is on par with `/compact` (8 moves: live
    86% vs 79%, same wrong answers, about 4 points of noise), at about
    the same cost.
- Open:
  - does a scripted keepalive ping fit the consumer terms;
  - does a PreCompact hook fire for each `/compact`.
- The user's ban (2026-12-04): no headless or scripted Claude session in
  any form. Checks that need a real Claude Code run are the user's to run
  by hand, or through tmux-agent's own launcher.
