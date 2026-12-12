# w-tmux-revive-a-server-stopped-on-purpose-stays-stop-261212-1241 — tmux-revive: a server stopped on purpose stays stopped

## Why

Since v0.4.7 and dotfiles' tmux-attach retry, every open window brings the
server back after any death, also one the user stopped on purpose: a
window cannot tell the two apart (the client exits 1 either way). The user
gets one command that stops tmux and keeps it stopped in the windows that
were open; a terminal opened later restores as always.

User: "advice with tmux-plugins-agy on both and if all good then 1. go on 2. go on" (2026-12-12). tmux-plugins-agy approved both entries and their checks.

## Entries

### feature: `tmux-revive stop`

What changes: `tmux-revive stop` saves, captures the scrollback, writes a
mark (`$XDG_RUNTIME_DIR/tmux-revive/stopped`, with its time), then kills
the server. Run from an agent's pane (`$TMUX_PANE` has `@agent`) it
refuses: it exits non-zero and leaves the server running.

Checks:

- `go test ./tmux-revive/internal/revive -run TestStopRefusesAnAgentPane`
  prints `ok`: from a pane with `@agent`, `stop` exits non-zero, writes no
  mark, and the server still runs.

Decision: with no server running, `stop` writes no mark.

### feature: the windows that were open stay closed after a stop

What changes: `tmux-revive attach --reattach` (the retry tmux-attach runs
in a window that was open) that finds a mark younger than 60 s does not
restore and exits 0, so tmux-attach closes the window. `--reattach` never
deletes the mark (the other windows still need it); `markReady` and a plain
`attach` delete it, and a plain `attach` after a stop restores as always.

Checks:

- `go test ./tmux-revive/internal/revive -run TestStopThenReattachDoesNotRestore`
  prints `ok`: after `stop`, `attach --reattach` exits 0, no server runs,
  and nothing was restored.
- `go test ./tmux-revive/internal/revive -run TestNewTerminalAfterStopRestores`
  prints `ok`: a plain `attach` after `stop` restores once, and the mark
  is gone.
- Person: on a demo server (its own `TMUX_TMPDIR`, `XDG_STATE_HOME` and
  `XDG_RUNTIME_DIR`) with three Ghostty windows running tmux-attach,
  `tmux-revive stop` closes all three, and none comes back.

Outside: dotfiles' headless-guard also refuses `tmux-revive stop` for
agents.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
