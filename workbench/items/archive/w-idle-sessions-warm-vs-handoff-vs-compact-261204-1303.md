# w-idle-sessions-warm-vs-handoff-vs-compact-261204-1303 — idle sessions: warm vs handoff vs compact

## Why

Decide, on the user's real sessions, what an idle session gets: kept
warm, handed off, or left to compaction, by what each costs and how well
the agent reasons after it. The proposal under test: keep an idle session
warm with a cheap prompt about every 55 min, each one replacing the one
before it (as a rewind does), and keep auto-handoff only for where
compaction would come (a context share of about 90–95%), as the claim is
that a handoff costs less and reasons better than a compaction.

User: "with those corrections I agree on that spike. it all could be one
single big spike" — warm from the interactive session, not from outside
it; `claude -p` is banned (2026-12-04).

## Entries

### spike: warm vs handoff vs compact

Questions:

1. Cost: for each logged move (`handoffs.jsonl`), what did the new session
   cost over the turns after it, against the old session kept warm over the
   same time and turns, and against a compaction at its limit? Median, p90,
   p99 and worst. What does keeping warm cost over 24 h at the real contexts?
2. Quality: at a real move, fork the old session (kept, interactive) and a
   compacted copy beside the handed-off one; give all three the user's next
   real prompt and compare the answers blind (the user, and a judge model).
   How many pairs show a difference, and what kind of loss shows up?
3. Warm in the session: does a prompt typed into the interactive session
   renew its cache (reads about the context, writes little)? Can the next
   warm prompt replace the one before it (Claude Code's rewind, double Esc),
   so the session keeps no warm turns, and can tmux-agent drive that
   reliably? Does the user's next real prompt then still read the cache?
4. Idle compaction: what Claude Code's `idleCompaction` does (2.1.336:
   "compacting a long conversation while the session is idle, or before
   your first message when you resume one whose prompt cache has expired";
   off in the user's settings), what it costs, and how it compares with a
   handoff and with keeping warm.
5. Subagents: their cache lasts 5 min (6,498 of 6,503 writes, 7 days). How
   often does one go cold within its run (a long tool call), and what do
   the rewrites cost?

6. Can a handoff beat the built-in `/compact` on relevant facts? Per move,
   20–30 questions written from the whole old session before any arm
   runs, each marked live (open work, in flight, decisions in force,
   numbers the next steps need), closed (known to have existed, closed,
   its outcome in a line) or in the repo (found by reading it). Arms
   answer with read-only tools in a clone at the move's commit. Score
   per kind, count wrong answers (a closed thing as open or the reverse
   first) and the context size. Improve v2 until live ≥ 90% (95%
   wanted), closed ≥ 90%, no wrong answers; then check on about 15 new
   moves. A margin over `/compact` that is marginal means the built-in
   `/compact` is used.

   User: "I do. the main thing we need to remember is that the goal is to
   find out if we can beat compact. if its marginal then there is no
   reason to not use built in compact." Keepalive under the terms: "I
   guess" (2026-12-04).

   User: chose the offline test on 20 moves in parallel over a live A/B,
   and the bar: v2 knows at least 10 points more of the live facts, with
   no more wrong answers (2026-12-04).

Findings:

All dollars are list prices (Opus 5.5: write 1h $8/M, read $0.20/M, output
$20/M). The user's plan pays none of them, but the 5-hour limit counts the
same tokens.

1. Cost. Data: 49 moves in `handoffs.jsonl` (36 idle, 13 full), 37 of them
   with calls after the move. Each move is costed over the new session's
   calls until its next move or 24 h, with three alternatives replayed on
   the same calls at the same times. Warm: the old context, kept with a
   prompt every 55 min, rewound. Cold: no move, so the context is written
   again after each gap over an hour. Compaction: what happens at the 367k
   limit.
   - Idle moves (n=25): move median $3.15, p90 $11.32, worst $36.06. Warm
     median $4.38, p90 $12.46, worst $34.42. Cold median $7.82, p90
     $14.79, worst $35.94. Totals: $144, $170, $214. The move is cheaper
     than warm in 21 of the 25. Per move, move − warm: median −$0.84, p90
     +$0.02, worst +$1.65.
   - The move beats warm because the context after it is smaller (median
     59k, p90 77k, worst 91k, against 130–320k). That makes every later
     call cheaper ($26 of the gap), and it is the same effect as an early
     compaction. Warm against cold, the cache alone is worth $44.
   - Full moves (n=12, the handoff at about 330k): total $93. Going on
     to the limit and handing off there: $100. Compaction at the limit:
     $115 warm, $126 cold.
   - At the switch, a full handoff costs median $0.39 (p90 $0.48, worst
     $0.53): the turn $0.11, the new session's write $0.27. It leaves 59k.
     A real auto-compaction (95 of them; pre median 368k) costs its first
     call after it, median $0.71 (p90 $1.43, worst $2.10), and leaves 109k
     (p90 121k, worst 290k). Add its summary call, which no transcript
     holds: about $0.17 (it reads 367k and writes a summary of about 16k
     characters). 90 of the 95 summaries were computed ahead, in the
     background.
   - 24 h warm on Opus: $0.30 a day at 50k, $0.56 at 100k, $1.08 at 200k,
     $1.61 at 300k, $1.96 at 367k. One cold rewrite at 200k ($1.56) pays
     for 38 warm prompts, about 35 h.
   - Over 14 days, interactive sessions came back after more than an hour
     296 times. The gap: median 2.6 h, p90 16.4 h, p99 44 h, worst 64.7 h.
     The context: median 219k, p90 327k. The rewrites cost $528. Warm with
     a 12 h cap: $148 on those returns, plus up to $138 on 283 sessions
     that never came back. With a 24 h cap: $107, plus up to $287. Those
     two are upper bounds: they include sessions that ended (/exit,
     /clear, a closed window). Warming the 13 live sessions of right now
     costs $6.19 a day.
2. Quality: 5 real moves (3 idle, 2 full), each with the user's real next
   prompt ("wher we are at", "what are results", "sum it up", and one
   comment on results). There were three arms per move, all copies of the
   real transcripts:
   - kept: the old session, cut before its `/handoff`;
   - compacted: the same copy after `/compact`;
   - handoff: the new session, cut before its first prompt.
   A judge model scored all 15 answers blind against the old session's
   last answers (1–5, how well each serves the prompt).
   - Totals: kept 22, compacted 22, handoff 18. Handoff was last or tied
     for last in 4 of the 5.
   - One difference was material, in an idle move: the handoff answer
     said a drafted file was lost and had to be redone. The kept and
     compacted answers gave its path.
   - In one full move, the handoff answer dropped the measured speed-up
     (8.5×) and gave the measurement to the wrong round.
   - The loss that showed up most was numbers and supporting detail, not
     open questions or done states. No arm got the main item's done/open
     state wrong.
   - So the claim that a handoff reasons better than a compaction does
     not hold on these 5. Both answer about as well as the kept session,
     and the handoff loses a little more.
   - Cost of the arm's answer turn: kept $1.46–2.51 (its whole context
     written cold), compacted $0.15–0.44 (plus the compaction call, which
     no transcript holds), handoff $0.07–0.27.
