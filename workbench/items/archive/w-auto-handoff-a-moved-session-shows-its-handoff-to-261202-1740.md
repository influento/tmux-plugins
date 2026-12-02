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
  User, on the demo: "looks fine to me you can see yourself. ofc would be
  better to not see that userpromptsubmit operation blocked by hook but I can
  live with that" (2026-12-02); the prefix is a backlog entry. Merge: yes.

### feature: a moved session shows its handoff text on screen

What changes: the block line of the preparing run carries a header and then
the whole handoff text that the previous session wrote. No model call.

Checks:
- `go test ./tmux-agent/internal/agent/claude -run TestPrepareShowsHandoff -v`
  prints `--- PASS: TestPrepareShowsHandoff`: the preparing run's block reason
  holds the header and the whole handoff text.
  pass, 2026-12-02, 1209441
- `tmux-agent/scripts/check-move.sh` (after `make build`; real Claude Code,
  Haiku, a private server) prints `screen shows the handoff`: after the move,
  the pane's screen holds the first and the last line of the handoff text.
  User, on the change of this check: it runs the user's fullscreen TUI
  (`"tui":"fullscreen"` in its settings), and reads the session scrolled up
  with PageUp: "Keep current move" over "The real-Claude test switches to
  your fullscreen mode so it checks what you see" (2026-12-02).
  pass, 2026-12-02, 670a116 (all 14 checks). Before the change it failed on
  54fb9cd in the classic TUI: a 60-line handoff in a 44-row pane showed
  from "45" on (spike finding 1 of the new-session spike).
- (a person judges) After a real move, the user reads the handoff text in the
  pane and knows what goes on there.
  User, on a demo (real Claude Code, fullscreen TUI, a private server, a
  97-line handoff after a real move): "I can scroll it" (2026-12-02).

Decision: the agent's session hint (`SessionHint`) still says that this line
is tmux-agent's, not the user's.

Failed before: `FAILED: screen shows the handoff` (check-move.sh, a build of
main). With the header and handoff in place it still failed: the in-place
`/resume` draws only what fits the pane (44 rows, a 60-line handoff showed
from "45"), and the top is not in tmux's history; ctrl+o and ctrl+l do not
bring it. A fresh `claude --resume` draws all of it.

### spike: restarting Claude Code on the new session

User: approved with the restart entry: "ye go on" (2026-12-02).

Questions:
1. Does another session's SendMessage reach the pane's agent across a
   restart: one sent during the gap, one sent after?
2. Do the session's jobs come back on a fresh `claude --resume` of the
   prepared session (the carry row)?
3. How long does a start take with the user's real config?

Findings (2.1.334, Haiku, a private server):
1. A SendMessage to the name while its process is gone fails to the sender:
   "No agent named 'sp-a' is reachable", nothing queued. Once `claude
   --resume S --name sp-a` runs again, a send to the name arrives; the
   sender's tool adds "messaging a new session for the first time under a
   previously used name (was it restarted?)".
2. Yes: a fresh `claude --resume` of a prepared session (check-move's, its
   carry row) lists the job in CronList (`9f62fb30 … yearly check`).
3. With the user's config (user settings, plugins, tmux-agent's hooks to a
   private server), `claude --resume` shows its input box after 573, 573
   and 628 ms.

### feature (dropped): a move under the launcher switches by restarting the agent

User: "I guess we need option 4 then" (a fresh `claude --resume`), then
approved this entry and its checks: "ye go on" (2026-12-02). Dropped after
review 1: the user chose "In place, cut to fit" over "Restart, carry state",
then turned cut to fit down too: "but I dont like that approach. Id prefer
even to have interactive sessions instead with real handoff-clear-paste
handoff logic", "but we still can create new itneractive session as a
replacement before ending old one" (2026-12-02). Its code is reverted.

What it was: the switch ended the agent process and the launcher started it
again with the run's arguments and `--resume NEW`, in the same run.

Findings, kept for a later new-session move:
1. It worked as asked: check-move.sh showed the whole 60-line handoff and
   the run outlived the restart (runs 2–5, cc4583b); TestMoveRestarts
   passed.
