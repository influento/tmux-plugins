# w-analytics-of-techniques-and-the-biggest-spenders-261201-2255 — analytics of techniques and the biggest spenders

## Why

The user applies techniques to spend less of their agents' limits, and cannot
see what a technique changed, nor why the biggest spenders cost what they do.
After this item, `tmux-agent tokens` shows the user both. A spike finds first
what explains the cost. The user then chooses what `tokens` shows, and those
features get their entries in this item.

User: asked to approve the Why, the spike and its checks, and where the
results go: "go on" (2026-12-02).

## Entries

### spike: what explains the cost

What it is for: the user knows which causes make the biggest spenders
expensive, and which of them the user can change, before anything is built.

Questions:
1. Which measure of cost ranks spenders: list prices of the four kinds, tokens
   alone, or the percent of the limits in `usage.jsonl`? Does the first follow
   the last?
2. How much of the cost does each of these explain: session, role (interactive,
   subagent, `claude -p` run, review), model and effort, context per call, idle
   gap, cache miss reason, skill, tool result? For each: its share, and the
   median, p90, p99 and worst.
3. What do the fields counted in the backlog entry mean (`cache_miss_reason`,
   `attributionSkill`, `agent-setting`, `api-request*`, `cost-state`)? Which
   can a report rely on?
4. What did each technique with a mark change, and can so few days before and
   after tell a change from the normal spread of days?
5. Are workbench items of a comparable size, so that cost per item can compare
   before and after?

Checks:
- The spike's script and `tmux-agent tokens --json`, over the same closed
  days whose transcripts are all still there, print the same sum for each of
  fresh input, cache read and output.
  pass, 2026-12-02, 1288b15: the same on the 14 such days from 17 November to
  1 December. On 29 November `tokens` is higher by exactly the 26 sessions
  whose transcripts are deleted and whose tallies it keeps. On main: 7 of the
  15 days differ.
  User: asked to count the 14 equal days as passed, and to note the 29th:
  "Accept as passed" (2026-12-02).
- The script with the snapshot of the hand-made baseline prints the
  baseline's total.
  pass, 2026-12-02, 694c77b
- A person: the user reads the report, says which causes are clear, and
  chooses what `tokens` shows.
  User: chose "Spenders with reasons" and "Idle returns" (2026-12-02), not
  "Before and after a mark" nor "What fills the context". Asked if the
  causes are clear (long sessions with big contexts; idle returns; as an
  estimate own output and Bash results): "All clear" (2026-12-02).

Findings (17 November to 1 December; about 46,000 calls, 966 sessions; claims
to verify before an entry builds on them; amounts are in the local report):
1. List prices rank. Claude Code's own total per session (`cost-state`) agrees:
   median ratio 1.000, 800 of 942 sessions within 2 %. All transcripts are
   2.4 % under it: the side calls. Tokens alone rank otherwise (rank
   correlation 0.46). The limits do not confirm prices: the readings cover
   11 hours, the cost of a point varies 4 times, and
   `claude -p --no-session-persistence` uses the limits and leaves no
   transcript.
2. Cost is 37 % cache writes, 43 % cache reads, 20 % output. Interactive main
   agents 84 %, subagents 10.5 %, `claude -p` 3.9 %, reviews 1.1 %. Opus at
   high 82 %. The top 20 sessions are 43 %: long ones with a mean context of
   204k to 245k. Their cost follows calls (log correlation 0.91) and mean
   context (0.86), less idle rewrites (0.49) and subagents (0.30). What the
   tokens were (an estimate, split by characters): output 20 %, own earlier
   output carried along 19 %, Bash results 16 %, rewrites 14 % (idle over an
   hour 13 %, 271 times), base prefix 11 %, after a compaction 9 %, reminders
   5 %. Context per call: p50 164k, p90 311k, p99 359k. Calls at 200k and above
   are 55 % of the cost; reads above a context of 150k are 13 %. A skill label
   is on 12 %, none over 2.7 %.
