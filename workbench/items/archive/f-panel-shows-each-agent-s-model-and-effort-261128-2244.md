# f-panel-shows-each-agent-s-model-and-effort-261128-2244 — Panel shows each agent's model and effort

Worked on main without the workbench ceremony, as the user asked for the
panel's items (2026-11-28).

## Why

User (2026-11-28): "want to see effort level and model name for each
agent somewhere in sidebar". The panel shows no model or effort, so the
user cannot tell which agent runs on which model or at which effort
without going to its pane.

Shown in a demo (2026-11-29) in three places: on the labels line, on the
cursor's row only, and in the role column. User chose "A: on the labels
line": each agent row's second line shows, dim, after its labels, the
model of its last turn and that turn's effort, e.g.
`⎇ feat-0 · opus 5.5 high`.

## Check

1. On the user's own tmux with the dev build: each Claude Code agent's
   row shows on its second line, after the branch, its model and effort,
   in the form `opus 5.5 high`.
2. In one agent, `/effort low`, then a prompt: once the turn ends, that
   row shows `low`. `/model` to another model, then a prompt: the row
   shows that model.
3. `make test` passes.

## Proof
User (2026-11-29), on the check above: "Agree, build it".

Tests: `TestModel`, `TestShortModel` (adapter), `TestModelFollowsTurns`
(agent layer), `TestModelOfPane` (contract, the real launcher),
`TestRenderModel` (panel). Breaks, each undone after its run:

The model never written (`setShare` drops `@agent_model`):

```
--- FAIL: TestModelFollowsTurns (0.28s)
    gauge_test.go:212: start: model "", want "opus 5.5 high"
    gauge_test.go:212: a tool: model "", want "opus 5.5 high"
    gauge_test.go:212: turn end: model "", want "opus 5.5 low"
    model_test.go:21: @agent_model = "", want "opus 5.5 high"
```

Line two without the model:

```
--- FAIL: TestRenderModel (0.00s)
    pick_test.go:520: rows:
         ? ✳  gamma
           ● .0 ✳  agent-a                 5m
                   ⎇ main · t
           ? .1 ✳  agent-a                 4m
```

The session's effort over the turn's:

```
--- FAIL: TestModel (0.00s)
    --- FAIL: TestModel/the_turn's_effort_wins (0.00s)
        model_test.go:36: Model = "opus 5.5 medium", want "opus 5.5 high"
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/agent/claude	0.012s
FAIL
```

Decision for a case no step covers: a model id that is not Claude's
`claude-<family>-<n>-<n>` shape shows as it is (`TestShortModel`:
`model-x`); control characters in the transcript's fields are dropped
(`TestModel`: "control characters").

`make test` (2026-11-29): exit 0. Review (2026-11-29): no bugs. The
share's debug line went back to after a successful write, as before the
change. Linter (go-gate): `slices.Backward` and `strings.SplitSeq` in
`model.go`.

Test book (2026-11-29), lines 1 to 4 (model and effort on line two;
`/effort` and `/model` followed; the decisions; a task's role row): user,
"Every line passed".