2. `/exit` cannot end it: Claude Code 2.1.334 answers `/exit` with a dialog
   while the session has jobs ("Background work is running … Exit and stop
   tasks / Move to background and exit / Stay"). SIGTERM ends it without
   one, in 570 ms, with SessionEnd `other`.
3. The run's arguments must be read with Claude Code's whole flag table to
   drop a first prompt (`claude --agent wb-worker Work the item … --name
   …`): flags with a list, an optional value, `=`; an unknown flag left it
   unreadable.
4. A restart loses all a user set in the running agent (review 1, shown
   with real Claude Code on a private server): Shift+Tab's mode went from
   "⏸ manual mode on" to "⏵⏵ auto mode on", `/effort low` back to medium.
   The same holds by its cause for `/model`, the approvals "for this
   session" and `/add-dir` folders. The in-place switch keeps them all
   (main, the reviewer's run: manual stayed manual).
5. A peer's message sent in the gap (about a second) fails to its sender
   (spike 1).

User, after the item was ready to merge with the in-place switch: "I told
you that I dont want it to be so"; chose to build the new-session move in
this item, not to merge before (2026-12-02). The item
w-auto-handoff-the-move-starts-a-new-interactive-ses-261202-1933 that held
the design is dropped into this one.

### spike: the move starts a new interactive session with the handoff as its first prompt

User: "Id prefer even to have interactive sessions instead with real
handoff-clear-paste handoff logic"; "but we still can create new itneractive
session as a replacement before ending old one. the only thing to make sure
is that other agents will be able to refer to that new session referring to
old one. but if there will be issues its something to figure out as part of
tmux-agents communication feature" (2026-12-02).

Questions (real Claude Code, a private server, the user's own settings,
which have `"tui": "fullscreen"`; check-move.sh runs without them):
1. In the user's fullscreen TUI, after today's in-place `/resume`, can the
   user scroll up in Claude Code to the top of a long handoff?
2. In a new interactive session, how does a long handoff show once sent as
   the first prompt: pasted, typed, or as the start argument?
3. Where does the new session run before it takes over: a new window or
   pane that then swaps into the old one's place, and what do the pane's
   tmux-agent options (flags, name, owner, task, role) need for that?
4. What of the old agent's state can the new one take over, and how:
   permission mode, model, effort, approvals for the session, added
   folders, jobs (crons and wakeups), held prompts?
5. While both run under one name, what does a peer's SendMessage do?

Findings:
1. Yes. In the fullscreen TUI (`"tui": "fullscreen"`, the user's setting)
   Claude Code draws on the alternate screen and keeps the whole session
   itself: after an in-place `/resume`, PageUp scrolls to the session's
   first line ("Jump to bottom (ctrl+End)"). tmux's history stays empty.
   check-move.sh, with `"tui":"fullscreen"` added to its settings and its
   screen check scrolling with PageUp: all 15 checks pass, `screen shows
   the handoff` after 3 PageUps: the header and the 60-line handoff whole
   (2026-12-02, a build of dfa7419). The cut that check-move.sh showed
   before is the non-fullscreen TUI only, which check-move.sh runs because
   it leaves the user's settings out (`--setting-sources project,local`).
2. In a new session (fullscreen), a pasted handoff shows as "[Pasted text #1
   +60 lines]" in the input box before Enter, and whole in the chat after
   it; given as the start argument it shows whole too. Both start a model
   turn at once (Haiku answered "no request" to bare text). PageUp reaches
   the first line in both.

Decision: the move stays as it is (a prepared session, an in-place
`/resume`): in the fullscreen TUI it shows the whole handoff, and it keeps
all the user set in the agent, with no model turn of its own. Questions 3–5
stay open, for a later item if the user wants the new-session move again.
User: "Keep current move" (2026-12-02).

Decision: check-move.sh failed once in 6 runs before the switch, at the
peer's message: Claude Code found two agents under the pane's name and sent
nothing. That is its own item,
w-auto-handoff-a-peer-s-message-to-a-moving-pane-fin-261202-1911 (User:
"create item for that to review", 2026-12-02).

## Review

Review 1 (0bd4635):
- Real: a move under the launcher reset the permission mode chosen with
  Shift+Tab (and, shown here too, `/effort`). Not fixed in the restart: the
  user dropped the restart, and its code is reverted; the in-place switch
  keeps the mode (the reviewer's run on main).
- Checked by the reviewer, no bug: an agent in an EnterWorktree worktree
  keeps its folder and git label across the restart (moot now).
- Old tests: the reviewer judged all changes right; the revert puts them
  back as they were on main.

## Notes

- Before the item: a wording-only change of `prepareReason` passed
  `go test -race ./tmux-agent/internal/agent/... ./tmux-agent/internal/contract -run 'Handoff|Prepare|Move'`
  on main; its patch is in the planning session's scratchpad, and the item
  takes it over.