3. `cache_miss_reason` says where two requests differ, not why a cache missed;
   `previous_message_not_found` (two thirds of the rows) tells nothing. The
   gap between calls finds the cause. `attributionSkill` (229 of 231 calls
   after a Skill use) and `agent-setting` can be relied on as labels.
   `api-request*` is one row per call and adds nothing. `cost-state` is right
   for a closed session, stale for a running one.
4. Nothing to compare yet: two marks, both on 1 December, and no completed
   move. A day's total has a standard deviation of 81 % of its mean, so five
   days each side tell only a change of over 102 %; idle rewrites 65 %, mean
   context 28 %.
5. No. Six items, a spread of 75 times, 3 % of all cost.

Decision: the repository is public, so the item holds only shares and
percentiles. The report with amounts and folder names, and the script's data,
stay in local files outside the repository.

Decision: in the spike, list prices are only weights, in its script and the
local report.

User: asked how the new reports rank spenders (weighted share, dollars at list
price, tokens only): "I think we can use both tokens amount price and weigthed
share" (2026-12-02).

### bug: `tokens` leaves out what a resumed subagent did

What was wrong: a subagent that its agent sends a message to after its end
goes on in the same files. `tokens` counted it up to its first end. 28
subagents of the closed days: 3.5M fresh and 44M cache read tokens.

Root cause: a complete record is never read again, whatever its files gained.

Checks:
- `go test ./tmux-agent/internal/cli -run TestTokensSubagentResumed -v` prints
  `--- PASS: TestTokensSubagentResumed`.
  pass, 2026-12-02, bdfe226
  User: asked to approve this check: "yes" (2026-12-02).

Failed before: `TestTokensSubagentResumed`: `fresh 1016, read 41100, output
505; want 1038, 41300, 512`

### bug: `tokens` counts a fork's parent call twice

What was wrong: a fork's history starts with its parent's call, which
`tokens` counted for the fork as well as for the parent.

Root cause: the reader counts every assistant line of a history.

Checks:
- `go test ./tmux-agent/internal/cli -run TestTokensFork -v` prints
  `--- PASS: TestTokensFork`.
  pass, 2026-12-02, bdfe226
  User: asked to approve this check: "yes" (2026-12-02).

Failed before: `TestTokensFork`: `fresh 1018, read 62100, output 605; want
1016, 41100, 505`

### bug: `tokens` leaves out subagents no hook told of

What was wrong: the subagents of a `claude -p` run (its hooks are dropped)
were in the report only after the next tmux-init.

Root cause: the report read the transcripts first, but not the subagents'
files.

Checks:
- `go test ./tmux-agent/internal/cli -run TestTokensReadsSubagents -v` prints
  `--- PASS: TestTokensReadsSubagents`.
  pass, 2026-12-02, bdfe226
  User: asked to approve this check: "yes" (2026-12-02).

Failed before: `TestTokensReadsSubagents`: `fresh 1005, read 41000, output
500; want 1016, 41100, 505`

### bug: `tokens` leaves out a workflow's subagents

What was wrong: a workflow's subagents have their files a folder deeper and
were in no report. Seen on 5 of 4 November.

Root cause: the reader lists only the files directly in `subagents`.

Checks:
- `go test ./tmux-agent/internal/cli -run TestTokensWorkflowSubagent -v` prints
  `--- PASS: TestTokensWorkflowSubagent`.
  pass, 2026-12-02, bdfe226
  User: asked to approve this check: "yes" (2026-12-02).

Failed before: `TestTokensWorkflowSubagent`: `fresh 1005, read 41000, output
500; want 1016, 41100, 505`

### feature: `tokens spenders`

What it is for: the user sees which sessions cost most and why, without
reading transcripts by hand.

What changes: `tmux-agent tokens spenders [--since] [--path] [--top]
[--json]`. One row per session with its subagents and the `claude -p` runs it
started: tokens by kind, dollars at list price, share of all; calls, mean and
p90 context of the main agent; the share of its cost that is reads, writes,
output, subagents and runs; idle returns: how many, tokens, dollars. The price
table lives in the code. A model without a price shows ? and is not in the
sum. Dollars are the list price of the tokens, not what the subscription pays.
Old tallies whose transcripts are gone show ? for calls and context. First all
fields in `--json`; then the user picks the table's columns on their data.

