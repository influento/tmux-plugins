# w-auto-handoff-a-moved-session-shows-its-handoff-to-261202-1740 — auto-handoff: a moved session shows its handoff to the user

## Why

After an auto-handoff, the new session shows the user one line: "UserPromptSubmit
operation blocked by hook: Moved here by tmux-agent with the handoff of the
previous session." It reads as if the user's prompt was blocked, and it does
not tell what the agent was doing or what comes next. A user who comes back to
the pane sees an empty chat. Seen on 2026-12-02 in the five panes that moved
on v0.3.53 (coordinator, hand, judge, tmux-plugins-esc, workshop-hooks).

User: approved the Why, both entries and their checks: "go on" (2026-12-02).
User, on the problem: "I dont really like that I dont see any handoff myself..
like if I left that session for a while and came back I see empty chat. how I
have to remind myself whats going on there" (2026-12-02).

## Entries

### bug: the line in a moved session reads as a blocked prompt of the user's

What was wrong: the one line a moved session shows says that a
UserPromptSubmit was blocked by a hook, and names tmux-agent. The user read it
as a failure ("not well as I see", 2026-12-02).

Root cause: `prepareReason` in `tmux-agent/internal/agent/claude/handoff.go`,
the reason of the block of the preparing `claude -p` run's own prompt. Claude
Code shows it after its fixed prefix "UserPromptSubmit operation blocked by
hook:" when the session opens.

Checks:
- (a person judges) In a moved session, the line says that it is an
  auto-handoff, not the user's prompt, and that nothing of the user's was
  blocked.

### feature: a moved session shows its handoff text on screen

What changes: the block line of the preparing run carries a header and then
the whole handoff text that the previous session wrote. No model call.

Checks:
- `go test ./tmux-agent/internal/agent/claude -run TestPrepareShowsHandoff -v`
  prints `--- PASS: TestPrepareShowsHandoff`: the preparing run's block reason
  holds the header and the whole handoff text.
- `tmux-agent/scripts/check-move.sh` (after `make build`; real Claude Code,
  Haiku, a private server) prints `screen shows the handoff`: after the move,
  the pane's screen holds the first and the last line of the handoff text.
- (a person judges) After a real move, the user reads the handoff text in the
  pane and knows what goes on there.

Decision: the agent's session hint (`SessionHint`) still says that this line
is tmux-agent's, not the user's.

## Review

## Notes

- Before the item: a wording-only change of `prepareReason` passed
  `go test -race ./tmux-agent/internal/agent/... ./tmux-agent/internal/contract -run 'Handoff|Prepare|Move'`
  on main; its patch is in the planning session's scratchpad, and the item
  takes it over.
