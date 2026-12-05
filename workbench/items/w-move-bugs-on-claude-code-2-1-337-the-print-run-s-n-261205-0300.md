# w-move-bugs-on-claude-code-2-1-337-the-print-run-s-n-261205-0300 — Move bugs on Claude Code 2.1.337: the print run's name, the false jobs alarm

## Why

<what the work is for, seen from the project's domain>

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes

From the backlog (the user, 2026-12-05: "Own item now"). Both failed in
the user's `check-move.sh` run on Claude Code 2.1.337, 2026-12-05 04:45;
every other step passed. Output: the dotfiles session's task file
`b7n6nuy18.output`; ask the dotfiles agent if it is gone.

- A move's print run shows under the pane's name: "one agent under the
  pane's name during the move" failed. Two files in `~/.claude/sessions`
  held the pane's name: the pane's own interactive session and a
  short-lived process, gone at once. Likely the prepare step's print run
  (`claude/handoff.go`). It gets no `--name` so that it would not
  register; `nameSession`'s comment says so, for 2.1.336. Where it gets
  the name from on 2.1.337 is not known. tmux-agent already keeps two
  windows from sharing a name (it adds `-2`); this run has no window.
- A false "scheduled jobs did not move" alarm: "no alarm once the jobs
  fired" failed. The moved cron and wakeup fired in the new session, and
  the old one got none. Still, about 4 minutes after the move, the log has
  `alarm: scheduled jobs did not move: 7c0bc3ad` at a turn end of the new
  session. `jobsMissing` (`move.go`) skips a job that `came`. Which job
  7c0bc3ad is, and why `came` was false for it, is not known. A guess: the
  one-shot wakeup had fired and left the list.
- `check-move.sh` runs real Claude Code sessions: only the user runs it,
  with `! CLAUDE_SCRIPTED_OK=1 bash tmux-agent/scripts/check-move.sh`
  (the guard; the user's ban of 2026-12-04).
