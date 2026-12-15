# w-agy-s-cold-returns-and-cache-lifetime-261215-1744 — agy's cold returns and cache lifetime

## Why

A return to an idle agy session whose cache went cold reads the whole context again at full price, and spends quota. The dashboard counts such cold returns for Claude Code only, and nothing records how long agy's cache lives: Google gives no expiry, and it drops caches early. The user wants agy's cold returns counted, and agy's cache lifetime measured on their own data, to decide later whether warming agy is worth it.

A one-off measurement (tmux-plugins-agy, 2026-12-15, 134 agy transcripts): the cache was kept 97-99% of the time under 5 min, 90% at 10-30 min, 82% at 30-60 min, 42% past 1 h; 58 returns past 1 h re-read 8.9M tokens, about $27 at list prices. Of 677 returns after 5 min or more, 561 read 90% or more from the cache and 116 under 30%, none in between.

User: "Yeah, go on." (2026-12-15), to the plan and its three checks below, as a workbench item.

## Entries

### feature: agy's cold returns are counted and priced

What changes: a call more than `idleGap` (1 h, as Claude Code's) after the one before, that reads the context again as plain input (agy writes no cache), is an idle return. It is priced at the model's input rate, never as an hour's cache write. The dashboard's cold-returns row no longer says "Claude only".

Checks:

1. Two agy calls 2 h apart, the second with a context of 120k read from scratch (no cache read): one cold return of 120k tokens, priced at the model's input rate. The same with 115k of the 120k read from the cache: no cold return.

### feature: agy's cache lifetime is recorded

What changes: every agy return after a gap of 5 min or more is kept in the session's tally with its time, the gap, the context of the call before and the tokens read from the cache. A return after a change of model, or after a compaction (a context under 70% of the call before), is left out. `tmux-agent dashboard --json` gives, per agent and within the dashboard's period, for gaps of 5-10 min, 10-30 min, 30-60 min, 1-2 h and over 2 h: the returns, and how many kept the cache (read at least half of the context before from it). Claude Code's gaps are not recorded: its cache times are known. What the dashboard's screen shows of it is settled with the user on a live demo, later.

Checks:

1. A test agy session with known returns (some kept, some cold, one after a model change, one before the period) gives exactly the expected returns and kept counts per gap in `dashboard --json`.

### feature: agy's history is read again

What changes: agy's tallies from before this item are read again once, so the returns of the whole history count.

Checks:

1. An agy tally of the version before this item is read again, and gains its idle returns and recorded gaps.

## Review

## Notes
