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
  Test: `contract/agywarm_test.go` `TestWarmAgy`.
  Failed before: `agywarm_test.go:55: timed out after 8s waiting for the first ping`
  pass, 2026-12-15, ae749a8
- With a draft in the input box, or with a client showing the pane: no ping is typed.
  Test: `contract/agywarm_test.go` `TestWarmAgyDraft`, `TestWarmAgyShown`.
  Failed before: `agywarm_test.go:82: timed out after 8s waiting for the skip`; `agywarm_test.go:94: timed out after 8s waiting for the wait` (no ping was ever due, so neither guard was reached)
  pass, 2026-12-15, ae749a8
- Warming stops at the agent's own limit: an agy session past its limit gets no ping (`12h over` by default, or `@agent_warm_for_agy`), while a Claude session at the same age (under its `24h` limit) still gets pinged.
  Test: `agent/keep_test.go` `TestWarmForAgent` (the shared rule, with neutral agents of 12h and 24h, and the options), `agent/agy/warm_test.go` `TestWarmFor` (agy's 12h), `agent/claude/warm_test.go` `TestWarmFor` (Claude Code's 24h).
  Failed before: `keep_test.go:294: logged [], want a skip: kept warm for 12h0m0s`
  pass, 2026-12-15, ae749a8
Old test: tmux-agent/internal/agent/keep_test.go — the fake `warmer` gains `WarmFor` (24h): the limit moved from a shared default to the adapter; `TestWarmCap` expects the same.
Old test: tmux-agent/internal/contract/promptheld_test.go — the agy stand-in writes each prompt (USER_INPUT, before its hook, as agy does) and each answer's tokens into its transcript, answers the warm ping with `ok`, and exits at once when run as `agy usage` (the limits' reading a turn's end starts had run a second stand-in that emptied the transcript); the tests that use it expect the same.
Decision: a session resumed in a new run is not kept warm until its next real turn: agy tells no cache's expiry to arm it by.
- Person check: on a real idle agy session (40k tokens or more) in a background tmux window, a ping fires after 40 min with no notification, the panel shows `♨`, and the next prompt works normally.
  User: "maybe you can just send that information to your parent agent and it can test it like and verify the test works itself" (2026-12-15): handed to tmux-plugins-agy, not yet seen.

### feature: keep warm pings out of agy's answers and title

What changes: `agy.Agy.Answers` skips `PLANNER_RESPONSE` turns whose preceding `USER_EXPLICIT` `USER_INPUT` matches the warm prompt, and `agy.Agy.Title` also skips warm prompts.

Checks:
- After a warm ping ran in an agy session, `tmux-agent read` and `tmux-agent send --wait` return the last real answer rather than `"ok"`, and the session's title stays derived from the first real prompt.
  Test: `contract/agywarm_test.go` `TestWarmAgyAnswers`; `agent/agy/warm_test.go` `TestAnswersSkipWarm`; `agent/agy/transcript_test.go` `TestTitleWrapped` (`warm_ping`).
  Failed before: `warm_test.go:23: Answers = [{Text:fixed …} {Text:ok …}], want the real turn's alone`; `transcript_test.go:255: Title = ("Reply with only", false), want ("fix the gate", false)`; `agywarm_test.go:105: timed out after 8s waiting for the ping` (no ping before the change)
  pass, 2026-12-15, ae749a8

### feature: record warm pings and warmed returns separately for experiment comparison

What changes: `agy.Agy.ReadUsage` flags `PLANNER_RESPONSE` calls from warm-ping turns (`Call.Warm`) while still counting their token spend in `Hours`. `agent.ScanUsage` records each ping as a `store.GapReturn` with `Ping: true`, and records the first real call after one or more pings with `Warmed: true` and `Gap` measured from the last real call (and evaluates `idleReturn` against that real gap so a failed warm still counts as a cold return). `tally.Dashboard` (`dashboard --json`) keeps `cache_life[].gaps` for un-warmed real returns only, and adds `warmed` (same gap buckets) and `pings` (`returns`, `kept`) on `CacheLife`.

Checks:
- A test session with returns after known gaps (unwarmed, warmed hit, warmed miss) and pings (hit and missed) produces those exact counts in `tmux-agent dashboard --json` (`cache_life[].gaps`, `cache_life[].warmed`, `cache_life[].pings`), counts the missed warmed return in `workflow.idle`, and includes ping tokens in spend.
  Test: `cli/agy_cache_test.go` `TestDashboardAgyWarmed`; `agent/agy/warm_test.go` `TestReadUsageWarmAcrossReads`.
  Failed before: `agy_cache_test.go:268: 0 idle returns, want 1`; `agy_cache_test.go:281: pings = {Returns:0 Kept:0}, want 3 returns, 2 kept`
  pass, 2026-12-15, ae749a8

Decision: a ping's gap is from the call before it (a ping or the user's); a warmed return's from the user's last call, so `idleReturn` judges it as if no ping ran.
Decision: a ping's tokens count in the session's context by hour as any call's.
Decision: agy's usage version is not raised: no agy ping existed before this item, so no tally lacks one.

## Review

Review 1, finding 1 (real): after a ping, a turn agy starts by itself (a task's end: SYSTEM_MESSAGE, no USER_INPUT) was taken for the ping's: `read` gave the answer before the pings, its question flagged nothing, and its calls counted as pings. Shown red by `agent/agy/warm_test.go` `TestWakeAfterWarm` (`Answers = [{Text:started …}], want the wake turn's`; `calls warm [false true true], want [false true false]`). Fixed: the ping's turn ends at its own answer (a PLANNER_RESPONSE with no tool calls), in `Answers` and `ReadUsage`.
Review 1, old tests: all 4 changes judged right.

## Notes

User: "And now you can just merge." (2026-12-15), to the merge.
User: "Find the flaky test first" (2026-12-15), when `workbench/checks` failed once at the merge with only the panel's trace in its tail; it passed right after, and 20 runs of `cli` passed. User: "Merge now" (2026-12-15), the unknown failure to the backlog.
`TestCloseDeadlineFromWake` (contract) failed at the next merge: `close_test.go:525: flag and hold = "done ", want "working "`. Its `stays` reads the flag 300 ms after the stub took the prompt; the hook set working 0.74 s after it on the loaded machine (load 20).
User: "remove it" (2026-12-15), to: fix the test here, or backlog it and retry.
Old test: tmux-agent/internal/contract/close_test.go — `TestCloseDeadlineFromWake` is deleted: it failed at a merge from a fixed wait a loaded machine misses, and the user chose to remove it.
