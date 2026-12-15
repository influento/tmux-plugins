# w-warm-idle-agy-sessions-and-measure-warmed-returns-261215-2027 — warm idle agy sessions and measure warmed returns

## Why

Run a measurable experiment warming idle agy sessions' prompt caches past their ~60 min cliff, without breaking agy's answers, flags or cold-return analytics. Because a ping that misses reads the whole context again, if pings miss about 1 time in 5 (the 30–45 min rate), 12 h of warming an abandoned session costs about 4 cold re-reads rather than 0.9; recording each ping's and warmed return's cache read lets the ping hit rate decide whether agy keeps warming.

User: "let's try 12 hours first for anti-gravity ... both of those I think ideally should be configurable ... at least per agent type. So like for Claude, we have 24 hours, and for anti-gravity, let's make it 12 hours for now" (2026-12-15)
User: "Yeah, yeah, yeah, go ahead with this" (2026-12-15)

## Entries

### feature: warm idle agy sessions on a fixed idle interval without rewind

What changes: Split rewind out of `agent.Warmer` into an optional `agent.Rewinder` interface (`Claude` implements both; `Agy` implements `Warmer` only). Add a fixed-interval warm schedule (`@agent_warm_every`, default `40m`, with an empirical `60m` cache horizon for `@agent_warm`) so non-`Handoffer` warmers schedule pings without `Handoffer.CacheExpiry`. Make the warm-for limit per agent type: `@agent_warm_for_<agent>` (e.g. `@agent_warm_for_agy`, `@agent_warm_for_claude`) overrides `@agent_warm_for`, which overrides the adapter's default (`24h` for Claude, `12h` for agy). An armed idle agy pane with at least `@agent_warm_min_tokens` (40k) gets `"Reply with only: ok"` at `@agent_warm_every` idle and every interval thereafter up to its limit, completing on `Stop` with no `/rewind`. Pings leave flags, notifications, `@agent_asks`, `@agent_held` (`tasks`), and `@agent_turn_ended` unchanged, log `"warmed"` in `handoffs.jsonl`, update `@agent_warm` so the panel shows `♨` (and `cold · <why>` if skipped/stopped), hold `send` until the ping finishes, and respect draft, typing, shown-pane, in-turn, and 5h-limit guards.

Checks:
- With the agy stand-in idling at 50k tokens and `@agent_warm_every` set to a few seconds: `"Reply with only: ok"` is typed, the flag stays `done`, no notification is sent, `handoffs.jsonl` has a `"warmed"` line, `@agent_warm` is set so the panel shows `♨`, and a second ping follows one interval later.
- With a draft in the input box, or with a client showing the pane: no ping is typed.
- Warming stops at the agent's own limit: an agy session past its limit gets no ping (`12h over` by default, or `@agent_warm_for_agy`), while a Claude session at the same age (under its `24h` limit) still gets pinged.
- Person check: on a real idle agy session (40k tokens or more) in a background tmux window, a ping fires after 40 min with no notification, the panel shows `♨`, and the next prompt works normally.

### feature: keep warm pings out of agy's answers and title

What changes: `agy.Agy.Answers` skips `PLANNER_RESPONSE` turns whose preceding `USER_EXPLICIT` `USER_INPUT` matches the warm prompt, and `agy.Agy.Title` also skips warm prompts.

Checks:
- After a warm ping ran in an agy session, `tmux-agent read` and `tmux-agent send --wait` return the last real answer rather than `"ok"`, and the session's title stays derived from the first real prompt.

### feature: record warm pings and warmed returns separately for experiment comparison

What changes: `agy.Agy.ReadUsage` flags `PLANNER_RESPONSE` calls from warm-ping turns (`Call.Warm`) while still counting their token spend in `Hours`. `agent.ScanUsage` records each ping as a `store.GapReturn` with `Ping: true`, and records the first real call after one or more pings with `Warmed: true` and `Gap` measured from the last real call (and evaluates `idleReturn` against that real gap so a failed warm still counts as a cold return). `tally.Dashboard` (`dashboard --json`) keeps `cache_life[].gaps` for un-warmed real returns only, and adds `warmed` (same gap buckets) and `pings` (`returns`, `kept`) on `CacheLife`.

Checks:
- A test session with returns after known gaps (unwarmed, warmed hit, warmed miss) and pings (hit and missed) produces those exact counts in `tmux-agent dashboard --json` (`cache_life[].gaps`, `cache_life[].warmed`, `cache_life[].pings`), counts the missed warmed return in `workflow.idle`, and includes ping tokens in spend.

## Review

## Notes
