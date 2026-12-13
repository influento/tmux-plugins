# w-tmux-agent-an-agent-that-closes-its-own-window-kee-261213-0214 — tmux-agent: an agent that closes its own window keeps its turn

## Why

An agent that ends its own work by closing its own window keeps its turn:
the window closes once that turn is really over, so its end and a request
after it are not lost. Today `workbench merge` and `drop` run `tmux-agent
close` and `task end --close` from the item's own agent, which kill it
mid-turn (exit 137).

User: "yes go on" (2026-12-13), to the Why, the four entries and their
checks, closing at focus-out after a seen last turn that asks, and the
10 min deadline.

## Entries

### bug: closing your own window kills the agent mid-turn

What was wrong: `close` and `task end --close`, run under the pane's own
agent, kill that window at once: the agent dies mid-turn.

Root cause: `closeThese` closed the caller's own window at once (last,
but at once), because nothing told a tool call of the pane's agent from a
plain shell: no close waited for the turn's end.

Failed before: `TestCloseOwnWindowAtTurnEnd/{close,agy,task_end,held_by_*,cut_short}`:
`timed out after 10s waiting for agent-a.tool.rc` (the window, and the
agent with it, killed in the tool call). Check 4 passed before: it keeps
today's behaviour (`TestCloseAtOnce`, `TestClose`).

Old test: tmux-agent/internal/contract/launcher_test.go — the stub agent
gains a `tool COMMAND` turn and a `tasks` file whose Stop lists a running
background shell; its other modes and every old test's expectation stay
(a Stop without the file still lists no tasks).

Checks (contract tests with the stub agent, Claude Code and agy hook
mappings):

1. A turn runs `tmux-agent close --json <own window>`: exit 0, its JSON
   lists the window with `"closing": "turn-end"`; the window stays while
   the turn works and is gone within 2 s of the turn's done flag.
   pass 2026-12-13 1ffd354 (`TestCloseOwnWindowAtTurnEnd/close`, `/agy`)
2. The same for `task end --close`.
   pass 2026-12-13 1ffd354 (`TestCloseOwnWindowAtTurnEnd/task_end`)
3. A held turn (other Stop hooks, background tasks, nested runs) keeps
   the window until the held turn ends.
   pass 2026-12-13 1ffd354 (`TestCloseOwnWindowAtTurnEnd/held_by_*`)
4. From a plain shell in the window (no agent above the caller), and for
   other windows: closed at once, as today (`TestClose` stays).
   pass 2026-12-13 1ffd354 (`TestCloseAtOnce`, `TestClose`)
5. A turn the user cancels (Esc) closes the window too.
   pass 2026-12-13 1ffd354 (`TestCloseOwnWindowAtTurnEnd/cut_short`)

### feature: a last turn that asks you keeps its window open

What changes: a marked turn that ends with a "Needs you" section leaves
its window open, flagged; it closes once you focused the pane and left
it. A prompt instead starts a turn whose end decides again.

Checks:

1. A marked turn ends with asks: the window stays, flagged needs-you;
   after a focus-in then a focus-out of the pane it is gone.
   pass 2026-12-13 1ffd354 (`TestCloseAfterAsks/last_turn_asks`)
2. A needs-you mid-turn (a permission prompt), then a focus-out: the
   window stays; it closes at that turn's end.
   pass 2026-12-13 1ffd354 (`TestCloseAfterAsks/permission_prompt`)

Failed before: `TestCloseAfterAsks/last_turn_asks`: `timed out after 2s
waiting for window agent-a to close`. Check 2 passed on entry 1's code,
and fails on main (the window killed in the tool call).

### feature: safety nets for a marked window

Checks:

1. The launcher's end (the agent exits) closes a marked window.
   pass 2026-12-13 1ffd354 (`TestCloseSafetyNets/launcher's_end`)
2. A sweep that ends a session gone without a word closes it.
   pass 2026-12-13 1ffd354 (`TestCloseSafetyNets/agent_gone_without_a_word`)
3. A sweep closes a marked window 10 min after the mark (the close, or
   the start of a later turn), unless the pane is flagged needs-you.
   pass 2026-12-13 1ffd354 (`TestCloseSafetyNets/deadline`)

