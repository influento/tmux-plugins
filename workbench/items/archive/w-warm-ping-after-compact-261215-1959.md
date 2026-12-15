# w-warm-ping-after-compact-261215-1959 — warm ping after compact

## Why

Keep an idle Claude Code session's prompt cache warm after `/compact` runs, instead of letting it expire cold with no reason.

User: open item for it and implement it directly on main (2026-12-15)

## Entries

### bug: warm ping never fires after /compact

What was wrong: After `/compact` ran on an armed Claude Code pane, `armed()` and `cacheStep()` stopped scheduling warm pings or recording a cold reason, so the session went cold when its 1-hour cache expired.

Root cause: Claude Code appends a `user` row with `"isCompactSummary": true` and a back-dated timestamp (`<= turnEnded`) after the last `assistant` row when compacting, with no `assistant` row after it. `Claude.LastCallWritten` treated that row as an unanswered prompt and returned `false` forever. In addition, `keepStep` did not schedule an immediate re-look (`w.in`) after `compacted()` finished (and `Compact` did not wake the watcher).

Checks:
- `go test -race ./tmux-agent/internal/agent/claude -run TestLastCallWritten/a_compact_summary` prints `ok`
  pass, 2026-12-15, working tree over 9564220
- `go test -race ./tmux-agent/internal/agent -run TestCompactDoneSchedulesLook` prints `ok`
  pass, 2026-12-15, working tree over 9564220
- `make vet && go test -race ./tmux-agent/internal/agent/...` exits 0
  pass, 2026-12-15, working tree over 9564220

Failed before:
- `handoff_test.go:136: LastCallWritten = false, want true`
- `keep_test.go:205: w.next = 0s, want > 0 to re-arm handoff after compact`

## Review

Reviewed by `tmux-plugins-agy` (2026-12-15):
- Edge: `ByCommand` compact timeout/cancel cleared `OptKeep` without re-arming the watcher (`keepStep` and `Compact`). Fixed: `keepStep` schedules `w.in(time.Millisecond)` when the agent is still alive, and `Compact` calls `e.wake(e.Pane, wakeLook)` on timeout.
- Comment: `LastCallWritten` doc comment did not mention `isCompactSummary`. Fixed: added a clause explaining why it is skipped.
- Coverage: added negative case `a prompt before a compact summary` in `TestLastCallWritten`, and extended `TestCompactDoneSchedulesLook` to run `moveStep` after `keepStep` and assert `keepIsDone`, no re-compact, and `w.next == expiry - lead`.
- Coverage (left as edge): `Env.Compact` wake socket path has no dedicated unit test.

## Notes
