# w-disable-agy-cache-warming-by-default-and-add-per-a-261220-2348 — disable agy cache warming by default and add per-agent off switch

## Why

Disable agy idle cache warming by default because 5 days of v0.8.2+ data (2026-12-16 to 2026-12-21) show that agy's ~8–10% baseline cache-drop rate makes automatic warming lose money at every interval and every max-warm-time cap. Add a clean per-agent off switch (`@agent_warm_for_<agent> off` or `0`), and keep agy's warming and rewind code intact so warming can be re-enabled by tmux option later if Google's cache stability or pricing changes.

User: Default agy warming to off and add a clean per-agent off switch (keep the warming code so it can be re-enabled by option later); work as a workbench item and save the math so we can revisit it later (2026-12-21)

User: Merge? yes (2026-12-21)

## Entries

### feature: Per-agent warming off switch and agy default off

What changes:
- `@agent_warm_for_<agent>` and `@agent_warm_for` treat `off` and zero durations (`0`, `0s`, `0m`) as explicitly disabled (`0`), overriding lower-precedence defaults (`@agent_warm_for_<agent>` overrides `@agent_warm_for`, which overrides `wr.WarmFor()`).
- When a `Warmer`'s effective warm-for limit is `<= 0`, no warm ping is sent, the pane is not kept warm (panel shows `cold · off` once past `warmHorizon`, never `0s over`), and compaction (`Compactor`) is unaffected.
- `agy.Agy.WarmFor()` returns `0` (off by default). Setting `@agent_warm_for_agy` (for example `4h`) re-enables agy warming using the existing `Warmer`/`Rewinder` implementation.
- Update `AGENTS.md` to document `off`/`0` and agy's default off, and remove the resolved "Judge agy's warming" entry from `workbench/BACKLOG.md`.
- Update existing tests for the new default: `TestWarmFor` in `tmux-agent/internal/agent/agy/warm_test.go` checks `0`, and `idleAgy` in `tmux-agent/internal/contract/agywarm_test.go` sets `@agent_warm_for_agy 12h` so contract tests keep covering opt-in agy warming and rewind.

Decision:
- `@agent_warm_for_<agent> off` or `0` disables warming for that agent even when `@agent_warm_for` is set globally, without turning off compaction or other agents' warming.
- A pane whose warming is disabled by `warmFor == 0` shows `cold · off` once idle past `warmHorizon`, matching `@agent_handoff off`.

Checks:
- `go test -race ./tmux-agent/internal/agent/agy/... -run TestWarmFor` passes: `Agy.WarmFor()` returns `0`.
  Test: TestWarmFor
- `go test -race ./tmux-agent/internal/agent/... -run TestWarmForAgent` passes: verifies `@agent_warm_for_<agent> off` and `0` override global `@agent_warm_for` and adapter defaults to disable pings with cold reason `off`, and an adapter with `WarmFor() == 0` sends no ping by default but warms when `@agent_warm_for_<agent>` is set.
  Test: TestWarmForAgent
- `go test -race ./tmux-agent/internal/contract/... -run TestWarmAgy` passes: verifies an idle agy pane sends no ping by default, and still pings and rewinds when `@agent_warm_for_agy` is set.
  Test: TestWarmAgyOffByDefault
  Test: TestWarmAgy

Failed before:
- `warm_test.go:17: WarmFor = 12h0m0s, want 0`
- `keep_test.go:304: logged [{... Agent:agent-c ... Why:kept warm for 0s}], want a skip: warming is off`
- `agywarm_test.go:88: timed out after 8s waiting for the skip`

### bug: TestScheduleFollowsAgyNew passes and fails on the same code

What was wrong: the merge's checks failed `TestScheduleFollowsAgyNew` with `schedule_test.go:459: after the look the pane is in session "" with "[scheduled prompt ...]\nCheck it\n"`; it passed in two `make test` runs on the same code.

Root cause: the contract tests' agy stand-in kept its `new` screen after it took a prompt, and drew agy's empty-chat banner again after each turn. The watcher's next look read an empty chat and ended the session that the prompt had just started. Real agy draws the conversation once it takes a prompt. A probe showed `@agent_session` `""` 1.5 s after the scheduled prompt's turn, every run.

User: fix the stand-in in this item, not delete the test (2026-12-21)

Failed before:
- `schedule_test.go:469: the empty chat shows after its first prompt:`

Checks:
- `go test -race ./tmux-agent/internal/contract/ -run TestScheduleFollowsAgyNew` passes: after the scheduled prompt's turn, the pane shows no empty-chat banner and stays in the new chat's session.
  Test: TestScheduleFollowsAgyNew

## Review

- Review 1, real, fixed: with warming off, an agy session under 40k tokens showed `cold · under 40k`, not `cold · off`. Cause: `armed` read warm-for only in `keepOrMove`, after its skips for the context floor, busy, the 5h limit and a cold cache. Fix: `armed` reads warm-for first and skips with `off`; `keepOrMove` takes it as a parameter. Reviewer's repro (agy stand-in at 30k tokens) red `@agent_warm = "... under 40k"`, green after; `TestWarmForAgent` got the case `c off under the least context` (red `@agent_warm = "... under 300k", want why off`, green after).
- Old tests: the reviewer judged the 3 changes right.

## Notes

### v0.8.2–v0.8.12 agy warming evaluation (saved for future reference)

