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
  days, print the same sum for each of fresh input, cache read and output.
- The script with the snapshot of the hand-made baseline prints the
  baseline's total.
- A person: the user reads the report, says which causes are clear, and
  chooses what `tokens` shows.

Decision: the repository is public, so the item holds only shares and
percentiles. The report with amounts and folder names, and the script's data,
stay in local files outside the repository.

Decision: list prices are only weights, in the spike's script and the local
report. `tokens` shows no prices; whether that changes is asked after
question 1.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