3. Warm in the session (Haiku 5.5, a private tmux server; the cache is
   one API mechanism for all models, but this ran on Haiku only):
   - A typed prompt renews the cache. At 55 min, "Reply with only: ok" read
     the whole context (67,434 tokens) and wrote 311.
   - Rewind removes it. Esc Esc opens Rewind; pick the ping, then "Restore
     conversation". The next prompt's parent is the last real turn. Three
     pings in a row each replaced the one before.
   - After a rewind, the ping's text is back in the input box, and vim mode
     is in normal mode. C-c clears the box (on an empty box C-c means
     "again to exit"). A driver must read the screen at each step: blind
     Escapes can cancel the menu.
   - Ping 2 at 110 min read 67,745 and wrote 0. The real prompt at 115 min
     read 67,434 and wrote 326, its parent the last real turn. The control,
     with no pings, wrote its 45k conversation again.
4. Idle compaction (Claude Code 2.1.336, Linux):
   - From the binary: a timer at 90% of the cache's hour (54 min) compacts
     an idle session whose cache is warm and whose context is at least
     `CLAUDE_CODE_IDLE_COMPACT_MIN_TOKENS` (default 150k–200k). It fires
     once per last request, and it keeps no cache warm. Its gain is that
     the next prompt writes the compacted context (about 109k), not the
     old one.
   - Measured: it did not fire at 159k, neither as the default nor with
     `CLAUDE_CODE_SLEEP_COMPACT=1`. The prompt at 66 min wrote 137k again.
     Issue #109382 says it stopped on the Linux CLI on Nov 11, and
     `CLAUDE_CODE_SLEEP_COMPACT` arms only for remote hosts. We cannot
     rely on it.
   - What a compaction does (binary, docs, a real transcript):
     - It appends a boundary with no parent, then the summary as a user
       message, the recently edited files re-read, the skills, and the
       latest messages kept verbatim. The file keeps all history; requests
       send only what comes after the boundary.
     - The summary has 9 sections, ALL user messages among them, about
       800 words plus verbatim text, and a pointer to the full transcript.
       Our /handoff aims for about 1,000 characters.
   - Cost: the summary call measured $1.24 cold on Opus (279k of
     uncached input, 5.9k output), about $0.18 warm. With the next
     message's write, about $0.90 warm; the handoff is $0.39.
   - Idle cost at 220k, for a return after a few hours: warm $0.13–0.33;
     a compaction at 54 min about $1.05; cold $1.76. Warm costs about $0.045
     an idle hour, so a warm compaction is cheaper only past about 23 h idle.
