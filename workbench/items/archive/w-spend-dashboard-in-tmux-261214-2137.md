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
   pass 2026-12-15 c33adb9 (TestAgyLimits)
2. A second agy turn end within 5 min, from the same or another pane,
   runs `agy usage` no more and writes nothing.
   pass 2026-12-15 c33adb9 (TestAgyLimits)
3. An `agy usage` that fails or hangs writes nothing, and the hook exits 0
   within its usual time.
   pass 2026-12-15 c33adb9 (TestAgyLimitsFail)
4. Claude's readings and both agy groups, interleaved in one log, are
   written only when their own agent and group's values change.
   pass 2026-12-15 c33adb9 (TestReadingsOfAgentsInterleave, TestReadingFarBack)

Failed before:
- 1, 2: `--- FAIL: TestAgyLimits (10.34s)` (waiting for two agy readings; the turn end asked agy nothing)
- 4: `log_test.go:93:47: unknown field Group in struct literal of type Reading`

Old test: tmux-agent/internal/store/log_test.go — TestRowsAfterACut read
the last row through lastRow, which only tests used once readings look
for their own agent and group's line; it reads through lastRowOf, matching
every row, and expects the same row.

Decision: check 3 could not fail before the change: no agy reading was
written at all. It guards the new background ask.

### bug: an agy turn's end could stay working

What was wrong: at an agy turn's end the pane could stay working, with
`agy` listed as a run of the turn, until the background `agy usage`
ended (about 2.3 s); seen as a flake of TestHookTmuxCallsAgy in a full
`make test` at load 39.
Root cause: the hook started `limits agy` below itself, so the `agy
usage` it ran was below the pane's agent; when it started before the
hook looked for the turn's runs, it counted as one and held the turn.
`limits` now waits for the hook to exit, as `closing` does.

Checks:
10. `go test -run TestAgyLimitsHoldNoTurn ./tmux-agent/internal/contract/`
    prints `ok`: an agy turn's end flags done with no runs while the agy
    usage it started runs.
    pass 2026-12-15 c33adb9
    User (2026-12-15), asked whether the check is the right proof: "Okay,
    yeah, we can then merge".

Failed before:
- 10: `after Stop the flag is "working" and the runs "agy"; want done and none`

Old test: tmux-agent/internal/contract/calls_test.go — the hooks' stand-in
agent answered `agy usage`, which an agy turn's end now starts, as a new
session: it sent a SessionStart hook into the pane and emptied the
transcript. It answers as agy does: slowly, with no hook.

### bug: scrolling with the wheel closed the dashboard

User (2026-12-15): "When I scroll down, at some point it just closes the
window."
What was wrong: a burst of wheel turns (6 or more at once on the user's
data) closed the dashboard, in a popup or a window alike.
Root cause: the keys were read 64 bytes at a time, and a mouse sequence
(12 bytes) that a read cut was split into keys there: its ESC alone was
the Esc key, which quits. A cut sequence now waits for the next read.
A scroll also no longer builds the dashboard again, only draws it.

Checks:
11. `go test -run TestSplitKeysAcrossReads ./tmux-agent/internal/cli/`
    prints `ok`: a sequence that a read cuts is one key.
    pass 2026-12-15 c33adb9
    User (2026-12-15), asked whether the check is the right proof: "Okay,
    yeah, we can then merge".

Failed before:
- 11: `keys ["j" "\x1b" "[" "<" "6" "5" ";" "5" "0" ";" "2" "0" "M" "q"], left ""; want j, the wheel, q and nothing left`

Decision: the wheel scrolls 3 lines a turn (TestDashboardWheel).

### bug: two event tests read the log before its line

User (2026-12-15): "On flaky tests, yeah, we either fix them or remove
them."
What was wrong: TestEventsTurn and TestEventsHeld failed in full `make
test` runs at load 39 and 14: the events log lacked the turn's done line,
or the typed line, though the turn had ended and the prompt was taken.
Root cause: each read the log once, as soon as it saw the outcome, but
the line is written after it: the flag's `wait-for` signal, which ends
`send --wait`, is in the same tmux command list as the flag, before
`onFlag` writes its line; `send.typed` is written once the agent took
the prompt.

Old test: tmux-agent/internal/contract/events_test.go — TestEventsTurn
and TestEventsHeld wait for the line they check, up to 10 s, instead of
reading the log once; what they expect of the lines is the same.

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
   pass 2026-12-15 c33adb9 (TestDashboardJSON)
6. Runway: a reading of 57% at day 4.5 projects 88%; one of 93% at day
   6.3 projects running out at day 6.77, and its Act names the live agy
   agents and Claude as the plan with room; a reading 11 h into its window
   projects nothing.
   pass 2026-12-15 c33adb9 (TestDashboardRunway)
7. Each Act rule of the table fires at its threshold, and not below it.
   pass 2026-12-15 c33adb9 (TestDashboardRules, TestDashboardRunwayRules)