User: tmux-plugins-agy, at the user's word ("ask tmux-plugins-agy to approve"): "approve" (2026-12-13) to check 3 counting from the close or
the start of the last turn.

Decision: a close while the pane's flag is done or idle (an agent with no
hooks, a background shell after the turn) waits for the next turn's end,
the run's end or the deadline.

Failed before: `TestCloseSafetyNets/launcher's_end`, `/agent_gone_without_a_word`,
`/deadline`: `timed out after 2s waiting for window ... to close`.

### feature: a closing window takes no more work

Checks:

1. `send` to a marked pane exits 4 and says why.
   pass 2026-12-13 1ffd354 (`TestClosingTakesNoWork/send`)
2. Other agents' roster leaves it out.
   pass 2026-12-13 1ffd354 (`TestClosingTakesNoWork/roster`)
3. The watcher types no held prompt and no rename into it.
   pass 2026-12-13 1ffd354 (`TestClosingTakesNoWork/held_prompt`, `/rename`)

Failed before: `send: exit 0, "...held; it goes in once the agent
idles..."; want 4`; `the watcher typed the rename: ... typed "/rename
agent-z"`; roster `context = ""; want a list without agent-a`; held
prompt `timed out ... waiting for agent-a's watcher to look at the held
prompt` (it was typed).

Outside: workbench adds a minimum tmux-agent version check.

### bug: an answer to a closing agent's asks after 10 min kills the agent

What was wrong: a marked turn that ended asking the user stays open; a
prompt the user sends 10 min or more after the `close` call (an answer to
the asks), or the next turn of a close made while the agent idled,
closed the window at that turn's start: the agent died and the request
was lost.

Root cause: `@attention_closing` kept the time of the `close` call, which
no later turn moved, so the sweep that the prompt's own working flag runs
(`Set` → `Status` → `Sweep`) found the mark past `CloseDeadline` and not
needs-you.

Checks:

1. The user answers a marked turn's asks 11 min after the ask: the
   answer's turn runs, the window open, and the window closes at that
   turn's end.
   pass 2026-12-13 1ffd354 (`TestCloseDeadlineFromTurn/answer_to_the_asks`)
2. A turn that starts 11 min after a close made while the agent idled
   runs, the window open, and the window closes at its end.
   pass 2026-12-13 1ffd354 (`TestCloseDeadlineFromTurn/next_turn_after_an_idle_close`)

Failed before: both: `the window closed before the turn's end`.

User: tmux-plugins-agy, at the user's word ("ask tmux-plugins-agy to approve"): "approve" (2026-12-13).

Decision: a turn's start (the flag's change to working) moves the mark's
time, so the deadline of check 3 of the safety nets counts from the ask
or from the start of the last turn.

### bug: an agy turn that ends asking the user closes its window at once

What was wrong: a marked agy turn whose answer ends with a "Needs you"
section was flagged done and closed its window, not needs-you and open.

Root cause: the asks came only from the turn end's message
(`Event.Answer`), which agy's Stop does not carry; its transcript holds
the answer, which `asksOf` never read.

Checks:

