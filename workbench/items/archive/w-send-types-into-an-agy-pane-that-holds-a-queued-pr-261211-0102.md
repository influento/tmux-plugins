# w-send-types-into-an-agy-pane-that-holds-a-queued-pr-261211-0102 — send types into an agy pane that holds a queued prompt

## Why

A prompt that the user gives an agy agent while it works must reach it
as the user wrote it. Today a `tmux-agent send` from another agent can
join the user's queued prompt and send both as one: on 2026-12-11 an agy
agent got the user's question and a peer's message joined without a space.

User: "Approve" the Why, the bug entry and its checks; add "a prompt waits
whenever tmux-agent cannot read the input box" to this item (2026-12-11).

## Entries

### spike: how agy shows and sends a prompt queued while it works

Questions:
- Where and how does agy 4 draw a prompt that the user submits during a
  turn (`capture-pane -p -e`): inside the input box, above it, grey?
- What does `agy.Draft` return on that screen, while the turn runs and
  after it ends?
- Does agy send the queued prompt at the turn's end? When does it not?
- What does Escape (`PrePasteKeys`) do to a queued prompt?

Findings:
- agy 1.5.28 draws each queued prompt above the input box's upper rule,
  grey (SGR 90): `▸ TEXT (alt+m to send immediately)`. The box stays
  empty, and the line under it says `  Press up to edit queued messages`
  in place of `? for shortcuts`. Seen on a private server, 2026-12-11.
- `agy.Draft` reads only the box, so it returns no draft on that screen.
- agy sends a queued prompt when the turn yields, also while a
  background task or subagent runs. agy's changelog (in the binary, found
  by tmux-plugins-agy) names cases where it stays queued: background work
  that holds the queue (the header then says `Waiting on …`), a subagent
  stuck as running, a failed turn. The 2026-12-11 case was not reproduced.
- agy's changelog: "a message you send while earlier messages are still
  queued now goes to the agent together with them, in order". That is
  the joined prompt: send's Enter submitted the queued prompt with it.
- Escape while agy works cancels the turn (`esc to cancel`); Up or `k`
  pulls queued prompts back into the box. send presses Escape only at an
  agent it reads as idle.
- From tmux-plugins-agy, checked in agy's binary strings on 2026-12-11:
  the footer is `Press %s to edit queued messages`, with the key as
  bound, and the queued line ends `to send immediately)`. A tip line can
  sit between a queued line and the box.

### bug: send types into an agy pane whose queued prompt waits

What was wrong: `tmux-agent send` to an idle agy whose user queued a
prompt during the turn typed its text and pressed Enter; agy sent the
queued prompt and the text as one prompt, joined without a space.

Root cause: agy draws a queued prompt above its input box, and
`agy.Draft` reads only the box, so `holdsPrompt` saw no draft. agy sends a
message submitted while others are queued together with them.

Checks:
1. `go test ./tmux-agent/internal/agent/agy -run TestDraft -v` passes a
   case from a real capture: a queued prompt above an empty box is a
   draft (`draft=true, ok=true`).
   pass 2026-12-11 079f75b
2. `go test ./tmux-agent/internal/contract -run TestPromptHeld -v` passes
   a case with an agy stand-in that draws a queued prompt above an empty
   box: `send` exits 0, the stand-in gets nothing, the pane is flagged
   `prompt from <caller> waits behind your draft`, and once the queued
   line goes the held text is typed in.
   pass 2026-12-11 079f75b

Failed before:
- 1: `draft_test.go:217: Draft() = (false, true), want (true, true)`
- 2: `promptheld_test.go:408: the stand-in got "peer says hi\n", want nothing while it shows queued`

Test: check 1 is `TestDraft`'s cases "queued prompt above an empty box"
and "queued prompt below a sent one", with "queued prompt hinted with
another key" and "queued prompt above a tip line" for the findings of
tmux-plugins-agy; check 2 is
`TestPromptHeldAgy/queued` (contract).

Decision: a queued prompt's flag says "waits behind your draft", as a
draft's does.

### feature: a prompt waits while the input box cannot be read

What changes: today a box the adapter cannot read holds nothing: `send`
types in. Now `send` holds the prompt, and the watcher types it in only
once the box reads empty.

Checks:
3. `go test ./tmux-agent/internal/contract -run TestPromptHeld -v` passes
   a case with an agy stand-in that shows a dialog with no input box:
   `send` exits 0, the stand-in gets nothing, the pane is not flagged at
   once, and is flagged `prompt from <caller> waits for the input box`
   once the dialog stays about 0.5 s; once the stand-in shows an empty box
   the held text is typed in.
   pass 2026-12-11 079f75b

User: "Approve" the check; the flag says "waits for the input box"
(2026-12-11).
User: "Look again first": a no-box hold is flagged only when a second
look about 0.5 s later still sees no box; check 3 says so (2026-12-11).

Failed before:
- 3: `promptheld_test.go:411: flag = "done turn ended", want "needs-you prompt from proj-a-caller waits for the input box"`

Test: check 3 is `TestPromptHeldAgy/no box` (contract).

Old test: tmux-agent/internal/contract/promptheld_test.go — `TestPromptHeld/unreadable` expected a prompt to a stub with no input box typed in (exit 6); deleted, as such a prompt now waits (check 3).
Old test: tmux-agent/internal/contract/launcher_test.go — the chat stub drew no input box; it draws an empty Claude Code box at its start and after each prompt, so `send` to it types in as before, and `startChat` (send_test.go) waits for the box.
Old test: tmux-agent/internal/cli/send_test.go — `TestSendPrePasteKeys`'s reader showed no box; it draws its agent's empty box, and the bytes it expects are unchanged.
Old test: tmux-agent/internal/agent/promptheld_test.go — `holdsPrompt` and `holdPrompt` say what holds a prompt in place of a bool; what the tests expect is unchanged.

Decision: an adapter with no `DraftReader` holds nothing and types in as
before: it never reads a box, so its prompt would only wait an hour and drop.
Decision: this covers Claude Code too: a screen where its box does not
read (a dialog, vim's normal mode) holds a prompt.
User: "go on", approving both decisions, as tmux-plugins-agy advised,
and the merge (2026-12-11).

## Review

Review 1 (a17b1d8): no bug shown. One edge, not fixed: `start claude`
followed at once by `send` (as `send --start` does) holds the prompt,
flagged needs-you "waits for the input box" with a notification, for up
to about 5 s, if Claude Code fires SessionStart before it draws its box.
Whether it does is not shown: no Claude Code session may be started here.
The chat stub's fixture hit this timing.
Fixed in 079f75b at the user's word ("Look again first"): a no-box hold
is flagged only when the watcher's look 0.5 s later still reads no box;
check 3 changed to say so. tmux-plugins-agy found two gaps in the queued
detection while advising (another key in the footer, a tip line above the
box): fixed in the same commit, with TestDraft cases.

## Notes
