# w-a-later-turn-without-asks-drops-the-earlier-ask-261214-2058 — A later turn without asks drops the earlier ask

## Why

A pane shows needs-you only while the user still has an open question. An
agent's turn that ends with asks flags the pane needs-you; a prompt from
another agent (`send`) parks that flag in `@attention_after_turn`, and
today it comes back at that prompt's turn end even when that turn ended
with no asks of its own. The agent moved on, so the ask is stale: the
user saw a `?` the agent itself no longer stood by. The same for every
adapter (Claude Code and agy).

User: "Yeah, I think it's exactly what we need to do, because like if
there was an ask and then it disappeared, then it should not still be
presented." "Also make sure it will work for both, anti-gravity and for
Claude integrations." Approved the entry and its checks: "Yeah, okay, go
on, start it." (2026-12-14)

## Entries

### bug: a turn's asks come back after a later turn that asks nothing

What was wrong: an agent ends a turn with a "Needs you" section (needs-you,
`1 ask: …`); another agent's `send` types a prompt; that turn ends with no
asks; the pane goes back to needs-you with the old ask, not done.

Root cause: <to find with the bugfix skill; first look: `markTurnEnd`
(`agent/hook.go`) drops the parked asks (`dropKeptAsks`) only when the new
turn has asks of its own, so a turn without asks ends with
`attention.Core.Set(Done)`, whose `afterTurn` sets the parked ask again>

Checks:

1. Claude Code (contract stub): a turn ends with an ask; a `send` prompt's
   turn ends with no ask. The pane is `done` with an empty
   `@attention_after_turn`, and stays so (no needs-you comes back).
2. agy (contract stand-in): the same steps, the same result.
3. A later turn that asks on its own still shows its own ask; an orphan's
   notice (`orphaned: <owner> ended`) parked by a prompt still comes back
   after that prompt's turn.

Old test: tmux-agent/internal/contract/send_test.go — `TestPromptIdleNeedsYou/asks` expects the old ask back after a turn with no asks; it now expects done.

Decision: a turn cut short (Esc, a cleared busy flag) gave no answer: the parked ask comes back, as before.

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