Checks:
1. `go test ./tmux-agent/internal/cli -run TestTokensSpenders -v` prints
   `--- PASS` (two sessions, one with a subagent and a run: every field, the
   order, an unpriced model).
   pass, 2026-12-02, bdfe226
2. `tokens spenders --json`, sum of dollars over 17 November to 1 December
   (days with all transcripts): equal to the spike's to the cent.
   pass, 2026-12-02, bdfe226: the same to four places, over those days
   without 29 November
3. `tokens spenders --json`, sum of tokens: equal to `tokens --json`.
   pass, 2026-12-02, bdfe226: each of the four kinds
4. A person: the user picks the table's columns, then reads it and says if it
   shows why the top sessions cost much.
   User: chose "All 13 columns" (2026-12-02). Then: "partially. I dont see
   there hit/missed cache and I guess it matters because price differs
   significantly for those. would be nice to have that stats for reads writes
   (at least like hitrate or smth). also not sure what outputs is versus
   writes" (2026-12-02). Added the hit rate column (cache reads of all input,
   as `tokens` has it).
   With it, asked if the table shows why the top sessions cost much: "yes"
   (2026-12-02).

Failed before: `TestTokensSpenders`: `tokens spenders` printed the usage,
exit 2.

Decision: a tally from before this entry whose transcript is gone does not
tell which cache writes last an hour. A main agent's count as an hour's (the
spike: 99.98 % are), a subagent's as five minutes' (all are).

Decision: reads, writes, output and the rest of the input are shares of the
whole row. The subagents' and the runs' shares cut the same cost another way;
a run's subagents count in runs. A row's idle returns are the session's and
its runs'; calls and context are the session's main agent's alone.

Decision: a call of Haiku with a context over 100k has a price of its own, so
the tally keeps those tokens apart.

User: asked to approve the entry and its checks: "Approve" (2026-12-02).

### feature: `tokens idle`

What it is for: the user sees what coming back to a cold session costs, and
whether auto-handoff lowers it.

What changes: `tmux-agent tokens idle [--since] [--by day|session] [--top]
[--json]`. An idle return is a main agent's call over an hour after the call
before it that wrote again at least 10 % (and 5k) of the context it had. Each:
time, session, gap, context, tokens written again, dollars. By day and by
session: count, tokens, dollars, share of the cost, and p50, p90, p99, worst of
one return. Not counted: a compaction or `/clear`, a call that read its context
from the cache, subagents.

Checks:
1. `go test ./tmux-agent/internal/cli -run TestTokensIdle -v` prints
   `--- PASS` (59 min and 61 min gaps, a warm return, a compaction, a
   subagent).
   pass, 2026-12-02, bdfe226
2. `tokens idle --json` over 17 November to 1 December: the same count and
   dollars as the spike's, for main agents.
   pass, 2026-12-02, bdfe226: each of the 269 returns, to the same dollars
3. A person: the user reads the table on their data and says if it is clear.
   User: "Clear" (2026-12-02).

Failed before: `TestTokensIdle`: `tokens idle` printed the usage, exit 2.

Decision: a share is of all that the day or the session cost, its subagents
too. A run is a session of its own here. A context under 70 % of the one
before counts as a compaction.

User: asked to approve the entry and its checks: "Approve" (2026-12-02).

## Review

Review 1 (2026-12-02):
- With `--since Nh` both reports counted an idle return in the first part-hour
  but not that hour's cost (shares over 100 %, an idle cost over the
  session's cost). Fixed: a return counts when its hour does, as the tallies
  keep cost by hour.
- The percentiles took the value one place above the nearest rank (p50 of two
  returns was the larger). Fixed: nearest rank, the least value that the
  share is at or below.

Final message (2026-12-02): the user asked to merge: "yes". Not added to the
backlog, lowering the cost of long sessions: "nah we take care about it in
separate agent session already".

## Notes
