# w-tmux-agent-a-turn-stays-working-while-its-agent-aw-261210-1514 — tmux-agent: a turn stays working while its agent awaits a background task

## Why

An agent (agy, Claude Code) can end a turn with a placeholder ("running ts-gate, I will report back") while a background task runs, then wake itself when the task ends and give its real answer in a new turn. tmux-agent shows the pane done at the placeholder and notifies; `send --wait` returns the placeholder. The proj-a coordinator worked around it with 151 agy timers, 166 `tmux-agent read` polls and extra "report your result" prompts (agent-b ended 146 of 222 turns with a task running). One rule for every agent: the pane stays working until the agent is really done.

User: "Looks good to me. Ask also that agent to approve those. And yeah, you can start." (2026-12-10)
Advisor tmux-plugins-agy: "Approve. Both items are clean, consistent across agents, and well-checked." (2026-12-10)

## Entries

### feature: a turn held by the agent's background tasks (core, every agent)

What changes: an event at a turn end says whether the agent awaits a background task it will wake on (a bool on `agent.Event`, apart from `Subagents`: no ⑂N, no `subagents fill`). Such a turn end stays working, held as `@agent_held tasks` (a third holder beside `hook` and runs). The next turn end with none ends the turn. A cancel (it wins over the hold), a prompt of the user's and the session end drop the hold, as the other holds. The watcher's idle look (agy's `runState`, Claude Code's status file) does not end a turn held by tasks. The held end sends no done notification and carries no interim asks.

Checks:
- Command: `go test -race -run TestTurnHeldByTasks ./tmux-agent/internal/agent/` — prints `ok`
- Command: `go test -race -run TestCanceledTurnNotHeldByTasks ./tmux-agent/internal/agent/` — prints `ok`
- Command: `go test -race -run TestWatchKeepsTasksHold ./tmux-agent/internal/agent/` — prints `ok`
- Command: `go test -race -run TestSendWaitGetsAnswerAfterTasks ./tmux-agent/internal/contract/` — prints `ok`: `send --wait` prints the later turn's answer, not the placeholder
- Person: an agy pane runs a 60 s background task and reports back. The panel shows it working until the report, and a `send --wait` from another agent prints the report, not the placeholder.

### feature: agy tells the non-daemon background tasks it awaits

What changes: a Stop that leaves running background tasks that are not daemons (`IsDaemon: true`) counts as awaiting, from Stop's `fullyIdle`, with the transcript as the fallback. Before the code, capture real Stop payloads in an isolated probe (a `mktemp -d` git repo with `.agents/hooks.json`, `agy -p` on flash_lite, one non-daemon and one daemon task): whether `fullyIdle: false` is emitted, and whether daemons count.

Checks:
- Command: `go test -race -run TestStopAwaitsTasks ./tmux-agent/internal/agent/agy/` — prints `ok`

Decision: daemon tasks (dev servers, watchers, standing timers) do not hold a turn.

### feature: Claude Code's running background shells hold its turn

What changes: a Stop whose `background_tasks` lists running shells (not Monitor) counts as awaiting. This replaces the rule that background shells never count.

Checks:
- Command: `go test -race -run TestStopAwaitsShells ./tmux-agent/internal/agent/claude/` — prints `ok`

Decision: a dev server started as a Claude Code background shell holds the pane working until it exits, or the user prompts or cancels (5 days of transcripts: 67 of 75 background shells ended by themselves; the 8 others were until-loops and a release, none a dev server).

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
