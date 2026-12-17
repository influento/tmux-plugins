# w-hold-files-never-go-261217-2157 — hold files never go

## Why

From the backlog:

Hold files never go (bug): `prompts-<server>-<pane>.json` in the
runtime folder stays after its pane closes (a launcher's end drops the
held prompts only while the pane lives), and a typed prompt stays in it
until the next hold on that pane. On 2026-12-17 the folder had 55 such
files back to 2026-12-04, three with prompts never typed (%88, %222,
%271, all panes now gone). Not shown whether those three were stranded
by a second watcher, as %188's were.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

Ship one item at a time: other items run beside this one, and `make release` races when two ship at once. Before `workbench merge --yes`, wait until no `make release` runs (`pgrep -f 'make release'`).

User: go on run agents for them. claude for odds agy for even (2026-12-17)

## Entries

### bug: remove hold files after typing and when panes close

What was wrong: `prompts-<server>-<pane>.json` in the runtime folder was left behind after a held prompt was typed (until another prompt was held on that pane) and after a pane closed (a launcher's `finish` returned early when the pane was gone, and `SweepAgents` only inspected live panes).

Root cause:
- `heldStep` always recorded `Typed` in `prompts-<server>-<pane>.json`, even for prompts without `--wait` that nothing reads, and set `@agent_prompt_held` to empty while leaving `w.heldNext = 0`; since `heldStep` returns early when `l.promptsHeld == 0`, the typed entry was never pruned. `HeldPrompt` also read a `Typed` entry without removing it.
- `Env.finish` returned early when `e.readLive` failed with pane-gone before calling `dropHeldPrompts`.
- `Env.SweepAgents` only operated on panes returned by `list-panes -a`, never pruning `prompts-<server>-<pane>.json` files of closed panes or dead tmux servers, nor expired typed entries.

Checks:
- `go test -race ./tmux-agent/internal/agent -run 'TestHeldPromptFileRemoved'` passes: hold file is removed immediately when a non-wait prompt is typed, immediately when a `--wait` prompt is read via `HeldPrompt`, and after `typedKeep` when a `--wait` prompt is never read.
  Test: TestHeldPromptFileRemoved
- `go test -race ./tmux-agent/internal/agent -run 'TestSweepPrunesHeldFiles'` passes: `SweepAgents` removes hold files of closed panes (emitting dropped events for waiting prompts), removes hold files of dead tmux servers, and prunes expired typed entries on live panes while leaving live waiting prompts intact.
  Test: TestSweepPrunesHeldFiles
- `go test -race ./tmux-agent/internal/contract -run 'TestPromptHeldPaneClosed'` passes: closing a pane whose launcher runs with a held prompt removes `prompts-<server>-<pane>.json`.
  Test: TestPromptHeldPaneClosed

Failed before:
- `TestHeldPromptFileRemoved/non-wait_typed`: `promptheld_test.go:213: hold file .../prompts-253-0.json still exists after typing non-wait prompt (err=<nil>)`
- `TestHeldPromptFileRemoved/wait_consumed`: `promptheld_test.go:247: hold file .../prompts-251-0.json still exists after HeldPrompt consumed typed record (err=<nil>)`
- `TestHeldPromptFileRemoved/wait_expired`: `promptheld_test.go:278: w.heldNext = 0s after typing wait prompt, want > 0 to schedule prune`
- `TestSweepPrunesHeldFiles`: `promptheld_test.go:342: closed pane hold file .../prompts-247-99999.json still exists after SweepAgents (err=<nil>)`
- `TestPromptHeldPaneClosed`: `promptheld_test.go:600: timed out after 5s waiting for hold file to be removed after pane close`

## Review

Review 1 (at `a07e7da`): no bugs found; no existing tests changed.

## Notes
