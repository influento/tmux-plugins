# w-only-show-escaped-processes-in-live-boxes-261216-2247 — Only show escaped processes in live boxes

## Why

Stop `▣ N`, the open row's process list, and `tmux-agent procs` from counting a live agent's own foreground tool calls and child processes, while guaranteeing that nothing started by an agent is lost: in a live box, only processes that escaped the agent's process tree count once they are 60 s old; detached boxes (agent gone) still show everything immediately.

User: I approve that (2026-12-17)

## Entries

### bug: Live boxes count the agent's own child processes and short-lived daemons

Escaped from: w-processes-in-the-panel-261216-1839

What was wrong:
- `▣ N`, the open row's process list, `tmux-agent procs`, and `tmux-agent box give` counted every process in a live box except the launcher, the direct agent process, `tmux-agent` helpers, and zombies. That included the agent's own foreground tool calls (`zsh -c source …`, `timeout`, `jobgate`, `bash`, test `tmux` servers) and background shells.
- Short-lived daemons in a live box flashed immediately instead of waiting until 60 s old.
- `formatProcCommand` ran `filepath.Base` on `argv[0]` unconditionally, mangling proctitles containing spaces and `/` (and turning an empty `argv[0]` into `.`).

Root cause:
- `Env.boxProcesses` in `tmux-agent/internal/agent/box.go` excluded only the direct agent process (`p.ppid == boxPID && isAgentProc(...)`), not its descendants, and applied no 60 s minimum age for escaped processes in a live box.
- `formatProcCommand` applied `filepath.Base(argv[0])` without checking that `argv[0]` is a non-empty path without whitespace.

Decision:
- When a live agent process is present under the launcher, exclude the agent process and all of its descendants (processes whose ancestor chain inside the box reaches that agent process), and include remaining (escaped) processes only once `now - started >= 60` seconds.
- When no live agent process is present in the box (a detached box, or during launcher `finish()` after the agent has exited so `notifyLeftover` still catches newly left-behind processes), include every non-launcher, non-helper, non-zombie process immediately with no 60 s threshold.
- Investigation of the `_` row seen during `workshop-claude`'s test: nothing in `tmux-agent` skips `bash -c` or synthesizes `_` (`formatProcCommand` only emits `_` if `comm` or `filepath.Base(argv[0])` is literally `_`, e.g. a proctitle containing `/` ending in `/_` or `exec -a _`); `workshop-claude` confirmed its test suite passes `_` as `$0` to `bash -c` 86 times and sets neither `comm` nor `argv[0]` to `_`. Hardening `formatProcCommand` against proctitles with spaces/`/` and empty `argv[0]` covers any naming bug in `tmux-agent`.

Checks:
- `go test -race ./tmux-agent/internal/agent/... -run TestBoxEscapedProcesses` passes, verifying:
  - In a live box, descendants of the live agent process (e.g. `zsh` -> `timeout` -> `sleep`) never appear, even when older than 60 s.
  - In a live box, escaped processes (orphaned to pid 1 or a user manager pid outside the box) do not appear at 59 s old and appear at 60 s old.
  - In a detached box (agent gone) and during launcher exit (`finish()` with agent exited), non-helper processes appear immediately even when under 60 s old.
  - `formatProcCommand` keeps proctitles with spaces and `/` intact and does not turn an empty `argv[0]` into `.`.
- `go test -race ./tmux-agent/internal/cli/... -run TestBoxEscapedInvariant` passes, verifying the invariant through `tmux-agent procs --json`: a process that remains a child of the live agent never shows, while a process that detaches from a tool call is hidden before 60 s, shows at 60 s, and stays visible after the tool call ends.
- `go test -race ./tmux-agent/internal/agent/... -run TestBox && go test -race ./tmux-agent/internal/cli/... -run TestBox` passes (all existing box tests remain green).

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
