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

Root cause: `look` reads the pane's state once; `wentIdle` ends the held turn
(flag done, pane armed), and `moveStep` in the same look still sees the state
from before (working, not armed). Nothing makes the watcher look again.
Reproduced: with the stub, the move passed 3 of 4 runs while the test removed
the other hook at once: the Stop hook's own wake, handled after that look, gave
a second look. In real use the other hook runs for seconds, so that wake comes
long before; the tests wait for it (`settle`) and fail every time.

Checks (each `go test ./tmux-agent/internal/contract -run '<name>' -v` prints
`--- PASS: <name>`):
- `TestHandoffHeldTurn/arms`: a turn whose Stop runs beside another Stop hook,
  which ends after the agent's status goes idle, and nothing else happens: the
  pane gets its time to fire (`@agent_handoff_at`).
  pass 2026-12-02 8fd3e5b
- `TestHandoffHeldTurn/moves`: the same for the handoff turn: the pane goes on
  to the new session, and handoffs.jsonl has `moved`.
  pass 2026-12-02 8fd3e5b

Failed before:
- arms: `handoffheld_test.go:64: timed out after 10s waiting for @agent_handoff_at` (3 of 3)
- moves: `handoffheld_test.go:81: timed out after 15s waiting for the agent's box in a new session` (3 of 3)

Old test: tmux-agent/internal/contract/launcher_test.go — the stub agent
only gains what the new tests drive (a Stop hook run through a shell beside
another one, a run the turn starts, the limit's line, a `stopped` marker);
no old test's expectation changes.

### bug: a turn held by runs, which the watcher ends, is not taken on

What was wrong: a turn that ends while a run it started (a `claude -p` in a
background shell) runs on is held; the watcher ends it when the last run
ends, and the pane is armed with no time to fire. Found in this item's code.

User: "I arppove" (2026-12-02), to the entry and its check.

Root cause: the watcher ends such a turn in `nestedFor`, after the look's
`moveStep` ran, and nothing makes it look again.

Checks (as above):
- `TestHandoffHeldTurn/runs`: a turn that ends while a run it started runs
  on, which ends later, and nothing else happens: the pane gets its time to
  fire (`@agent_handoff_at`).
  pass 2026-12-02 8fd3e5b

Failed before: `handoffheld_test.go:64: timed out after 10s waiting for @agent_handoff_at` (3 of 3)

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
  pass 2026-12-02 8fd3e5b
- `TestHandoffLimit/skip`: a 5-hour reading of 95 at the time to fire: no
  handoff is typed; a skip with `the 5-hour limit is at 95%`.
  pass 2026-12-02 8fd3e5b

Failed before:
- stop: `handoffheld_test.go:65: timed out after 10s waiting for label ↻ stopped: the usage limit was reached` (the label said "the handoff turn was cut short")
- skip: `handoffheld_test.go:77: timed out after 10s waiting for the log to say handoff %0: skipped: the 5-hour limit is at 95%` (typed "/handoff auto")

Decision: 95%, the user's yes above.
Decision: a reading whose 5-hour window has reset by the time to fire does
not count: the limit it tells is over.

## Review

Review 1 (2026-12-02): no findings. Not run by the reviewer:
`tmux-agent/scripts/check-move.sh` (a move on the real Claude Code): it spends
the account's usage, and covers neither the held turn nor the usage limit.

User: merge: "yes" (2026-12-02).

## Notes
