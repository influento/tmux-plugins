# w-tmux-agent-a-turn-that-ends-with-needs-you-flags-n-261202-2051 — tmux-agent: a turn that ends with Needs you flags needs-you

## Why

An agent that ends its turn by handing the user questions, approvals or
checks shows as done, green, like a turn with nothing left for the user. The
user finds the hand-off only when they read the pane. Of 3,037 interactive
turn ends, 90 open a section such as "Needs you", "Waiting on you" or "Your
decisions", and 851 end with a question. A user-level rule from workshop
(`response-ending.md`, workshop c9741a7) now makes one ending the convention
for every Claude Code session: the free response, then an optional
`## ✅ Done` section, then an optional `## 🔴 Needs you` section, last. The
dotfiles mod `needs-you-card` draws the two as cards. tmux-agent reads the
ending at the turn's end and flags the pane needs-you, so the window mark
and the status bar show it and a notification names the first ask. The panel's
code stays as it is.

User: "lets do that all except sidebar changes" (2026-12-02).
User: the format is "free agent response, done (optional), needs you
(optional)", needs you at the very bottom (2026-12-02).
User: "go on create that item" (approves the Why, the two features and their
checks, with the final-question entry left out as proposed, 2026-12-02).

## Entries

### feature: a turn that ends with a Needs you section flags needs-you

What changes: at a turn end the agent layer reads the turn's last message,
which the adapter supplies (Claude Code: the Stop hook's
`last_assistant_message`). When its last markdown heading outside a code
fence contains "Needs you" (any level, with or without the emoji or a
colon) and has content under it, the pane is set needs-you instead of done.
The rule keeps only the format, so the detection asks for nothing more:
the asks are the numbered or bulleted points under the heading, else its
first line. The reason is `<n> asks: <first ask>` (`1 ask: …`), or the
first line alone, its markdown marks removed, cut to 64 characters. The
notification is "<window> needs you" with that reason. The user's next
prompt clears it as any needs-you; seeing the pane does not.

Checks (each `go test ./tmux-agent/internal/agent -run '<name>' -v` prints
`--- PASS: <name>`):
- `TestTurnEndNeedsYou/marker`: a Stop whose message ends `## 🔴 Needs you`,
  `1. **Approve** the entry`, `2. **Merge?**` leaves the pane needs-you
  with reason `2 asks: Approve the entry`, and the status counts one
  needs-you.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/shapes`: `## Needs you`, `### 🔴 Needs you:` and
  `# Needs you`, each with one point, set needs-you with reason `1 ask: …`.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/no_points`: a `## 🔴 Needs you` heading with the
  line `Pick a colour for the label` under it sets needs-you with that
  line as the reason.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/empty`: the heading with nothing under it leaves
  done.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/not_last`: another heading after the section
  (`## Notes`) leaves done.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/after_done`: a `## ✅ Done` section, then the
  Needs you section, sets needs-you.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/bold_only`: a bold line `**Needs you**` with points
  under it, no heading, leaves done.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/fence`: the section inside a code fence leaves done.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/notify`: with no client on the pane, the
  notify-send stub gets the title `proj-a needs you` and the body
  `2 asks: Approve the entry`.
  pass 2026-12-02 f239204

Failed before: `asks_test.go:95: flag = done "turn ended", want needs-you "2 asks: Approve the entry"` (marker)
Failed before: `asks_test.go:107: flag = done "turn ended", want needs-you "1 ask: Pick a name for the flag"` (shapes)
Failed before: `asks_test.go:112: flag = done "turn ended", want needs-you "Pick a colour for the label"` (no_points)
Failed before: `asks_test.go:124: flag = done "turn ended", want needs-you "2 asks: Approve the entry"` (after_done)
Failed before: `asks_test.go:151: notify-send got [{[-a tmux proj-a is done turn ended] } …]` (notify)
Decision: empty, not_last, bold_only and fence passed before the change:
they guard against a false needs-you, which no code set before. Kept as
they are.
User: "ye go on" to the advice: keep the five checks, approve the bug
entry, merge (2026-12-02).

Decision: a turn held at its end by the agent's other Stop hooks (a gate
that runs tests) or by runs it started flags needs-you when the hold ends:
the hook keeps the reason in `@agent_asks` meanwhile (contract test
`TestHeldTurnAsks`).
Decision: the needs-you comes back after a move that stops once the
handoff turn ended; a move that stops during the handoff turn (the agent
asks a permission, a message gets past the hold) drops it, and that turn's
own end sets the flag. Contract test `TestHandoffAsks`.
Decision: a turn of an agent that `tmux-agent prompt --wait` prompted, which
ends with the section, ends the wait as a question to the user does today
(exit 3, with the answer's JSON).
Decision: auto-handoff arms the pane at such a turn end as at a done, and
the move goes ahead while the needs-you flag shows: the flag, with its
reason and time, comes back on the new session, as an unseen done does.
User: asked whether the move goes ahead and the flag comes back after it:
"yeah so basically if I got properly first it s about keeping autohandoff
but preserving need you section right?" (2026-12-02).
Decision: the agent layer finds the section and knows no particular agent.
An agent with no adapter sends no turn end, so it gets no needs-you; an
adapter added later supplies its message, or the pane's screen at the turn
end (`capture-pane`: rendered text, the heading without its `##`).
Colouring stays each agent's own extension (Claude Code's mod): a launcher
that rewrites the agent's output was tested and dropped (Claude Code draws a
space as a cursor move, so a phrase arrives in other bytes at each redraw;
a border breaks its cursor moves).

