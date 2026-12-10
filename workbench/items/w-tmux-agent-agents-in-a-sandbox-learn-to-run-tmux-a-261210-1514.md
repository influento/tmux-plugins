# w-tmux-agent-agents-in-a-sandbox-learn-to-run-tmux-a-261210-1514 — tmux-agent: agents in a sandbox learn to run tmux-agent outside it

## Why

Inside agy's sandbox, tmux-agent fails with tmux's "directory /tmp/tmux-1000 has unsafe permissions" (5 times in the proj-a coordinator) or "tmux-agent: command not found", and the agent finds the way out (BypassSandbox) only by retrying. The agent should know it from the start, and the error should say what to do.

User: "Looks good to me. Ask also that agent to approve those. And yeah, you can start." (2026-12-10)
Advisor tmux-plugins-agy: "Approve. Both items are clean, consistent across agents, and well-checked." (2026-12-10)

## Entries

### feature: a tmux error from a sandbox says to run outside it

What changes: a tmux call that fails with "unsafe permissions" adds a hint to run the command outside the sandbox, in `internal/tmux`, so tmux-agent, tmux-revive and tmux-warp all give it.

Checks:
- Command: `d=$(mktemp -d); mkdir -m 777 "$d/tmux-$(id -u)"; TMUX= TMUX_TMPDIR="$d" bin/tmux-agent list 2>&1 | grep -c sandbox` — prints `1`

### feature: an adapter adds its note to the commands text an agent gets

What changes: an optional adapter interface (`ToolNoter`) adds one line to the tmux-agent commands text each session start (and compaction) tells the agent. agy's line says to run tmux-agent with `BypassSandbox: true`. Claude Code gets none today; it can use the same interface if its sandbox needs it.

Checks:
- Command: `go test -race -run TestToolNote ./tmux-agent/internal/agent/...` — prints `ok`

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
