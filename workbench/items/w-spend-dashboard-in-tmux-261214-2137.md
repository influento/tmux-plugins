# w-spend-dashboard-in-tmux-261214-2137 — Spend dashboard in tmux

## Why

The user's agents spend about $1,300 a week at list prices over two plans
(Claude, and Gemini through agy), and nothing shows where it goes or when a
plan runs out: the user finds out at the lockout (Claude ran out 3d8h before
its reset in the week to Dec 10; Gemini is on pace to run out on Dec 15). A
dashboard in tmux shows both agents in one screen, and each block ends with
the act its numbers call for, so it drives decisions, not reading. A live
mockup on real data: the HTML and text versions the user saw on 2026-12-14
(`/tmp/claude-1000/s/131095061831/scratchpad/dash/tdash.py`, the layout to follow, with its data in `tdata.json` beside it). tmux 3.9's images may later let it match
the HTML version; not part of this item.

User: "it should be useful to be used for some decisions" "it of course
should include all the agents we integrated, or otherwise we don't need it
at all" (2026-12-14). The text mockup: "lgtm". The proposal, with
tmux-plugins-agy's changes: "go on" (2026-12-14). The popup key: "not sure
yet what it could be so leave it to do and maybe suggest few alternative
options" (2026-12-14).

## Entries

### feature: agy's limit readings are saved

What changes: after an agy turn ends, the agy adapter runs `agy usage
--json` in the background (it boots a language server: about 2.3 s, 4
cores), never in a hook's path, at most once every 5 min across all agy
panes (one lock and stamp for the machine). Each group (Gemini; Claude and
GPT) goes to `usage.jsonl` as a reading with a `group`, its 5-hour and
weekly use and resets. A reading is written only when it differs from the
last one of the same agent and group, so the agents' readings can
interleave in one log.

Checks:

1. With a stand-in `agy` on PATH, an agy turn end writes a reading for
   each group to `usage.jsonl`, with its use and resets as the stand-in
   gives them.
2. A second agy turn end within 5 min, from the same or another pane,
   runs `agy usage` no more and writes nothing.
3. An `agy usage` that fails or hangs writes nothing, and the hook exits 0
   within its usual time.
4. Claude's readings and both agy groups, interleaved in one log, are
   written only when their own agent and group's values change.

### feature: `tmux-agent dashboard`

What changes: one screen, laid out as the text mockup: KPI tiles (spend per
agent; each plan's weekly and 5-hour use with its pace; the share of spend
at context over 300k; cache hit and what misses cost), then blocks 1
Runway, 2 Spend by day and repository, 3 Models and effort, 4 Cache by
repository, 5 Context size, 6–7 Workflow and keep-warm, 8 Sessions that
cost most. Both agents, from the tallies and readings that exist, and the
agy readings of the entry above. `--json` gives every number. Three
columns from 250 columns wide, two below. It redraws each minute and at a
resize; `1`/`7`/`3` pick 24h/7d/30d, `a` cycles all/Claude/agy, `q`
quits. agy's Claude and GPT group shows once it has use. A warning shows
when tokens have no price. Block 8's shares are of each agent's own plan.
Cold returns (6–7) are Claude's only, and the block says so.

The Act lines, one rule each; a block whose rule does not fire shows none:

| Block | Fires when | Act |
|---|---|---|
| 1 | a plan is projected to run out before its reset, 12 h or more into its window | runs out ~T, X h early: move ⟨live agents on it⟩ to ⟨the other plan⟩, only if that plan has room |
| 1 | the projection is 90–100%, 12 h or more into its window | on pace for N%: slow down |
| 1 | a plan's 5-hour use is over 80% before its reset | 5h at N%, resets at T |
| 2 | a repository is ≥40% of the period's spend and grew ≥25% against the previous period of the same length | ⟨repo⟩ is N% of the period, up M% |
| 3 | a model with ≥$10 of main-agent spend hits the cache under 90% on main-agent calls | ⟨model⟩ hits N%: its calls start cold |
| 4 | a repository with ≥$20 of spend pays ≥50% of it on misses | ⟨repo⟩ pays N% on misses |
| 5 | ≥50% of spend is in sessions whose p90 context is over 300k | Claude: compact or move earlier; agy: `/compact`, `/new`, or a lower auto-compact |
| 6–7 | cold returns are ≥10% of spend, or a repository's subagents are ≥30% of its spend | says which |
| 8 | a session is ≥10% of its agent's plan spend and ≥$25 | names it |

Checks (fixture tallies and readings of both agents, in a sandbox):

5. `--json` gives each block's values as the fixtures make them: spend per
   repository per agent, hit rates, context buckets, top sessions.
6. Runway: a reading of 57% at day 4.5 projects 88%; one of 93% at day
   6.3 projects running out at day 6.77, and its Act names the live agy
   agents and Claude as the plan with room; a reading 11 h into its window
   projects nothing.
7. Each Act rule of the table fires at its threshold, and not below it.
8. At 300×60 the screen has three columns and fits 60 rows; at 200 columns
   it has two.
9. Only a person can judge: in a popup, on the user's real data, it reads
   as the mockup did.

Outside: dotfiles binds a key that opens the dashboard in a popup. Proposed
`prefix u` (usage); if not, `prefix U`, `prefix B` (budget) or `prefix a`
(analytics). All four are free in dotfiles' tmux.conf and tmux's defaults.

## Review

## Notes

- Open from tmux-plugins-agy: whether Gemini 4 models have a higher price
  above 200k context, as Gemini 2.5 and 3 Pro do. If so, block 5 counts
  agy's large sessions too low. Check the pricing page; write a
  `Decision:` line.
- To the backlog at the end: agy's cold returns (no cache writes in agy;
  `idleReturn` needs another sign), and prices for agy's Claude and GPT
  models (today unpriced).
