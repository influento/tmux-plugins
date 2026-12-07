# w-agy-live-sidebar-state-on-new-chat-and-direct-star-261207-1919 — agy live sidebar state on new chat and direct start

## Why

`agy` does not emit `SessionStart` until the user submits their first prompt, and has no `SessionEnd` hook. Because of that, two things lag in the sidebar until a prompt is sent:
1. Running `/new` or `/clear` inside a running `agy` leaves the previous conversation's context, tokens, model, and age on the sidebar.
2. Starting `agy` directly in a pane (not through `tmux-agent run`) leaves the pane without a git `repo` label, so the sidebar places it outside its repository group.

User: "go on" (2026-12-07)

## Entries

### feature: live-clear stale agy state when a new empty chat opens

What changes: Add a welcome-screen check on the `agy` adapter (detecting the `Antigravity CLI` welcome banner with an empty prompt and no conversation lines) and have the watcher clear stale session state (`@agent_context`, `@agent_context_tokens`, `@agent_session`, `@agent_transcript`, `@agent_state`, `@attention*`, age) while keeping `@agent` and the git `@labels` when an idle `agy` pane returns to the empty chat screen.

Checks:
- Command: `go test -race -run TestWatchClearsEmptyChat ./tmux-agent/internal/agent/...` — prints `PASS`
- Command: `go test -race -run TestEmptyChatScreen ./tmux-agent/internal/agent/agy/...` — prints `PASS`
- Person: In a running `agy` pane that has context shown in the sidebar, run `/new` (or `/clear`) and verify the sidebar drops the old token count, percentage, and age without needing to send a prompt.

### feature: set git repo label immediately for directly-started agy panes

What changes: When `tmux-agent` sweeps panes (`SweepAgents`) and finds a pane running a known agent command (e.g. `agy`) that has no git `@labels` yet, set its git label from the agent process's cwd (or pane cwd) so it is grouped under its repository in the sidebar immediately, before its first prompt.

Checks:
- Command: `go test -race -run TestSweepLabelsDirectAgent ./tmux-agent/internal/agent/...` — prints `PASS`
- Person: Open a plain shell in a git repo, run `agy` directly (without sending a prompt), and verify the sidebar places it under that repo's section immediately.

## Review

## Notes
