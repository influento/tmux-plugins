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
- A process in a live box whose start time cannot be read counts as old, so it shows: hiding it could lose it.
- Investigation of the `_` row seen during `workshop-claude`'s test: nothing in `tmux-agent` skips `bash -c` or synthesizes `_` (`formatProcCommand` only emits `_` if `comm` or `filepath.Base(argv[0])` is literally `_`, e.g. a proctitle containing `/` ending in `/_` or `exec -a _`); `workshop-claude` confirmed its test suite passes `_` as `$0` to `bash -c` 86 times and sets neither `comm` nor `argv[0]` to `_`. Hardening `formatProcCommand` against proctitles with spaces/`/` and empty `argv[0]` covers any naming bug in `tmux-agent`.

Checks:
- `go test -race ./tmux-agent/internal/agent/... -run TestBoxEscapedProcesses` passes, verifying:
  - In a live box, descendants of the live agent process (e.g. `zsh` -> `timeout` -> `sleep`) never appear, even when older than 60 s.
  - In a live box, escaped processes (orphaned to pid 1 or a user manager pid outside the box) do not appear at 59 s old and appear at 60 s old.
  - In a detached box (agent gone) and during launcher exit (`finish()` with agent exited), non-helper processes appear immediately even when under 60 s old.
  - `formatProcCommand` keeps proctitles with spaces and `/` intact and does not turn an empty `argv[0]` into `.`.
  pass 2026-12-17 da6732d, 26ae12b
- `go test -race ./tmux-agent/internal/cli/... -run TestBoxEscapedInvariant` passes, verifying the invariant through `tmux-agent procs --json`: a process that remains a child of the live agent never shows, while a process that detaches from a tool call is hidden before 60 s, shows at 60 s, and stays visible after the tool call ends.
  pass 2026-12-17 da6732d, 26ae12b
- `go test -race ./tmux-agent/internal/agent/... -run TestBox && go test -race ./tmux-agent/internal/cli/... -run TestBox` passes (all existing box tests remain green).
  pass 2026-12-17 da6732d, 26ae12b

Failed before:
- `TestBoxEscapedProcesses/live_box`: `at 59 s: [102 103 104 105 106 107], want none`
- `TestBoxEscapedProcesses/command/proctitle_ending_in_a_path`: `formatProcCommand = "0", want "sshd: user@pts/0"`
- `TestBoxEscapedProcesses/command/empty_argv[0]`: `formatProcCommand = ". --flag", want "worker --flag"`
- `TestBoxEscapedInvariant`: `at 1 h: map[19322:… 19323:… 19326:…], want only the escaped pid 19326 with its start (agent 19320, child 19322, tool 19323)`

### feature: `tmux-agent procs --all` lists every process in the boxes, unfiltered

User: yes; for the processes showed in sidebar all is out. its just an extra flag when its needed (2026-12-17)
User: send it to worker agent then (2026-12-17, on the review's edge: no per-process field)

What changes: `tmux-agent procs --all [--json] [TARGET]` lists, for each live and detached box, every process but the launcher, the agent process itself, `tmux-agent` helpers and their trees, and zombies: the agent's descendants and escaped processes of any age. Without `--all`, `procs` is the bug entry's filtered list, which the panel uses. Same JSON shape and `version` (1). Workbench (workshop 7ca0a29) stops the processes of a box whose folder is in the item's worktree at `merge` and `drop`, and needs those an agent still holds.

Decision:
- The agent process itself stays out of `--all`: it is the agent, not what it left, and its folder is the worktree that workbench cleans.
- `--all` lists another live agent's running commands whose folder is in the worktree, with no field to tell them apart: workbench may stop them at a merge or drop, as the worktree goes right after and they would fail anyway; it never stops an agent itself.

Outside:
- workshop's workbench passes `--all` (falling back to plain `--json` on an older tmux-agent), and leaves out its own process and its ancestors: the tool call's shell that runs `workbench merge` is in the agent's tree, its folder can be in the worktree.

Checks:
- `go test -race ./tmux-agent/internal/cli/... -run TestProcsAll` passes: with a live box (a real launcher, the agent, its child, a tool call, a daemon escaped 1 s before), `procs --all --json` lists the child, the tool call and the daemon, not the launcher nor the agent; plain `procs --json` at the same moment lists none of them; both have the same JSON fields and `version`.
  pass 2026-12-17 26ae12b
- `go test -race ./tmux-agent/internal/cli/... -run TestBox` passes.
  pass 2026-12-17 26ae12b

Old test: tmux-agent/internal/agent/box_test.go — `TestBoxListAndMetadata` and `TestBoxOtherServerNotDetached` call `ListBoxes(ctx, false)`: it takes the `--all` switch now; what they expect is unchanged.

Failed before:
- `TestProcsAll`: `box_test.go:386: procs [--all --json]: usage`

## Review

Review 1 (fd8ecb7): no bug shown. It ran the branch's `procs --json` on a real live box: tool calls never listed, escaped processes hidden at 46 s and listed at 66 s, detached boxes listed whole. Both old test files only gain new tests. The `procs --all` entry came after it.

Review of `procs --all` (fd8ecb7..26ae12b, by the agent `tmux-plugins-claude` at the user's word, run on the live machine at 20c712c): no bug found.
- Edge: `--all` also lists another live agent's running tool calls whose folder is in the worktree (the reviewer's own `zsh -c …`, `python3` in this worktree); a merge then would stop them. A per-process field (under its box's live agent or not) would let workbench spare them. Edge, no change: the user's decision (2026-12-17, "send it to worker agent then"), see the entry's Decision.
- Edge: the shell that runs `workbench merge` is listed; workshop never stops workbench or its parents (Outside line).

## Notes

User: yes (2026-12-17, merge)

- The merge's checks failed on `TestDashboardColumns` (contract, outside this item): `at 300×60 the screen has 40 lines … want block 8's foot on line 60 at most`; alone it passed. It reads the dashboard's first frame half drawn. Deleted, with a backlog entry.
User: go on remove it (2026-12-17)
