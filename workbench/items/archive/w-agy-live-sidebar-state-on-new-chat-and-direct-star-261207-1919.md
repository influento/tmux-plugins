# w-agy-live-sidebar-state-on-new-chat-and-direct-star-261207-1919 — agy live sidebar state on new chat and direct start

## Why

`agy` does not emit `SessionStart` until the user submits their first prompt, and has no `SessionEnd` hook. Because of that, two things lag in the sidebar until a prompt is sent:
1. Running `/new` or `/clear` inside a running `agy` leaves the previous conversation's context, tokens, model, and age on the sidebar.
2. Starting `agy` directly in a pane (not through `tmux-agent run`) leaves the pane without a git `repo` label, so the sidebar places it outside its repository group.

User: "go on" (2026-12-07)
User: the checks print `ok`, not `PASS`: "yes" (2026-12-07)

## Entries

### feature: live-clear stale agy state when a new empty chat opens

What changes: Add a welcome-screen check on the `agy` adapter (detecting the `Antigravity CLI` welcome banner with an empty prompt and no conversation lines) and have the watcher clear stale session state (`@agent_context`, `@agent_context_tokens`, `@agent_session`, `@agent_transcript`, `@agent_state`, `@attention*`, age) while keeping `@agent` and the git `@labels` when an idle `agy` pane returns to the empty chat screen.

Checks:
- Command: `go test -race -run TestWatchClearsEmptyChat ./tmux-agent/internal/agent/...` — prints `ok`
  pass 2026-12-07 46dc747
- Command: `go test -race -run TestEmptyChatScreen ./tmux-agent/internal/agent/agy/...` — prints `ok`
  pass 2026-12-07 46dc747
- Person: In a running `agy` pane that has context shown in the sidebar, run `/new` (or `/clear`) and verify the sidebar drops the old token count, percentage, and age without needing to send a prompt.
  User: "you've tested it I hope so I trust you. I see bugs after merge" (2026-12-07)

Failed before:
- `TestWatchClearsEmptyChat`: `watch_test.go:645: timed out after 5s waiting for the old session's state gone`
- `TestEmptyChatScreen`: `a.EmptyChat undefined (type agy.Agy has no field or method EmptyChat)`

Decision: the watcher wakes on agy's `history.jsonl`, which agy writes at `/new` and `/clear` (seen on agy 1.5.25); it does not poll the screen.
Decision: a working turn's screen is not looked at; the old session's record ends as exited, and its `@revive_cmd` and the window title it gave go, as at Claude Code's `/clear`. Held prompts stay.

### feature: set git repo label immediately for directly-started agy panes

What changes: When `tmux-agent` sweeps panes (`SweepAgents`) and finds a pane running a known agent command (e.g. `agy`) that has no git `@labels` yet, set its git label from the agent process's cwd (or pane cwd) so it is grouped under its repository in the sidebar immediately, before its first prompt.

Checks:
- Command: `go test -race -run TestSweepLabelsDirectAgent ./tmux-agent/internal/agent/...` — prints `ok`
  pass 2026-12-07 46dc747
- Person: Open a plain shell in a git repo, run `agy` directly (without sending a prompt), and verify the sidebar places it under that repo's section immediately.
  User: "you've tested it I hope so I trust you. I see bugs after merge" (2026-12-07)

Failed before:
- `TestSweepLabelsDirectAgent`: `sweep_test.go:72: agent "", want fakeagent`

Decision: the pane also gets `@agent` and the folder its agent process runs in, as a launcher's pane does, so the sweep lets the label go when the agent exits before its first prompt. The label comes at the next `seen`, `status` or `sweep`, not at the agent's start.

## Review

- Review 1, finding 1 (real, 1 of 6 live rounds): after `/new` the old session could stay until the first prompt. agy writes `history.jsonl` before it draws the empty chat, and the watcher looked once. Fixed: after a file change the watcher looks again, 6 times 500 ms apart; `TestWatchClearsEmptyChat` now draws the chat after the write's look (before the fix: `watch_test.go:665: timed out after 5s waiting for the old session's state gone`).

## Notes

User: merge: "yes" (2026-12-07)
