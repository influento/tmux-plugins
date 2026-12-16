# w-jobs-as-one-thing-for-all-agents-261216-1518 — jobs as one thing for all agents

## Why

Agents run background shells, monitors, one-shot timers, and recurring schedules in different ways across Claude Code and agy. Today only background shells show on the panel, a running job blocks full-session compaction even though compaction keeps the session, and a job cannot outlive a move or be handed to another running agent. Every kind of job should appear in one view, never block keeping a session, and be transferable between running agents.

User: "I approve. for bug follow bugfix protocol" (2026-12-16) — approved splitting Part 4 (scheduler for closed agents) into its own backlog entry, adding a tmux-agent job runner (`tmux-agent job`) for moves and giving jobs, counting all active jobs in `⧗ N jobs` while only finite jobs hold `send --wait`/`close`, and implementing on `main`.

## Entries

### bug: a running background job skips compaction of a full session

What was wrong: when a session is full and `@agent_handoff` is `on` (the default, which compacts both Claude Code and agy instead of moving), a running background job causes the watcher to skip compaction with `background jobs run` or `a background shell runs`.

Root cause: `armed` in `tmux-agent/internal/agent/handoff.go` passes `pings` (`warms && !full && mode != HandoffMove`) to `hindrance`, so `full && compacts` gets `ping=false` even though compaction keeps the session and needs no job transfer.

Checks:

1. Claude Code (contract stub), `@agent_handoff on`, context at/above `@agent_handoff_full`, a turn ends while a background shell runs (`background_tasks` and/or status `shell`): `/compact` is typed, compaction finishes, `@agent_held` stays `tasks`, `⧗ 1 job` stays, and the handoff log has no `skipped`.
   pass 2026-12-16
2. agy (contract stub), `@agent_handoff on`, context at/above `@agent_handoff_full`, a turn ends while a background command runs: `/compact` is typed, compaction finishes, `⧗ 1 job` stays, and the handoff log has no `skipped`.
   pass 2026-12-16
3. `@agent_handoff move` with an agent-native background shell still skips the move.
   pass 2026-12-16

Failed before:
- Check 1: `handoff %0: skipped: background jobs run` (`TestCompactBesideHeldJob`, `TestCompactBesideJob/handoffer_and_compactor_with_held_tasks`)
- Check 2: `timed out after 5s waiting for compact-now typed` (`TestCompactBesideJob/compactor-only_(agy)_with_held_tasks`)

Tests: `TestCompactBesideHeldJob` (`tmux-agent/internal/contract/keep_test.go`), `TestCompactBesideJob` and `TestHeldTurnSkips` (`tmux-agent/internal/agent/keep_test.go`).

### feature: one view of every kind of job across agents

What changes:
- Normalize all active jobs of a pane into one model with a kind (`shell`, `monitor`, `timer`, `cron`, `watch`), source (`native` or `tmux-agent`), ID, summary/schedule, and target pane/window:
  - Claude Code: running `shell` and `monitor` entries from `background_tasks`, plus `session_crons` (recurring `cron` and one-shot `timer`).
  - agy: running non-daemon `run_command` (`shell`), one-shot `schedule` (`timer`), and recurring `schedule` (`cron`).
  - tmux-agent jobs (Entry 3).
- Add `tmux-agent jobs [--json] [TARGET]` listing active jobs across all panes (or one target), with `version` in JSON output.
- Panel `⧗ N jobs` reflects all active jobs of the pane; `@agent_held tasks` / `GoesOn` remains set only for finite awaited jobs (shells, one-shot timers), so monitors and recurring schedules do not block `send --wait` or `close`.

Checks:

1. Claude Code Stop hook with a running `monitor` and a recurring `session_crons` entry: `tmux-agent jobs --json` lists both with their kinds, the panel shows `⧗ 2 jobs`, and `send --wait` does not block waiting on them.
   pass 2026-12-16
2. agy Stop hook with a running recurring `schedule` and a running `run_command`: `tmux-agent jobs --json` lists both, the panel shows `⧗ 2 jobs`, and `@agent_held` is `tasks` only while the command runs.
   pass 2026-12-16
3. Ending the session or clearing the pane removes its native jobs from `tmux-agent jobs` and clears `⧗ N jobs`.
   pass 2026-12-16

