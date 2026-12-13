# w-tmux-agent-held-prompt-to-a-fresh-agy-waits-for-it-261213-2033 — tmux-agent: held prompt to a fresh agy waits for its first prompt

## Why

A message one agent sends to a freshly started agy must reach it once agy
can take it (after its trust dialog), not only after the user's own first
prompt.

User: "yeah. discuss with tmux-plugins-agy the fix and apply it (right in main just create item for it)", 2026-12-13

## Entries

### bug: a held prompt to agy before its first hook is never typed

What was wrong: an agent sent to a freshly started agy while agy showed
its trust dialog. send held the prompt, and it stayed held after the user
answered the dialog, with no flag on the pane. It went in only 3 s after
the user's own first prompt ("hey", 22:22:35; typed 22:22:38).

Root cause: the watcher's `look` returned before `heldStep` while the pane
had no transcript. agy sends its first hook (SessionStart) only at its first
prompt, so a new agy chat has no transcript, and no look typed the prompt or
flagged the pane "waits for the input box". Claude Code's SessionStart hook
sets the transcript at launch, so it was not affected.

Checks:

- `go test -race -run TestPromptHeldAgyFresh ./tmux-agent/internal/contract/`
  prints `ok`: an agy stand-in that sends no hook before its first prompt
  shows a dialog, gets a held prompt, is flagged `prompt from <window> waits
  for the input box`, and gets the prompt once it shows an empty box.
  fail before the fix, 2026-12-13, f9f2eac
  pass, 2026-12-13

Failed before: `promptheld_test.go:454: timed out after 3s waiting for the flag needs-you prompt from proj-a-caller waits for the input box`

Decision: the watcher of a pane whose agent left stops its held-prompt timer
(tmux-plugins-agy's point in the review of the plan).

## Review

Reviewed by tmux-plugins-agy at the user's word ("just ask tmux-plugins-agy to
review it", 2026-12-13), in place of `workbench review`: no findings.

## Notes

Plan reviewed by tmux-plugins-agy before the code: agy's startup screens
show no box `Draft` reads as empty, a prompt typed before the first hook
fires SessionStart and PreInvocation (the receipt), and `claimPrompt` with no
session is what an unheld send to a fresh agy does already.
