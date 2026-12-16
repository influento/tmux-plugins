# w-rewind-warm-pings-in-agy-261216-1304 — Rewind warm pings in agy

## Why

Idle `agy` sessions currently accumulate a wall of `Reply with only: ok` / `ok` turns in chat history because `agy` does not implement `agent.Rewinder`. `agy` now supports `/rewind` (chat-only rewind that preserves the prompt cache: measured 96.2% cache hit after rewind on a 54k-token session). Implementing `Rewinder` for `agy` — through the same shared capability interface Claude Code uses — removes each warm ping after it finishes while keeping warm-ping scheduling and `cache_life` analytics accurate.

User: "go on implement that" (2026-12-16)

## Entries

### feature: Decouple Rewinder from Handoffer

What changes: Move input-box inspection/clearing (`InputHolds`, `ClearInput`) out of `Handoffer` into a shared capability embedded by both `Rewinder` and `Handoffer` in `tmux-agent/internal/agent/agent.go`, so any `Warmer`+`Rewinder` runs through the same rewind loop in `tmux-agent/internal/agent/keep.go` without requiring `Handoffer`. For a `Rewinder` without `Handoffer` (`agy`), keep `@agent_keep` marked `done` after rewind so `warmBase` still schedules the next ping after `@agent_warm_every`.

Checks:

1. `go test -race ./tmux-agent/internal/agent/...` passes a test where a non-`Handoffer` `Warmer`+`Rewinder` pings, rewinds, clears the input box, logs `"warmed"`, and schedules the next ping one `@agent_warm_every` interval later (while existing Claude Code `Handoffer`+`Rewinder` tests continue to pass).
   Test: `agent/keep_test.go` `TestWarmRewindWithoutHandoffer`.
   Failed before: `keep_test.go:531: timed out after 5s waiting for rewind-now typed`
   pass, 2026-12-16, 027c381

### feature: Rewind warm pings in agy

What changes: Implement `Rewinder` on `agy.Agy` in `tmux-agent/internal/agent/agy/keep.go`: `RewindInput()` returns `"/rewind"`, `RewindKey(screen, prompt)` navigates `agy`'s `Rewind Conversation` picker to the ping prompt and presses `Enter`, `InputHolds` detects the restored prompt in `agy`'s input box, and `ClearInput` empties it cleanly in both Vim mode and default editor mode. Update `AGENTS.md` to note that `agy` rewinds its warm pings.

Checks:

1. `go test -race ./tmux-agent/internal/agent/agy/...` passes unit tests for `RewindKey` (selecting the ping row from `Rewind Conversation`, `Up`/`Down`/`Enter`, ignoring non-rewind screens), `InputHolds`, and clearing the restored prompt.
   Test: `agent/agy/warm_test.go` `TestRewindKey`, `TestInputHoldsAndClear`.
   pass, 2026-12-16, 027c381
2. `go test -race ./tmux-agent/internal/contract/... -run TestWarmAgy` passes with the `agy` stand-in supporting `/rewind`, proving an idle `agy` pane pings, rewinds, clears the box, logs `"warmed"`, and pings again on the next interval.
   Test: `contract/agywarm_test.go` `TestWarmAgy`, `TestWarmAgyAnswers`.
   pass, 2026-12-16, 027c381
3. *(Person check)* On a real idle `agy` session (≥40k tokens) in a background tmux window, a warm ping runs and rewinds cleanly, leaving no `Reply with only: ok` / `ok` turns in chat history and an empty input box.
   User: "Yeah, go on, merge." (2026-12-16) — skipped before merge.

Old test: tmux-agent/internal/contract/agywarm_test.go — `TestWarmAgy` previously expected no `/rewind` typed (`!strings.Contains(a.lines(), "/rewind")`) and `TestWarmAgyAnswers` waited only for `@agent_keep` to leave `"typed"`; Entry 2 adds `/rewind` to `agy`, so `TestWarmAgy` now expects at least 2 `/rewind`s and 2 rewound pings, and `TestWarmAgyAnswers` waits for `@agent_keep` `"done"`.
Old test: tmux-agent/internal/contract/promptheld_test.go — `agyStandIn` gains `/rewind` support (drawing `Rewind Conversation`, accepting `Up`/`Down`/`Enter`, restoring the ping into the box, and clearing on `C-u`) so `TestWarmAgy` exercises the real rewind path.

### bug: Count post-rewind turns in agy usage and cache_life

What was wrong: After `/rewind`, `agy` keeps the rewound turn in `transcript.jsonl` and appends the next turn reusing the same `step_index`. `agy.ReadUsage` deduplicates `PLANNER_RESPONSE` lines by `step_index` alone, which would drop the post-rewind turn (and every 2nd+ rewound ping) from `tokens` and `cache_life`.

Root cause: Dedup ID in `tmux-agent/internal/agent/agy/usage.go` uses only `step_index`, not `step_index` + `created_at`.

Checks:

1. `go test -race ./tmux-agent/internal/agent/agy/...` passes a unit test where a transcript has a rewound ping at `step_index: 8` followed by a new turn (and a second ping) also at `step_index: 8` with later `created_at` timestamps: all calls are counted (none dropped as duplicates) while identical duplicate lines with the same `step_index` and `created_at` are still deduplicated.
   Test: `agent/agy/warm_test.go` `TestReadUsageAfterRewind`.
   Failed before: `warm_test.go:119: calls warm [false true] (len 2), want [false true true false]`
   pass, 2026-12-16, 027c381

## Review

Review 1 (at ef8c7f4) found two real bugs:
1. `ClearInput` sent `Escape A C-u Escape` in one burst; `agy` parsed `ESC A` as Alt-A, so in Vim Normal mode the restored ping was never cleared. Fixed: `ClearInput` now sends `A C-u` (verified on real `agy` 1.5.32 in Vim Normal, Vim Insert, and default editor modes).
2. The trailing `Escape` of `ClearInput` left `agy` in default editor mode armed for "press esc again to browse or rewind". Fixed by dropping the trailing `Escape` (`A C-u` leaves `? for shortcuts` cleanly in default mode).

## Notes