Old test: `tmux-agent/internal/agent/claude/claude_test.go` — `TestReadHook` (`stop with subagents`, `stop with its turn`) expected `Event.ActiveJobs` to be empty; updated to expect the normalized `ActiveJobs` populated by Entry 2.

Tests: `TestStopActiveJobs` (`tmux-agent/internal/agent/claude/claude_test.go`, `tmux-agent/internal/agent/agy/agy_test.go`), `TestJobsNativeViewClaude` and `TestJobsNativeViewAgy` (`tmux-agent/internal/contract/jobs_test.go`).

### feature: tmux-agent jobs that survive a move and can be given to another running agent

What changes:
- Add `tmux-agent job` subcommands:
  - `tmux-agent job run [--target TARGET] [--name NAME] [--json] -- CMD [ARGS...]`: run a command in the background owned by tmux-agent, delivering its exit status and output summary to the target agent via `send` when it finishes.
  - `tmux-agent job watch [--target TARGET] [--name NAME] [--json] -- CMD [ARGS...]`: run a long-lived watcher whose stdout lines/events are delivered to the target agent via `send` (does not hold `send --wait`).
  - `tmux-agent job give ID TARGET [--json]`: reassign a running job to another running agent (by pane, window name, or `SESSION:WINDOW`); exit 4 if no agent runs in `TARGET` or `ID` is unknown.
  - `tmux-agent job cancel ID [--json]`: stop a running tmux-agent job.
- Because tmux-agent jobs target the pane (not the agent's internal session ID), they do not block `@agent_handoff move` and deliver to the new session after the move.
- Document `tmux-agent job` and `tmux-agent jobs` in `tmux-agent --help` and the agent tool help.

Checks:

1. Start a `tmux-agent job run` targeting a Claude Code pane with `@agent_handoff move`: the move runs (not skipped for background jobs), switches to the new session, and when the job exits its completion is delivered to the new session.
   pass 2026-12-16
2. Start a `tmux-agent job run` targeting agent A, then run `tmux-agent job give <id> <agent-B>`: `tmux-agent jobs` and the panel count (`⧗ 1 job`) move from A to B; when the job exits, B receives the notification and A does not.
   pass 2026-12-16
3. Start a `tmux-agent job watch` targeting agent A, give it to agent B (e.g. Claude Code -> agy): subsequent output lines are delivered to B.
   pass 2026-12-16
4. `tmux-agent job cancel <id>` stops the job, removes it from `tmux-agent jobs`, and clears its count from the panel.
   pass 2026-12-16

Tests: `TestManagedJobSurvivesMove`, `TestManagedJobGive`, `TestManagedJobWatchGive`, `TestManagedJobCancel` (`tmux-agent/internal/contract/jobs_test.go`).

## Review

Review 1 (subagent code review of `8ebe697`):
- Real: `SyncPaneJobsLabel` called `Core.Report` without holding `e.lock(ctx)` — fixed by acquiring `defer e.lock(ctx)()` in `SyncPaneJobsLabel`.
- Real: `live.heldEnd()` fell back to `JobsToken` when `@agent_jobs` was empty, which could turn a managed job into `@agent_held=tasks` when a hook/nested-held turn ended — fixed by reading only `@agent_jobs` in `heldEnd()`.
- Real: `watch.go:newChat` (agy `/new` or `/clear`) and `hook.go:sessionStart` cleared `@agent_jobs` without refreshing the panel `⧗ N jobs` label — fixed by reporting `jobsLabel(e.managedJobCount(e.Pane))` in both.
- Real: `agy.ReadHookEnv` left a synthetic `task` shell job in `ActiveJobs` when `fullyIdle: false` was caused by running subagents — fixed by clearing the synthetic job when `len(ev.Subagents) > 0`.
- Edge: `runShellWorker`/`runWatchWorker` used `CommandContext(sigCtx, ...)` bypassing graceful group `SIGTERM -> 2s -> SIGKILL` and lacked a `done` guard in `runWatchWorker` — fixed with `context.WithoutCancel(sigCtx)` and a `done` channel.
- Edge: `jobGive` did not prune dead worker PIDs — fixed by checking `agent.JobProcessAlive(j.PID)` and pruning stale records.
- Edge: item text wrote `ID TARGET [--json]` while CLI expects flags before positional args (`[--json] ID TARGET`) — documented in `--help`.
- Old test (`claude_test.go` `TestReadHook`): justified.

## Notes
