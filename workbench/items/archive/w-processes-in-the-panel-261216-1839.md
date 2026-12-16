# w-processes-in-the-panel-261216-1839 — Processes in the panel

## Why

Make processes that agents start or leave behind visible and manageable in the `tmux-agent` panel: show live process counts and details on agent rows, surface leftover boxes whose agent has exited under a `detached` group with kill/give/jump actions, allow transferring processes between boxes (and notifying the receiving agent), and notify when a session ends with processes still running.

User: yes (2026-12-16)

## Entries

### feature: Tie boxes to their session and list/move/kill box processes

What changes:
- Record each box in the session store (`Session.Box`) and in a per-box metadata record (`$XDG_STATE_HOME/tmux-agent/boxes/<box>.json` with `box`, `agent`, `session_id`, `window`, `window_id`, `pane`, `cwd`, `started`; updated on launch/session-start/window-rename and pruned once the box is gone).
- Add box inspection, process move (direct `cgroup.procs` write, because the user systemd manager rejects `AttachProcessesToUnit` on non-delegated scopes), and box kill (`SIGTERM` + brief grace + `cgroup.kill`) in `internal/agentbox` and `tmux-agent/internal/agent`, filtering out the launcher, the agent process, `tmux-agent` helpers and their children, and zombies.
- Add CLI commands (`tmux-agent procs [--json]`, `tmux-agent box kill <box>`, `tmux-agent box give <box|target> <target>`) where `give` moves the non-agent processes into the target agent's box and tells that agent what it now owns.

Decision: Direct `cgroup.procs` writes are used for `give` instead of systemd's `AttachProcessesToUnit`, because systemd's user manager returns `Process migration not available on non-delegated units.` on `agent-*.scope`. Direct writes work on existing and new scopes alike, and systemd removes the source scope when its last process leaves.

Checks:
- `go test -race ./internal/agentbox/...` passes, covering listing boxes, reading processes, moving processes between cgroups, and killing a box.
  pass, 2026-12-16, working tree over cc9ac66
- `go test -race ./tmux-agent/internal/agent/... -run TestBox` passes, covering box-to-session persistence, filtering out the agent/launcher/helpers, detached box discovery, and `give` between a detached box and a live agent and between two live agents (including telling the receiving agent).
  pass, 2026-12-16, working tree over cc9ac66
- `go test -race ./tmux-agent/internal/cli/... -run TestBox` passes, covering `procs --json`, `box kill`, and `box give`.
  pass, 2026-12-16, working tree over cc9ac66

### feature: Show box processes and the detached group in the panel

What changes:
- On a live agent's row, show `▣ N` on line two when its box has `N > 0` non-agent processes; when the row is open under the cursor, list each process (command, age, folder).
- Add a `detached` group after the sessions (in tree view and state view) with one row per box whose agent is gone and that still has processes: main commands, source window (falling back to folder/box name for older boxes without metadata), and age; opening the row lists its processes.
- Panel keys: `ctrl-x` kills a detached box (and reloads), `ctrl-g` opens a live-agent picker to `give` the processes of a detached box or a live agent's box to another live agent, and `Enter` on a detached row jumps to its source window if that window still exists.

Checks:
- `go test -race ./tmux-agent/internal/attention/... -run TestPanelProcesses` passes, covering `▣ N` on closed rows, process details on open rows, and the `detached` group rows.
  pass, 2026-12-16, working tree over cc9ac66
- `go test -race ./tmux-agent/internal/cli/... -run TestPanelDetached` passes, covering `ctrl-x` kill, `ctrl-g` give picker, and `Enter` jump (when the window exists and when it is gone).
  pass, 2026-12-16, working tree over cc9ac66
- Live demo of the panel in a throwaway tmux server (`ghostty` via `swaymsg exec`) showing live agent rows with `▣ N` closed/open and the `detached` group with kill/give/jump; layout, colours, and key feel approved from screenshots.
  User: lgtm (2026-12-16)

### feature: Notify when a session ends with processes still running

What changes:
- When a launcher run finishes (or a sweep ends a pane whose agent is gone) and its box still has non-agent processes running, send a desktop notification naming the window and the leftover commands, and log an event—without delaying exit or killing the processes.

Outside: workshop repository (`workbench merge` and `workbench drop`): kill any processes still running in `agents.slice/agent-*.scope` boxes whose agents ran in the worktree being removed.

Checks:
- `go test -race ./tmux-agent/internal/contract/... -run TestEndWithLeftoverProcesses` passes, verifying that ending an agent that left a background process triggers `notify-send` naming the process, does not kill the process, and does not block exit.
  pass, 2026-12-16, working tree over cc9ac66

## Review

Reviewed by `wb-reviewer` at `b9b18e0` (2026-12-16):
- Finding 1 (real): an agent running in another tmux server showed as detached and `ctrl-x` killed it. Fixed: `ListBoxes` skips boxes whose `tmux-agent` launcher process (`boxPID`) is still alive even when not in the current server's panes, and `KillBox` refuses to kill a box with a live launcher (`TestBoxOtherServerNotDetached`).
- Finding 2 (real): `Enter` on a detached row jumped to an unrelated window when `window_id` was reused after a tmux server restart or across servers. Fixed: `BoxMeta` records `Server` (`#{socket_path}:#{pid}`) and `ReviveID` (`#{@revive_id}`), and `panelBoxes` only resolves `WindowID` when `Server` matches the current server lifetime or `ReviveID` matches a live window (`TestPanelDetached`).
- Finding 3 (edge): no leftover notification when the launcher ended because the tmux server itself died (`readLive` returned "no server running"). Fixed: `finish` calls `notifyLeftover` on any `readLive` error before returning.

## Notes
