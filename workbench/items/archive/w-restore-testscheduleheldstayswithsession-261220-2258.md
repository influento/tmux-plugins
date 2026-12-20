# w-restore-testscheduleheldstayswithsession-261220-2258 — Restore TestScheduleHeldStaysWithSession

## Why

A scheduled prompt held in a pane must go to the conversation it was set for, not to another conversation the user resumes in that pane by hand. `TestScheduleHeldStaysWithSession` covered this contract but was deleted when it flaked, leaving a gap in contract coverage and a misplaced backlog entry under "Cross-machine" in `workbench/BACKLOG.md`. The same transcript-read race also exists in `wantScheduled` and `TestScheduleClearedClosed` in `tmux-agent/internal/contract/schedule_test.go`.

User: Merge? go on (2026-12-21).

## Entries

### bug: Restore TestScheduleHeldStaysWithSession without the transcript-write race

What was wrong:
`TestScheduleHeldStaysWithSession` was deleted from `tmux-agent/internal/contract/schedule_test.go` (and recorded in `workbench/BACKLOG.md` under "Cross-machine") after flaking with `its conversation got ["turn in A"]` while the log recorded `taken`.

Root cause:
`TestScheduleHeldStaysWithSession` missed the delivered prompt because it called `h.prompts(t, sessionA)` immediately after `h.schedule(t, "look")` returned, while `schedule look` returns as soon as the `UserPromptSubmit` hook writes its receipt and the stub agent in `launcher_test.go` appends the `user` transcript row only after `UserPromptSubmit` exits.

Checks:
- `go test -race -run '^TestScheduleHeldStaysWithSession$' ./tmux-agent/internal/contract` runs `TestScheduleHeldStaysWithSession` and passes, waiting for the prompt's transcript row in session A and verifying session B did not receive it.
  Test: TestScheduleHeldStaysWithSession
- `workbench/BACKLOG.md` no longer contains the `TestScheduleHeldStaysWithSession` entry.
  pass, 2026-12-21, 5e3b248

Failed before: `testing: warning: no tests to run` (test was deleted; backlog entry was still present).

### bug: Fix the same transcript-write race in wantScheduled and TestScheduleClearedClosed

What was wrong:
`wantScheduled` (called by `TestScheduleFollowsClear` and `TestScheduleFollowsMove`) and `TestScheduleClearedClosed` in `tmux-agent/internal/contract/schedule_test.go` call `h.prompts(t, session)` immediately after `h.schedule(t, "run", id)` or `h.schedule(t, "look")` returns.

Root cause:
Same as above: `schedule run` and `schedule look` return on the `UserPromptSubmit` receipt before the stub agent appends the `user` row to the transcript.

Checks:
- `go test -race -run '^TestSchedule(FollowsClear|FollowsMove|ClearedClosed)$' ./tmux-agent/internal/contract` passes, with `wantScheduled` and `TestScheduleClearedClosed` waiting for the scheduled prompt's transcript row.
  Test: TestScheduleFollowsClear
  Test: TestScheduleFollowsMove
  Test: TestScheduleClearedClosed

## Review

- Review 1 (5232894): found nothing. Confirmed the root cause in `launcher_test.go` and judged the changes to old tests (`wantScheduled` and `TestScheduleClearedClosed`) right, with `TestScheduleHeldStaysWithSession` restored faithfully.

## Notes
