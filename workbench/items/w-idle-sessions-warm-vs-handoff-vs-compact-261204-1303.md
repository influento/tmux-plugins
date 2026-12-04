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

Findings:

## Review

## Notes