- **Window**: `2026-12-16 00:20+02:00` (`2026-12-15 22:20Z`, right after dotfiles pinned v0.8.2 in `757049e` at `00:19:33+02:00`; tag v0.8.2 at `2026-12-15 23:54:41+02:00`) through `2026-12-21 00:57:17+02:00` (~5.0 days, frozen to match `tmux-agent dashboard --json`).
- **Scope**: 119 agy sessions started or restarted on v0.8.2+ (24 sessions received pings across 42 idle chains; 2 pre-v0.8.2 sessions with 3 post-cut gap returns excluded; 2-minute verification pane `573cef6a` excluded). All 229 pings ran on `gemini-4-neon-medium` ($3.00/M input, $0.15/M cache read, $15.00/M output; 20:1 input-to-read ratio; 0 unpriced).

#### Cache hit rates

- **Pings**: **210/229 kept (91.7%)**, **19 missed (8.3%)**.
  - By ping index in idle chain: Ping #1 **35/42 (83.3%)**, Ping #2 **22/27 (81.5%)**, Ping #3 **15/17 (88.2%)**, Pings #4+ **138/143 (96.5%)**.
  - Before vs. after v0.8.4 rewind: **25/27 (92.6%)** vs. **185/202 (91.6%)**.
- **Returns (v0.8.2+ sessions vs. pre-v0.8.2 baseline)**:
  - `5–10m`: unwarmed 83/93 (89.2%), all-time unwarmed 301/324 (92.9%, 7.1% miss).
  - `10–30m`: unwarmed 80/89 (89.9%); all-time 10–20m 260/288 (90.3%, 9.7% miss), 20–30m 93/106 (87.7%, 12.3% miss).
  - `30–60m`: unwarmed 10/15 (66.7%), warmed 4/6 (66.7%), baseline 82%.
  - `1–2h`: unwarmed 1/4 (25.0%), warmed 7/10 (70.0%), baseline 45%.
  - `>2h`: unwarmed 0/5 (0.0%), warmed 8/9 (88.9%; the 1 miss was at 18.8h, past the 12h cap), baseline 2%.

#### Cost vs. savings and tails

- **Total ping spend**: **35.56M tokens** (`3,382,011` input, `32,175,772` cache read, `3,635` output) = **$15.03** (~5.0% of $299.23 post-cut main-agent agy spend; post-cut `tokens idle` was 14 returns / $4.91).
  - 210 kept pings: `462,405` input + `32,134,046` cache read + `3,298` output = **$6.26** (median $0.027, p90 $0.046, worst $0.059).
  - 19 missed pings: `2,919,606` input + `41,726` cache read + `337` output = **$8.77** (**58% of ping spend**; median $0.420, p90 $0.656, worst $0.939). Breakdown: 9 ($3.36) in never-returned chains, 4 ($1.82) in returned-cold chains, 6 ($3.59) in returned-warm chains.
- **Avoided cold re-reads** (19 kept warmed returns, at $2.85/M saved):
  - Upper bound (100% would have missed): **3.71M input tokens** = **$10.56** (net **−$4.47**).
  - Expected (weighted by pre-v0.8.2 miss rates: 18% at 30–60m, 55% at 1–2h, 98% >2h): **2.39M input tokens** = **$6.81** (net **−$8.21**).
- **Idle-chain tails (42 chains)**: median 2 pings ($0.19), p90 17 pings ($0.94), worst 17 pings ($1.15). **16/42 chains (38%) never got a return** (119 pings, $6.39 = 43% of spend; 5 ran all 17 pings for 12h and expired).

#### Break-even math and counterfactuals

- At 20:1 input:read ratio (`r = 0.05`), expected cost per ping in cold-re-read units is `0.05 + 0.95 * m`, and break-even max pings per avoided cold return is `0.95 / (0.05 + 0.95 * m)`:
  - `m = 0%`: ≤19.0 pings; `m = 7.1%` (5–10m floor): ≤8.1 pings; `m = 8.3%` (observed 40m): ≤7.4 pings; `m = 15%` (40–60m): ≤5.0 pings.
  - Observed ratio was **~18 pings per expected avoided cold return** (229 / 12.6).
- **Varying `@agent_warm_for_agy`** on the 42 observed chains (at 40m): negative at every cap from 1h to 12h — 1h: −$3.50 exp (−$1.13 gross), 2h: −$5.31 (−$1.65), 3h: −$5.42 (−$1.73), 4h: −$5.67 (−$1.97; 115 pings, $10.04, 14/19 kept returns), 6h: −$6.87, 8h: −$6.52, 12h: −$8.21.
- **Shrinking `@agent_warm_every`** (simulated at 4h cap using empirical miss curve): 10m (7.1% miss) → −$31.73; 20m (9.7%) → −$16.45; 30m (12.3%) → −$10.76; 40m (8.3%) → −$4.31; only 40m at ~0% miss turns positive (+$1.39).
- **Raising `@agent_warm_min_tokens`**: context size cancels out in the pure formula (only ~$0.0066 fixed overhead per kept ping). In the 5-day sample, `≥200k` (15 chains, 40 pings, 9 kept returns) broke even at **$0.00** expected (`+$2.40` gross) only because heavy sessions were returned to faster (2.7 vs. 7.0 pings/chain).
- **When to revisit**: if Google introduces a reliable TTL with near-0% miss rate inside the ping interval, or if agy cache-read pricing/quota rules change so misses are no longer 20× a read.