1. A marked agy turn ends with asks: the window stays, flagged
   needs-you. Command: the hooks of an agy session (SessionStart,
   PreInvocation, the mark, a transcript answer ending in "## 🔴 Needs
   you", Stop) sent to a pane that runs a process named agy, on a private
   tmux server; it must print `windows: keep agy-asks` and `flag:
   needs-you / 1 ask: Push the tag`.
   pass 2026-12-13 1ffd354 (no test, see below)

Failed before: the command printed `windows: keep` (the window closed).

User: tmux-plugins-agy, at the user's word ("ask tmux-plugins-agy to approve"): "approve" (2026-12-13).

No test: `TestCloseAfterAsksAgy` failed once in 15 runs (the window closed
during the tool call, before the turn's end), and the cause was not found
in 15 runs.
User: "Remove the test" (2026-12-13), when asked to search more or
remove it.

### bug: a turn woken from awaiting after 10 min kills the agent

What was wrong: a marked turn held by background tasks, woken 10 min or
more after the ask (the task's end, or a prompt), closed the window at
the woken turn's start.

Root cause: the wake sets working on a working (awaiting) flag, the
same state, whose branch of `Set` did not move the mark's time, so the
sweep its `Status` runs found the mark past the deadline.

Checks:

1. A marked turn awaiting a background shell is woken 11 min after the
   ask: the woken turn runs, the window open, and the window closes at
   its end.
   pass 2026-12-13 1ffd354 (`TestCloseDeadlineFromWake`)

Failed before: `the window closed before the turn's end`.

User: tmux-plugins-agy, at the user's word ("ask tmux-plugins-agy to approve"): "approve" (2026-12-13).

### bug: a close that waited for its hook kills a turn that started meanwhile

What was wrong: `closing` waits for the hook that ended the turn to
exit; a turn that started meanwhile (a prompt) was killed when the wait
ended.

Root cause: `closing` checked only that the mark was set, not whether
the pane worked again.

Checks:

1. A turn starts while a close waits for its hook: once the hook exits
   the window stays open.
   pass 2026-12-13 1ffd354 (`TestClosingSkipsNewTurn`)

Failed before: `the window closed while a new turn works`.

Decision: a pane that works with a mark short of the deadline started a
new turn: `closing` leaves it to that turn's end. One that works past
the deadline (the sweep's net) closes.

User: tmux-plugins-agy, at the user's word ("ask tmux-plugins-agy to approve"): "approve" (2026-12-13).

## Review

Review 1 (772d920):

- Bug 1 (real): an answer to a closing agent's asks after 10 min killed
  the agent at its turn's start. Shown with the mark 11 min old (same
  path as the reviewer's 10 min wait); fixed: a turn's start moves the
  mark's time. Entry above.
- Old tests: the three changes (cli_test.go spawn case, the stub's
  `tool` and `tasks`, the agy stand-in's `tool`) only add; the reviewer
  found none wrong.

Review 2 (2687fb6, by the agent tmux-plugins-agy, at the user's ask):

- Bug 1 (real): agy asks closed the window at once. The reviewer's
  command ran a pane with `sleep`, which the core's sweep takes for a
  gone agent (that alone closes it); with a process named agy it showed
  the bug; fixed: the transcript's last answer of the
  turn gives agy's asks. Entry above.
- Bug 2 (real): a wake from awaiting after 10 min killed the agent.
  Shown by `TestCloseDeadlineFromWake`; fixed: the wake moves the mark.
  Entry above.
- Bug 3 (real): a close waiting for its hook killed a new turn. Shown
  by `TestClosingSkipsNewTurn`; fixed: closing leaves a pane that works
  again. Entry above.
- Edge: `Clear` and the sweep's drop started the close before the flag
  went. Fixed with bug 3: the close now reads the flag, so it comes
  after.
- Edge: with focus-events, leaving the terminal (another sway window)
  is a focus-out too and closes a window whose last turn asked, as the
  approved design says. Not changed.

## Notes

Agreed design, from the workshop sessions (workshop-agy, workshop-claude)
and this one, 2026-12-13:

- Bug it fixes: `workbench merge` and `drop` run from the item's own agent
  and end with `tmux-agent task end --close` and `tmux-agent close`, which
  close the caller's own window at once: the agent dies mid-turn (exit 137)
  and a request after "merge it" is lost (seen 2026-12-12 14:10). Workbench
  cannot defer it: the merge removes the worktree, and its Stop hook with it.
- `close` and `task end --close`, when they reach the caller's own window
  and the caller runs under its pane's agent: mark the pane (time of the
  ask) and return 0; the JSON lists the window with `"closing": "turn-end"`.
  From a plain shell: close at once, as today. Other windows: at once.
- The close comes at the turn's real end (the flag leaving working, the
  moment `send --wait` and `@attention_after_turn` use), not the first Stop:
  a turn held by Stop hooks, tasks or subagents goes on. Claude Code and agy.
- A turn that ends asking the user (needs-you): the window stays open,
  flagged, and closes once the user has seen it.
- Safety nets: the session's end (launcher's end, sweep of a gone agent)
  closes a marked window; a deadline past the mark (10 min proposed)
  closes it in the sweep.
- While marked: `send` refuses the pane (exit 4), the roster leaves it out,
  no rename or held prompt is typed.
- Outside: workbench adds a minimum tmux-agent version check.

User: "yes" to the item; on a last turn that asks: "yeah we need to keep it
opened then" (2026-12-13).
