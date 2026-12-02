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
- `TestTurnEndNeedsYou/shapes`: `## Needs you`, `### 🔴 Needs you:` and
  `# Needs you`, each with one point, set needs-you with reason `1 ask: …`.
- `TestTurnEndNeedsYou/no_points`: a `## 🔴 Needs you` heading with the
  line `Pick a colour for the label` under it sets needs-you with that
  line as the reason.
- `TestTurnEndNeedsYou/empty`: the heading with nothing under it leaves
  done.
- `TestTurnEndNeedsYou/not_last`: another heading after the section
  (`## Notes`) leaves done.
- `TestTurnEndNeedsYou/after_done`: a `## ✅ Done` section, then the
  Needs you section, sets needs-you.
- `TestTurnEndNeedsYou/bold_only`: a bold line `**Needs you**` with points
  under it, no heading, leaves done.
- `TestTurnEndNeedsYou/fence`: the section inside a code fence leaves done.
- `TestTurnEndNeedsYou/notify`: with no client on the pane, the
  notify-send stub gets the title `proj-a needs you` and the body
  `2 asks: Approve the entry`.

Decision: a turn of an agent that `tmux-agent prompt --wait` prompted, which
ends with the section, ends the wait as a question to the user does today
(exit 3, with the answer's JSON).
Decision: auto-handoff arms the pane at such a turn end as at a done.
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
- `TestTurnEndNeedsYou/other_command`: a last Bash call `workbench new "t"`
  leaves done.

Decision: a final question ("Should I…?") does not set needs-you: on the real turn ends, a final question was followed by a
short answer 17% of the time against 11% for every turn: it is a weak sign,
and it would flag many turns that are only offers. The rule makes the
section the way to ask.

Outside: workshop: the user-level rule `response-ending.md` (c9741a7) gives
the format; `./install.sh` makes it live. Done by workshop-patterns.
Outside: dotfiles: the `needs-you-card` mod draws the two sections as cards,
themed from the palette (dotfiles 0b86c05); the user runs its install.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
