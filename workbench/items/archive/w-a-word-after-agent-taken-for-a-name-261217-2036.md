# w-a-word-after-agent-taken-for-a-name-261217-2036 — a word after agent taken for a name

## Why

From the backlog:

A word after "agent" taken for a name (bug): the user's prompt "that
agent cannot end his session" got the line `no agent named cannot runs`
(2026-12-16). `notNames` in `agent/roster.go` has `can` but not
`cannot`, nor other verbs that follow a subject: `must`, `may`, `might`,
`can't`, `won't`, `doesn't`, `needs`, `runs`, `ends`.

Solve it with the bugfix skill, or, if it cannot be shown or is not worth fixing, remove it (and its test, for a flaky test whose cause is not found) and say why.

User: we need to go through bugs one by one and either solve them or remove. go through bugfix protocol. (2026-12-17)

## Entries

### bug: word after "agent" taken for a new agent name

What was wrong: prompts like `"that agent cannot end his session"` got `tmux-agent: no agent named \`cannot\` runs...` because `nameLines` treated the verb after `"agent"` as a new agent name to start.

Root cause: `notNames` in `tmux-agent/internal/agent/roster.go` omitted common modals and verbs that follow a subject (`cannot`, `must`, `may`, `might`, `shall`, `needs`, `runs`, `ends`). Contractions (`can't`, `won't`, `doesn't`) were already rejected by `validAgentName`.

Checks:
- `go test ./tmux-agent/internal/agent -run TestNameLines` passes with `"that agent cannot end his session"`, `"agent cannot end his session"`, `"agent must wait"`, `"agent may fail"`, `"agent might hang"`, `"agent needs help"`, `"agent runs tests"`, `"agent ends its session"`, `"agent can't stop"`, `"agent won't stop"`, `"agent doesn't respond"` producing no lines, while `"ask the agent docs to update the changelog"`, `"start an agent docs and give it the changelog"`, `"delegate the changelog to agent docs, then stop"`, `"create agent dotfiles/fonts"` suggest starting a new agent and `"the agent rleay"` still suggests `relay`.
  Test: TestNameLines

Failed before:
- `roster_test.go:58: lines = ["tmux-agent: no agent named \`cannot\` runs. If the user wants a new agent cannot, \`tmux-agent send --start cannot TEXT\` starts it and gives it TEXT."], want []` (and the same for `must`, `may`, `might`, `needs`, `runs`, `ends`).

## Review

- Finding 1 (real): an agent name after "the/a/an agent" (`"ask the agent docs..."`, `"start an agent docs..."`) lost its `send --start` hint because of the determiner rule. Fixed by reverting the determiner rule in `nameLines` (keeping the `notNames` additions) and adding both prompts to `TestNameLines`.

## Notes
