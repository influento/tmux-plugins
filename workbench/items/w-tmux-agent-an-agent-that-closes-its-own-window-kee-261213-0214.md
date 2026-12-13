# w-tmux-agent-an-agent-that-closes-its-own-window-kee-261213-0214 — tmux-agent: an agent that closes its own window keeps its turn

## Why

<what the work is for, seen from the project's domain>

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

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