5. Subagents (all 499 runs, 30 days, 9,601 gaps between calls). No run
   went cold inside its own work: the one gap over 5 min with no message
   in it (5.2 min) wrote only 2.6k and still read its prefix. Each of the
   other 28 cold calls came after a message that continued a stopped
   subagent more than 5 min later (gap median 8 min, p90 30 min, worst
   2.4 h). Together the 29 cost $20.26 more than reading would have, 3.5%
   of the subagents' $580 (median $0.70, worst $1.44 each).
6. Warm on Opus, from the user's own transcripts: 9 times a call came
   42–59 min after the one before it and the next 70–107 min after that
   first one. All 9 read their whole context (108–298k) and wrote at most
   5k, so a read renews the hour on Opus too. Of 112 gaps of 62–120 min
   with no call between, 7 read from the cache.
   Measured on Opus 5.5 too (the Q3 setup, 59k context): rewound pings at
   55 and 110 min each read 59k and wrote at most 132 tokens ($0.012 each);
   the real prompt at 117 min read 59,268 and wrote 147, its parent the
   last real turn. The control wrote 33k again (its 26k system prefix is
   shared with other sessions and stayed warm).
7. Pilot, the same 5 moves, two more arms (a second judge, blind, against
   the old session's last 40,000 characters, with a fact list per case):
   - handoff v2 (`workshop-handoff`'s prompt, about 3,000 characters with
     numbers and every file written; the tool then adds the user's messages
     and the last 3 exchanges verbatim, 10–17k characters in all);
   - `/compact` with instructions (keep numbers with their round, files with
     paths, commands, open asks, all user messages).
   - Score / facts recalled / wrong facts: handoff v2 23 / 86% / 0;
     `/compact` 20 / 79% / 4; `/compact` with instructions 19 / 75% / 4;
     kept 18 / 56% / 1; handoff 14 / 41% / 0.
   - Recall follows answer length (kept answers tersely, as one that
     assumes the user remembers). Wrong facts do not. v2's verbatim tail
     matches the judge's reference. This judge did not flag the "file
     lost" answer the first one did: 5 cases and one judge are too few.
   - At the switch, priced warm: v2 about $0.50 (its turn $0.08–0.16, the
     new 40–53k written), `/compact` with instructions about $0.60 (the
     summary call about $0.18, 50–59k written).
8. Research (`compact-research`, sources read; claims of issue reporters
   marked so):
   - A cache read refreshes the cache (Anthropic's prompt-caching page).
     Claude Code has a hidden 30-s `cache_touch` keepalive behind a server
     flag, off here (issues #102338, #112940).
   - Keeping warm by script: the consumer terms forbid "automated or
     non-human means … bot, script" except through an API key or where
     permitted. Whether a keepalive ping counts is not stated, nor how
     cache reads count toward the 5-hour and weekly limits.
   - Idle compaction: docs say 200k default, 100k minimum, PreCompact
     `auto` fires for it. Issues: off on the Linux CLI since Nov 11
     (#109382), never again after `--resume` (#113174), skipped near any
     usage warning.
   - PreCompact's stdout becomes the summary's instructions for manual,
     auto and idle compactions (up to 10,000 characters).
   - Amp: Handoff (Oct 2025) back to auto-compaction (May 2026): users
     complained; no numbers.
   - Measured losses: deja-vu (43 compactions) kept 9.8% of paths, 1.9% of
     numbers; Compact-Bench (arXiv 2610.31710): Claude Code's prompt kept
     15% of recurring details, mechanical extraction 79%; arXiv 2611.25673:
     summaries turn open issues into conclusions.
9. Question 6, first 10 of 20 moves (4 idle, 6 full; quiz and grading by
   the old session itself, 24 questions each; the other 10 timed out,
   most likely at the usage limit). Share right (partial as half):
   - `/compact`: live 92% (1 wrong), closed 88% (2 wrong), repo 92%.
   - v2: live 87% (0 wrong), closed 74% (2 wrong), repo 87%.
   - v2b (open/closed split, files listed): live 92% (1 wrong), closed
     86% (1 wrong), repo 84%.
   - So far no v2 clears the bar (+10 points live): v2b ties `/compact`.
     Data and scripts: the scratchpad's `q6/` (`report6.py`).
10. The rewritten handoff skill (workshop's SKILL.md, sha256 ea52570e…, an
   analysis pass, In force word for word, Closed as what → how → why →
   where, Files with what they hold), 2026-12-05, run with subagents only
   (the user: no scripted sessions): 8 moves (3 idle, 5 full), the stored
   quizzes and `/compact` answers, one fresh blind grader per move for all
   arms. A subagent wrote each handoff from the session as text (tool
   results cut at 8,000 characters), not in context.
   - `/compact`: live 79%, closed 80%, repo 92%, 4 wrong.
   - The skill's block alone: live 86%, closed 86%, repo 92%, 4 wrong.
   - With the verbatim tail (6 moves): live 85%, closed 86%, repo 89%, 3
     wrong: no gain over the block.
   - Repeats (m05, m06): 6 of 24 questions graded differently between
     two runs; the whole-quiz share moved 4 points. The skill is at least
     as good as `/compact`, not clearly better.
   - Of the 17 questions it lost to `/compact`: closed items dropped 6,
     rules paraphrased 3, file facts 3, numbers without context 2, other
     state 3.
   - Conclusion (the user, 2026-12-05): for Claude Code, built-in
     `/compact`; the handoff skill for other agents, or where `/compact`
     can't run. `/compact` with instructions did no better than plain
     `/compact` in the pilot, so it is not worth improving.
11. The skill with the five fixes (sha256 3070d5be…), 2026-12-05,
    workshop-handoff's bar, the user's yes: 4 moves (m02, m04, m05, m06),
    one new blind grader for `/compact`, the old block and the new.
    - `/compact` 85.5 of 96, 0 wrong; old block 83.5, 1 wrong; new block
      79.5, 0 wrong.
    - It won back 5 of the 13 questions the old block lost (bar: 7) and
      scored below the old block: 2 of 3 bars failed. The 4-point drop
      is within the noise; the fixes are not shown to help or hurt.
    - Cost: $13.47 at list prices for 12 subagent runs.

User: "my initial question … do we really need to auto-hand off each
session instead of keeping it warm? … the problem of auto-hand off is that
I miss the context of this session" — the cost of the work after a return
is not this question (2026-12-04).

User: keep warm instead of an idle handoff is likely right; built-in
compaction might be better, but we need to understand its nature; chose
"experiment first" over changing auto-handoff now (2026-12-04).

User: "I think that better judge is agent than me because handoff are written
for it first of all not for me"; merge waits (2026-12-04).

User: "its important not only to remember facts for handoff but also
remember only those which are still relevant … if some question was closed
already then its not needed to remember all its facts. but it may remember
the fact that there was such question and its closed. the rest could be
captured if needed from reading code/docs" (2026-12-04).

User: the q6 runs (interactive `claude` on Opus driven by scripts in
private tmux servers, about 6 sessions a move, up to 7 moves at once) used
up the whole 5-hour limit (44% at 19:54 to 100% at 20:01 UTC). A TUI that
a tmux server or script drives is `claude -p` under another name. From now
on: no headless or scripted Claude session in any form, and nothing on
Opus outside this session without the user's yes first (2026-12-04).

Decision: the quality arms ran with no tools (plan mode, every tool
denied, no hooks, no MCP servers), in a clone of the repository at the
move's commit. The live repositories have moved on, so a tool's read
would answer from today's state, not from what the context kept. (A first
run with read tools on showed this.)

## Review

Review skipped: "ye", 2026-12-04 (the branch changes only the item and
the backlog).

## Notes
