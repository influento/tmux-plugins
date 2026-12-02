# w-panel-the-open-row-shows-the-tokens-in-context-261202-0254 — panel: the open row shows the tokens in context

## Why

The panel shows how full an agent's context is only as a share (`88%`). To
judge whether to compact, clear or hand off, the user wants the size behind
it: how many tokens the context holds. Hover would show it on demand, but
neither tmux 3.8 (no mouse-motion binding) nor fzf 0.75 (no hover event) can
react to a pointer that only moves. The row under the cursor is open already,
and its line two shows the model, so its model column is free for the count.

User: hover at the 88 should show how many tokens there are; "if first hard to
do we can do only 2nd": on select, show no model (it is on the next line), the
tokens instead, and keep the %. Number: tokens in context (2026-12-02).
User: "I do" (approves the Why, the entry and its checks, 2026-12-02).

## Entries

### feature: the open row shows its tokens in context in the model column

What changes: the share's numerator (`used`, the tokens of the last main-agent
model call or what a compaction left) is kept in a new pane option
`@agent_context_tokens`, written with the share and gone with it. On the open
row of an agent with no role, the model column shows that count, in the
share's colour: `980`, `142k`, `1.2M`. The share and the age stay. Closed
rows show the model as today; line two of the open row keeps the model.

Checks (each `go test ./tmux-agent/internal/<pkg> -run '<name>' -v` prints
`--- PASS: <name>`):
- attention `TestOpenRowTokens`: an open row with 142,000 tokens in context
  and share 88 shows `142k` where a closed row shows its model's short name,
  then `88%` and the age; the same row closed shows the model name.
- attention `TestOpenRowTokens`: counts format as `980`, `142k`, `1.2M`; an
  open row with no count shows nothing in the column (no model either).
- agent `TestShareTokens`: a transcript whose last call used
  142,000 tokens sets `@agent_context_tokens` to `142000`; a transcript
  with no model call clears it with the share.
- Person: in a demo panel, the cursor on an agent row shows its tokens and
  `%` on line one, the model on line two; moving away shows the model name
  again.

Decision: a row with a role keeps its role column: the count shows only where
the model column is (a row without a role, a panel wide enough for the
column).

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
