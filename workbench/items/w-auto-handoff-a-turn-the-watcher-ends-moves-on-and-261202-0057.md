# w-auto-handoff-a-turn-the-watcher-ends-moves-on-and-261202-0057 — auto-handoff: a turn the watcher ends moves on, and the usage limit is told

## Why

Auto-handoff is on for three real agents since 2026-12-01 (v0.3.52). In the
first night no move finished: one stalled after its handoff was written, one
pane was armed but never got its time, and one stop hid its cause. Agents
here run other Stop hooks (go-gate, workbench's review), so
the first fault can meet every move. Until it is fixed, auto-handoff does not
go on for more agents.

User: asked to approve the Why, both entries, their checks and the 95%
threshold: "ok go on with those bug fixes" (2026-12-02).

## Entries

### bug: a turn whose end the watcher sees is not taken on

What was wrong: when the agent's other Stop hooks still run, tmux-agent holds
the turn, and the watcher ends it once Claude Code goes idle. After that, no
move step runs until something else happens in the pane. Seen on v0.3.52,
2026-12-01: ui (%4) at 22:51 armed with no time to fire (still so at 02:55);
tmux-plugins-data (%233) at 23:43 had its handoff answered, then stopped
"not done in 5m0s" in its old session.

Root cause, from the code, not reproduced yet: `look` reads the pane's state
once; `wentIdle` ends the held turn (flag done, pane armed), and `moveStep`
in the same look still sees the state from before (working, not armed).
Nothing makes the watcher look again.

Checks (each `go test ./tmux-agent/internal/contract -run '<name>' -v` prints
`--- PASS: <name>`):
- `TestHandoffHeldTurn/arms`: a turn whose Stop runs beside another Stop hook,
  which ends after the agent's status goes idle, and nothing else happens: the
  pane gets its time to fire (`@agent_handoff_at`).
- `TestHandoffHeldTurn/moves`: the same for the handoff turn: the pane goes on
  to the new session, and handoffs.jsonl has `moved`.

### bug: a handoff turn that meets the usage limit stops as "cut short"

What was wrong: Claude Code answers a prompt over the 5-hour limit with a line
of its own (model `<synthetic>`, error `rate_limit`). The move stopped with
"the handoff turn was cut short", which hides the cause. At the limit's reset
Claude Code continued the handoff turn by itself, in the old session, cold:
$1.47 for a handoff that no move takes. Seen 2026-12-01 on ui (%4).

What changes: such a stop says `the usage limit was reached`. A move does not
fire while the pane's last usage reading of the 5-hour limit is at or over
95%: it is skipped with that reason, and the pane's next real turn arms it
again.

Checks (as above):
- `TestHandoffLimit/stop`: a handoff turn answered by the limit's line: the
  move stops with `the usage limit was reached`.
- `TestHandoffLimit/skip`: a 5-hour reading of 95 at the time to fire: no
  handoff is typed; a skip with `the 5-hour limit is at 95%`.

Decision: 95%, the user's yes above.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