### feature: a turn whose last command is `workbench summary` flags needs-you

What changes: at a turn end, when the turn's last tool call is a shell
command that runs `workbench summary`, the pane is set needs-you with the
reason `item summary waits for you`, also when the message has no Needs
you section. A section's own reason wins. The adapter reads the last
command (Claude Code: its transcript).

Checks (as above):
- `TestTurnEndNeedsYou/workbench_summary`: a turn whose transcript's last
  tool call is Bash `workbench summary w-x "s"` and whose message has no
  section leaves needs-you with reason `item summary waits for you`.
  pass 2026-12-02 f239204
- `TestTurnEndNeedsYou/other_command`: a last Bash call `workbench new "t"`
  leaves done.
  pass 2026-12-02 f239204

Failed before: `asks_test.go:156: flag = done "turn ended", want needs-you "item summary waits for you"` (workbench_summary)
Decision: other_command passed before the change, as the four above.

Decision: a final question ("Should I…?") does not set needs-you: on the real turn ends, a final question was followed by a
short answer 17% of the time against 11% for every turn: it is a weak sign,
and it would flag many turns that are only offers. The rule makes the
section the way to ask.

Outside: workshop: the user-level rule `response-ending.md` (c9741a7) gives
the format; `./install.sh` makes it live. Done by workshop-patterns.
Outside: dotfiles: the `needs-you-card` mod draws the two sections as cards,
themed from the palette (dotfiles 0b86c05); the user runs its install.

### bug: another agent's prompt is refused by a needs-you that leaves the agent idle

What was wrong: `tmux-agent prompt` exited 3 ("waits on the user") for a
pane whose needs-you flag is a notice while its agent idles: the asks its
turn ended with, or "orphaned: <owner> ended". The text never arrived.
workbench's review of this item met it: its result could not reach this
session, which was orphaned.
Root cause: `ClaimForPrompt` refused every needs-you flag, because it read
only the flag and not whether the agent itself waits on the user (its own
state, `@agent_state`).
Escaped from: f-agents-that-start-agents-recognised-owned-flagged-261129-0106
User: "Deliver, keep asks": the message goes in; when that turn ends, the
needs-you flag with the same asks comes back, unless the new turn ends with
its own section (2026-12-02).
User: "Fix here": the orphan notice is fixed in this item, as the same
cause (2026-12-02).
User: "ye go on": approves the entry and its checks (2026-12-02).

Checks (`go test ./tmux-agent/internal/contract -run 'TestPromptIdleNeedsYou' -v`
prints the line):
- `--- PASS: TestPromptIdleNeedsYou/asks`: after a turn that ends with
  `1 ask: Approve the entry`, `prompt --wait` exits 0 with the next turn's
  answer, and the flag comes back; a turn with asks of its own exits 3 and
  its asks replace the old ones.
  pass 2026-12-02 f239204
- `--- PASS: TestPromptIdleNeedsYou/orphan`: `prompt --wait` to an orphaned
  agent exits 0 with its answer, and the orphan flag comes back.
  pass 2026-12-02 f239204

Failed before: `prompt_test.go:286: a prompt to the idle agent: exit 3, "", "tmux-agent prompt: agent-a waits on the user: 1 ask: Approve the entry\n"; want 0 and "answer 2"`
Failed before: `prompt_test.go:303: a prompt to the orphan: exit 3, "", "tmux-agent prompt: kid-a waits on the user: orphaned: own-a ended\n"; want 0 and "answer 1"`
Old test: tmux-agent/internal/contract/handoff_test.go — `TestHandoffSkips/it_waits` set `@attention` needs-you alone; it now also sets `@agent_state` needs-you, as a real dialog does: a needs-you the agent does not wait on (a notice) no longer holds a move.
Decision: a needs-you of a notice no longer holds an auto-handoff move
either: the move keeps it and gives it back, as for the turn's asks.
Decision: `prompt --wait` whose turn ends done, with a notice back after
it, prints the answer (exit 0, state done in the JSON).

## Review

Review 1 (at 840f758):
- Bug 1 (real): `prompt` refused an agent whose last turn ended with a
  Needs you section. Fixed with the bug entry above: a needs-you that
  leaves the agent idle takes the prompt, and comes back after the turn.
- Outside (delivery failed): the review's result could not reach this
  session, flagged "orphaned: tmux-plugins-esc ended". Same cause; fixed
  here at the user's word, in the same bug entry.
- Old tests: the reviewer judged all three changes right.
- Found while fixing: a `prompt --wait` could read the agent's state of the
  turn before, as the turn's end wrote it after the flag that wakes the
  wait (TestPromptIdleNeedsYou/asks failed 1 of 2 full runs: `a turn with
  asks of its own: exit 0, ""; want 3`). Fixed: the state is written
  before the flag; 0 of 10 runs fail since.

## Notes
