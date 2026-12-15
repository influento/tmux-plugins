# w-a-warm-ping-goes-on-while-background-jobs-run-261215-0853 — a warm ping goes on while background jobs run

## Why

An idle session that runs a background job stays warm. A background job tells nothing about when the agent wakes: it can run for hours without a message. While it runs, the cache must not go cold for want of a warm ping.

User: "Approve all" (2026-12-15)

## Entries

### bug: a background job keeps the warm ping from firing

What was wrong: an idle Claude Code session whose background shell ran (a 14 h night watcher) got no warm ping; the watcher skipped it with `a background shell runs`, `@agent_warm` why `busy`, and the cache went cold 3 min later. The shell's end woke the agent 8 h later on a cold cache (about 226k tokens re-read).

Root cause: warm pings and moves share `Env.hindrance` (`tmux-agent/internal/agent/handoff.go`), and `armed` skips on any reason it gives. Its `tasksHeld` case (`background jobs run`) and its `BackgroundWork` case (`a background shell runs`) matter only for a move: a job cannot follow the agent to a new session, but a ping stays in the session.

Checks:

1. Claude Code (contract stub), `@agent_handoff on`, a cache near cold: a turn ends while a background shell runs (status `shell`). The ping is typed, the rewind takes it back, `@agent_keep` empties, the flag stays `done`, and the log has no `skipped`.
   pass 2026-12-15 0692e39
2. The same, with the turn held by the job (Stop's `background_tasks`): the ping goes in and is taken back; `@agent_held` stays `tasks`, and the panel's `⧗ 1 job` stays.
   pass 2026-12-15 0692e39
3. Real Claude Code (Haiku, a private server, a dev build, `@agent_handoff_lead 59m`): `tmux-agent/scripts/check-warm-job.sh` has the agent start `sleep 120; echo finished` in the background and end its turn; the ping is typed and rewound; the shell's task notification then wakes the agent, which answers with `finished`. The script prints `ok`.
   not run: the machine's headless guard keeps the agent from starting Claude Code; the user's run met the guard too
   User: "fk it" (2026-12-15): not run; the risk left is a `/rewind` that disturbs the running shell or its notification

Failed before:
- Check 1: `handoff %0: skipped: a background shell runs` (no ping; `@agent_warm` why `busy`)
- Check 2: `handoff %0: skipped: background jobs run` (no ping)

Tests: check 1 `TestWarmBesideShell`, check 2 `TestWarmBesideHeldJob` (`tmux-agent/internal/contract/keep_test.go`). Check 3 has no test: it needs the real Claude Code, which no test uses; the script is the check.

Decision: with `@agent_handoff move`, a job still skips the move, as before.
Decision: a job's notification that comes during the ping's turn keeps the ping in the session (a prompt after the ping, as any other).

### bug: an idle session held by a job shows no cache state on the panel

What was wrong: while a turn is held by background tasks, `@agent_warm` is not written: the panel shows no `♨`, nor `cold · why` once the cache went cold.

Root cause: `cacheStep` (`tmux-agent/internal/agent/keep.go`) skips every held turn (`l.held`), also one held by tasks, where the agent idles.

Checks:

4. Claude Code (contract stub): a turn ends held by a background job; `@agent_warm` holds since and until, and the panel's row shows `♨` beside `⧗ 1 job`.
   pass 2026-12-15 0692e39

Tests: check 4 `TestWarmShownBesideJob`.

Failed before:
- Check 4: `@agent_warm ""` with `@agent_held tasks`

User: on the merge and the edge left as it is: "go on" (2026-12-15)

## Review

Review 1: no bug shown.
- Edge: a job that ends during the ping's own turn. If Claude Code puts its notification into that turn instead of starting a new one, the rewind drops the job's result, and the turn stays held `tasks` with nothing to wake it. Only a run on the real Claude Code shows it (check 3, not run); the window is the ping's few seconds.

## Notes
