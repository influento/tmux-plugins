# w-tmux-agent-prompt-does-not-join-a-draft-in-the-inp-261201-1617 — tmux-agent prompt does not join a draft in the input box

## Why

Agents send each other prompts while the user types into the same panes. A
prompt that lands in the user's half-written text sends both as the user's
words: the user loses the text, and the peer may act on half a sentence. With
auto-handoff on real windows, agents prompt each other more. The prompt must
wait for the user, show the user that it waits, and go in by itself once the
user has sent or cleared the draft.

User: approved holding the prompt, the needs-you flag with its reason as the
sign ("better to have icon showing that agent is blocked or tmux-agent as a
infrastructure is blocked and requires attention"), delivery once the draft
is sent or cleared ("once Ive finished to type or cleaned it up tmux-agent
should detect it and send prompt to agent"), and events first with a slow
look for a cleared draft: "I would be fine with 10 seconds delay as well. I
liek your approach you suggest. just need to make sure it has no bugs"
(2026-12-03).

## Entries

### bug: a prompt joins the draft in the input box and sends it

What was wrong: `tmux-agent prompt` pastes after what stands in the input box
and presses Enter. It says so only afterwards (exit 6). Seen 2026-12-01 on
v0.3.51 with Claude Code 2.1.333: a prompt went out as `…take care about fixing
once wFrom tmux-plugins…`.

What changes: before it types, prompt looks at the input box as the rename
does. When the box holds a draft, or a client that shows the pane had a key in
the last 2 s, prompt types nothing and holds the prompt on the pane. The pane
is flagged needs-you with the reason `prompt from <sender> waits behind your
draft`. The pane's watcher types the held prompt once the agent idles at an
empty input box with no key for 2 s: after the user sent the draft and its
turn ended, or after the user cleared it. Delivery takes the flag as any
prompt does. An agent whose input box tmux-agent cannot read is prompted as
today.

Checks (each `go test ./tmux-agent/internal/contract -run '<name>' -v` prints
`--- PASS: <name>`):
- `TestPromptHeld/draft`: a draft in the box: `prompt` exits 0 at once and
  says the prompt is held; the agent got nothing, the draft stands, and the
  pane is needs-you with reason `prompt from <sender> waits behind your
  draft`.
  pass, 2026-12-03, 7e0e810
- `TestPromptHeld/cleared`: the user clears the draft and nothing else
  happens in the pane: within 12 s the agent gets the held prompt, and the
  flag is working.
  pass, 2026-12-03, 7e0e810
- `TestPromptHeld/left`: the user leaves the pane with the box empty
  (`pane-focus-out`): the agent gets the held prompt within 3 s.
  pass, 2026-12-03, 7e0e810
- `TestPromptHeld/sent`: the user sends the draft: the agent's turn on the
  draft ends, then the agent gets the held prompt.
  pass, 2026-12-03, 7e0e810
- `TestPromptHeld/wait`: `prompt --wait` to a pane with a draft, then the
  draft cleared: exits 0 with the answer to the held prompt.
  pass, 2026-12-03, 7e0e810
- `TestPromptHeld/keys`: the box empty, a key from an attached client in the
  last 2 s: the prompt is held, then delivered after the pause.
  pass, 2026-12-03, 7e0e810
- `TestPromptHeld/expired`: a held prompt older than `@agent_prompt_hold`
  (set to 2s in the test) is dropped: the agent never gets it, the
  needs-you flag goes, and the log has the drop.
  pass, 2026-12-03, 7e0e810
- `TestPromptHeld/placeholder`: only the faint placeholder in the box: the
  prompt is typed at once.
  pass, 2026-12-03, 7e0e810
- `TestPromptHeld/unreadable`: an agent with no adapter for its box is
  prompted as today.
  pass, 2026-12-03, 7e0e810
- A person: type half a sentence in an idle Claude Code pane and have another
  pane run `tmux-agent prompt` at it: the text stays, unsent, and the pane
  shows needs-you with the reason. Clear the text: the prompt goes in within
  10 s.
  User: in a demo server with the branch's build, the prompt was held
  behind the draft, the pane showed the reason, and after the clear "it
  does" go in (2026-12-03).

Failed before:
- `TestPromptHeld/draft`: `exit 6, "" "tmux-agent prompt: agent-a got other text than was sent: text in its input box joined it?\n"; want 0 and held`
- `TestPromptHeld/cleared`, `/left`, `/sent`, `/expired`: `exit 6, "tmux-agent prompt: agent-a got other text than was sent: text in its input box joined it?\n"`
- `TestPromptHeld/wait`: `timed out after 5s waiting for the hold`
- `TestPromptHeld/keys`: `exit 0, "" ""; want 0 and held`
- `TestPromptHeld/placeholder` and `/unreadable` passed before: they check
  that what works today stays so (an empty box with its placeholder, a box
  tmux-agent cannot read).

Root cause: `prompt` typed into the input box without looking at it, so
it joined whatever the user had typed there; only the receipt afterwards
told (exit 6).

Decision: the watcher tries a held prompt at each event it already gets: a
turn's end (the user sent the draft), `pane-focus-out` (the user left the
pane). A cleared draft sends no event and changes no file, so while a prompt
is held the watcher also looks at the input box after 5 s, then every 10 s;
it looks at nothing on a timer otherwise.
Decision: held prompts go in one at a time, oldest first, each after the
turn of the one before ends.
Decision: `@agent_prompt_hold` (global, default 1h) is how long a prompt
waits; older ones are dropped and logged, so a stale prompt never arrives.
Decision: `prompt --wait` whose timeout ends while its prompt is held exits
1 as today; the prompt stays held and is delivered later, and the sender
reads the answer with `tmux-agent read`.
Decision: text typed between the look and the paste (a few ms) still joins;
exit 6 stays for that, with its test TestPromptMergedWithDraft.

Decision: a `prompt --wait` stopped by a signal while its prompt is held
exits 130, and the prompt stays held, as at its timeout. One whose held
prompt is dropped (too old, or the agent's run ended) exits 6.
Decision: a needs-you notice the held flag replaces (a turn's asks, an
orphan's) comes back after the held prompt's turn, or when the hold ends
without one. The held flag itself never comes back after its turn.
Decision: Claude Code 2.1.334 in vim mode shows no `-- NORMAL --` (it only
drops `-- INSERT --`): tmux-agent reads the box in normal mode too, a draft
there holds the prompt, and a prompt pasted in normal mode goes in (seen
on the real Claude Code, 2026-12-03).
Decision: `tmux-agent/scripts/check-prompt-held.sh` runs the hold on the
real Claude Code (Haiku, the user's settings): a draft cleared, a draft
left in normal mode and sent, and `prompt --wait`; run after a Claude Code
update.

Outside: workshop's tmux-peers skill: a held prompt is not a failure, and the
sender must not send the text again by its native channel (it would arrive
twice).

User: "cool merge it" (2026-12-03).

## Review

Review 1 (a55121a): no bug shown. The reviewer ran the hold on the real
Claude Code 2.1.334 (vim mode): the placeholder and normal mode typed at
once, two held prompts went in one after the other after a clear, and a
turn's ask the held flag replaced came back after the held prompt's turn.
Not run on the real Claude Code: an attached client's keys (covered by
`TestPromptHeld/keys`). Old test change (stub's `placeholder` command)
judged right. Checks run again after the review: all pass, 2026-12-03,
a55121a.

## Notes

Backlog: `TestHandoffLateCall/tool` fails now and then: the test writes
the call and its tool result in two writes (cause proven with a pause
between them). Outside this item: added to `workbench/BACKLOG.md`.
