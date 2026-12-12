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
  pass 2026-12-12 aa3f145

Failed before: `revive_test.go:227: @revive_cmd = "", want "tmux-agent revive agy 11111111-2222-4333-8444-555555555555"`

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
  pass 2026-12-12 aa3f145

Failed before: `revive_test.go:236: @agent_session = "", want "11111111-2222-4333-8444-555555555555"`

### bug: a start that resumes an agy session waits out its timeout

What was wrong: found in this item, before it shipped: once the launch
gives a resumed pane its transcript, the watcher no longer looked for
agy's input box, so `tmux-agent start -- agy --resume <id>` waited out its
timeout and failed.

Root cause: the watcher's look ran `checkStartup` only for a pane with no
transcript yet (`watch.go`).

User: "go on" (2026-12-12), to approve this entry and its check, and to merge.

Checks:

- `go test ./tmux-agent/internal/contract -run TestAgyLazyStartResumed`
  prints `ok`: `start -- agy --resume <id>` of a session with a recorded
  transcript exits 0 once the stub draws its input box.
  pass 2026-12-12 aa3f145

Failed before: `lazy_start_test.go:121: start exit 1 after 5.011757787s: tmux-agent start: agy in %1 is not ready after 5s`

### bug: TestReattachLandsOnTheTtysSession fails at times after kill-server

Escaped from: w-tmux-revive-a-terminal-restores-onto-a-server-not-261212-0101

What was wrong: `workbench merge` failed with `attach_test.go:170: timed out
after 5s waiting for the server to go`; the same code passed `make test`
before.

Root cause: the test helper `clientsBeforeDeath` waited for no server to
answer after `kill-server`, but a terminal's `tmux-revive attach` starts a
new server as soon as the old one dies; a poll after that start never sees
the gap. It now waits until the server that answers, if any, is not the
killed one (`#{pid}`). `TestAttachWithoutReattachIgnoresTheTty` uses the
same helper.

User: "fix it" (2026-12-12).

Checks:

- With a 1 s pause added after the helper's `kill-server` (a repro, not
  kept), `go test ./tmux-revive/internal/revive -run
  'TestReattachLandsOnTheTtysSession$|TestAttachWithoutReattachIgnoresTheTty$'`
  prints `ok`.
  pass 2026-12-12 867c552

Failed before: `attach_test.go:171: timed out after 5s waiting for the server to go` (both tests, with the pause, at load 1.75)

Old test: tmux-revive/internal/revive/attach_test.go — `clientsBeforeDeath` waited for no server at all; it now waits for the killed server to be gone, as a terminal may start the next one.

Decision: no guard keeps the pause: it costs 1 s in each of the two tests, and fails the old code only while a restore takes under 1 s.

## Review

Review 1 (2026-12-12, 9daf10b): no findings. The reviewer revived four real agy sessions on a private server: the resume command, the session and the share were there before any prompt, no empty-chat end, the save kept the command, and a resumed `start` exited 0.

## Notes
