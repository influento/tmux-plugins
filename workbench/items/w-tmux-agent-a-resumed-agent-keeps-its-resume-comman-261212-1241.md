# w-tmux-agent-a-resumed-agent-keeps-its-resume-comman-261212-1241 — tmux-agent: a resumed agent keeps its resume command and panel row before its first prompt

## Why

An agent that tmux-revive brought back must survive the next server death
too, and show in the panel as the agent it is, also before its first
prompt. agy sends its first hook only at its first prompt, so until then a
resumed agy pane had no resume command (the snapshot saved it as a plain
shell) and no row beyond its name.

User: "advice with tmux-plugins-agy on both and if all good then 1. go on 2. go on" (2026-12-12). tmux-plugins-agy approved both entries and their checks, with A1's check on the pane option only: the contract package cannot import tmux-revive, whose own tests cover saving `@revive_cmd`.

## Entries

### bug: a resumed run has no resume command until its first hook

What was wrong: the agy window `hand`, revived at 02:36, had no
`@revive_cmd` hours later, so tmux-revive's snapshots saved it as a plain
shell: a second server death would have lost its session. Claude Code is
not affected: its SessionStart hook comes at once.

Root cause: the launcher clears `@revive_cmd` at every launch
(`launch.go`), and only a session's hook sets it again (`hook.go`); agy's
first hook comes at its first prompt.

Checks:

- `go test ./tmux-agent/internal/contract -run TestReviveKeepsReviveCmdBeforeAHook`
  prints `ok`: a stub agent that sends no start hook is revived with
  `tmux-agent revive agy <id>`; before any prompt its pane has
  `@revive_cmd` = `tmux-agent revive agy <id>`.

Decision: when agy opens another session than the one resumed, its first
hook replaces the command; the run's end clears it as today.

### feature: a resumed agent's panel row before its first prompt

What changes: the same launch fills `@agent_session`, `@agent_transcript`,
the model and the context share from the session's record, when the record
has a transcript; the panel row then shows them before the first prompt.

Checks:

- `go test ./tmux-agent/internal/contract -run TestRevivedRowBeforeAHook`
  prints `ok`: before any prompt the revived pane has `@agent_session` =
  `<id>` and the context share read from its transcript.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