8. At 300×60 the screen has three columns and fits 60 rows; at 200 columns
   it has two.
   pass 2026-12-15 c33adb9 (TestDashboardColumns)
9. Only a person can judge: in a popup, on the user's real data, it reads
   as the mockup did.
   User (2026-12-15): "it looks good" — but "I expect I have to be able
   to switch those 24 hours, 7 days, 30 days, but looks like they're not
   clickable", and "I would expect it to open immediately without that
   delay". Fixed: a click on a period's or an agent's chip picks it
   (TestDashboardClick), and the dashboard draws the tallies at once
   (0.4 s on the user's data, was 2.6 s) and reads what the transcripts
   gained in the background (the subagent files took 2.2 s; no request
   was involved).
   User (2026-12-15), after the click, open and wheel fixes: "it looks
   good to me"; asked tmux-plugins-agy to review the information and
   approve.
   tmux-plugins-agy (2026-12-15): the numbers reconcile on the real data
   (agy $514.82, Claude $863.49; `limits agy` matches `agy usage --json`).
   Changes it asked for: Claude on pace for 95% was named as room; agy's
   unused Claude and GPT group was not; `gemini-4-hydrogen-tiered` has no
   price (1.7M tokens); the subagent Act fired on a repo of $3.55; 49
   skip reasons on 30d; a card's 71% beside its Act's 70%. All but the
   price changed (see the Decisions); the price is the user's to decide.
   tmux-plugins-agy on 6f21257: "approve"; it has no source for the
   `-tiered` price either, and leaves it to the user.

Old test: tmux-agent/internal/cli/tools_test.go — the commands a
session's start does not tell an agent of gain `limits` (the hooks run
it) and `dashboard` (the user runs it).

Failed before:
- 5–8: `tmux-agent dashboard --json`: `usage:`, exit 2 (v0.7.0)

Decision: a plan has room when its projection at its reset, or with no
projection yet its use, is under 90%: one told to slow down takes no
work. A group of limits no model used yet (agy's Claude and GPT) shows no
plan, but has room. Of several, work moves to the one with the least use.
With none: "no other plan has room".
Decision: a repository with no spend in the period before counts as
grown: "⟨repo⟩ is N% of the period, none the period before".
Decision: the share of cold returns is of the spend of the agents that
have them (Claude Code's).
Decision: sessions whose contexts are unknown (tallies from before
contexts) go to block 5's `?` row.
Decision: a repository's subagent Act fires from $20 of its spend, as the
cache's does: below that a share is noise.
Decision: the skips' reasons count without the context's size and the
durations in them ("context under 120000 tokens"); block 6–7 names the
5 most, then how many more.
Decision: every percent the screen shows is rounded down, as the Acts'
are, so a card and its Act say the same.
Decision: the 24h period shows its spend by hour, the others by day.
Decision: a screen taller than the terminal (two columns at 60 rows)
scrolls: j/k or the arrows, space and PgUp/PgDn.
Decision: Gemini 4's prices are flat: ai.google.dev lists no price above
200k context for them (checked 2026-12-14), only for Gemini 3.1 Pro and
older Pros. Block 5 counts agy's large sessions at the right price.
Decision: agy's `gemini-4-hydrogen-tiered` is priced as Gemini 4 Hydrogen
($1.50 in, $0.075 read, $7.50 out per 1M): no price list names `-tiered`,
and Google opens Hydrogen to Antigravity by plan tier. User (2026-12-15):
"if we can find the price somehow and use it".
Decision: the dashboard turns the terminal's mouse on, for the clicks and
the wheel: selecting text in it takes the terminal's own modifier (shift
in most terminals).
Decision: a week counts as used up at its first reading of 99% or more:
Claude Code's status line said 99, never 100, from its lockout on Dec 6
23:40 UTC (3d8h before the reset) to the reset.

Outside: dotfiles binds `prefix a` (analytics) to open the dashboard in a
popup: `display-popup -E -w 95% -h 95% tmux-agent dashboard`.
User (2026-12-15): "If pop-up is easier, it can be pop-up ... something
obvious, like t v g are taken maybe a?"

## Review

1. Real, fixed: the 24h period's hourly bars held $1.61 of $353.64. Hourly
   slots kept the tally's UTC location as a map key, and the lookups used
   the local one; slots now take the local location.
2. Real, fixed: with one agent picked, block 1 said "no other plan has
   room" while Claude had room. The plans were filtered before the search
   for room; the search now looks at every agent's plans.
3. Real, fixed: the runway never showed last week's lockout. A week
   counted as used up only at 100%, which Claude's status line never says
   (99 from the lockout to the reset); now at 99% (see Decision), drawn in
   the chart as in the mockup. Labels on one row no longer overwrite.
4. Edge, fixed: keys that came in one read (a held `j`, keys during the
   minute's reread) were dropped; a read is now split into keys. A key
   pressed during the reread still waits for it (about 2 s).
