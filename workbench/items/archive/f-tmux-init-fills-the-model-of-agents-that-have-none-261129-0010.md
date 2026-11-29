# f-tmux-init-fills-the-model-of-agents-that-have-none-261129-0010 — tmux-init fills the model of agents that have none

Worked on main without the workbench ceremony, as the user asked for the
panel's items (2026-11-28).

## Why

Builds on f-panel-shows-each-agent-s-model-and-effort-261128-2244 (v0.3.43):
an agent started before that release shows no model and effort until its
next turn ends. User (2026-11-29): "can we show last turn model and
effort? like why not? [...] better than show nothing". `tmux-init`
(prefix r, and tmux's start) reads, once, the model and effort of the last
turn for every agent pane that has none.

## Check

1. On the user's tmux, an idle agent pane that shows no model on its
   second line: `tmux display -p -t <pane> '#{@agent_model}'` prints an
   empty line. After prefix r (`tmux-agent tmux-init`), the same command
   prints its last turn's model and effort (e.g. `opus 5.5 high`), and the
   panel shows it on the row's second line, without a turn of the agent.
2. A pane with a model keeps it; a pane with no agent, or a one-shot run,
   gets none.
3. `make test` passes.

## Proof
User (2026-11-29), on the check, put as "you press prefix r, and [the
three idle agents with no model] immediately show their model and effort
in the panel, while the other agents keep theirs": "Yes, build it".

Step 1 before the change (v0.3.43, the three idle panes):

```
$ tmux-agent tmux-init; echo exit=$?; for p in %0 %5 %21; do printf '%s ' $p; tmux display -p -t $p '#{@agent_model}'; done
exit=0
%0 
%5 
%21 
```

Test: `TestFillModels` (agent layer: a pane with none filled, one with a
model kept, a one-shot run and a pane with no agent left empty, one panel
reload). Break (`fillModel` writes nothing):

```
--- FAIL: TestFillModels (0.10s)
    gauge_test.go:248: pane %0: model "", want "opus 5.5 high"
    gauge_test.go:252: 0 panel reloads, want 1
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/agent	0.111s
```

Review finding (2026-11-29): `FillModels` put a model back on a run that
was killed and kept for a resume (`@agent` and its transcript stay, the
model is cleared on purpose, no agent process runs). Now it fills a pane
only while an agent process runs below it, as `WatchAll` finds one.
`TestFillModels` got a killed pane and a real agent process. Before the
fix (the check disabled):

```
$ go test -race ./tmux-agent/internal/agent/ -run TestFillModels
--- FAIL: TestFillModels (0.19s)
    gauge_test.go:271: pane %1: model "opus 5.5 high", want ""
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/agent	0.199s
```

After the fix:

```
$ go test -race ./tmux-agent/internal/agent/ -run TestFillModels -v
=== RUN   TestFillModels
--- PASS: TestFillModels (0.19s)
PASS
ok  	github.com/influento/tmux-plugins/tmux-agent/internal/agent	1.199s
```

`make test` (2026-11-29, after the fix): exit 0.

Step 1 and 2 on the user's tmux (dev build), after prefix r:

```
$ for p in %0 %5 %21 %4 %40; do printf '%s %s\n' $p "$(tmux display -p -t $p '#{@agent_model}')"; done
%0 opus 5.5 high
%5 opus 5.5 high
%21 opus 5.5 high
%4 opus 5.5 medium
%40 fable 5.2 high
```

(%0, %5, %21: the three idle panes that had none; %4, %40 had theirs
before and kept them.) User (2026-11-29), on the panel after prefix r:
"Yes, they show".
