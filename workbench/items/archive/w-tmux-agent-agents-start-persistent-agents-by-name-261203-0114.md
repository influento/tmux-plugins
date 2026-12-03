# w-tmux-agent-agents-start-persistent-agents-by-name-261203-0114 — tmux-agent: agents start persistent agents by name, in a named repo

## Why

The user tells an agent "delegate it to X" (or ask, tell, reach X…). When no
agent named X runs, the agent starts X as an interactive agent in its own
window, then gives it the task and reports X's answer. X stays: it is an
agent the user and other agents can reach by name later, and it comes back
after a restart. `repo/X` starts X in that repository instead of the
caller's folder.

User: "go on" (2026-12-03), on the Why, both entries, their checks, the
names `--no-owner`, `@agent_repo_root`, exit 4, and an unset root as an
error.

## Entries

### 1. feature: start --no-owner

What changes: `tmux-agent start --no-owner` from an agent's pane opens the
agent with no owner: no `└` place under the caller, no orphan flag when the
caller ends, no owner in its session record (so none after a restart).
Without the flag, start is as before.

Checks:

- `start --no-owner --name kid-a claude` from an agent's pane: `list
  --json`'s row of kid-a has no `owner`.
  pass, 2026-12-03, 48ede15
- Then kill the caller's pane: kid-a stays unflagged, no `orphaned` reason,
  no notification.
  pass, 2026-12-03, 48ede15
- kid-a's session record has no `owner`.
  pass, 2026-12-03, 48ede15

Failed before: owner_test.go:199: start: exit 2, "", "usage:\n  tmux-agent run …" (no flag --no-owner)

Test: tmux-agent/internal/contract/owner_test.go TestStartNoOwner, all three
checks.

### 2. feature: start --repo NAME

What changes: `start --repo NAME` opens the window in `<root>/<group>/NAME`,
a git repository (it holds `.git`), the root from the tmux option
`@agent_repo_root` (`~` expanded); only one level below each group folder is
searched. No match, two matches, or the option unset: exit 4, the error
names the root, both paths, or the option. `--repo` with `--cwd`: exit 2.

Checks:

- With `grp-a/proj-a` a repo: `start --repo proj-a --name kid-a claude`
  opens a pane whose `#{pane_current_path}` is that repo.
  pass, 2026-12-03, 48ede15
- With `proj-a` in two groups: exit 4, stderr names both paths.
  pass, 2026-12-03, 48ede15
- With no `proj-x`: exit 4.
  pass, 2026-12-03, 48ede15
- With the option unset: exit 4, stderr names `@agent_repo_root`.
  pass, 2026-12-03, 48ede15

Failed before: start_test.go:217: exit 2, "usage:\n  tmux-agent run …" (no flag --repo; the same in each subtest)

Test: tmux-agent/internal/contract/start_test.go TestStartRepo, all four
checks.

Decision: a folder NAME without `.git` is no match.

Outside: dotfiles' tmux.conf sets `set -g @agent_repo_root ~/dev`.

Outside: workshop's skill `tmux-peers`: the create step (the words, the
`repo/X` form as `--repo repo --name X`, the typo guard, asking when X is
open in another repo, from the `repo` token in `list --json`, waiting with
`prompt --wait` and reporting the answer).

Not an entry: X comes back after a restart already: a window `start --name`
opens keeps its name, and its resume command resumes the session under it.

## Review

Review 1 (ae3646f): no bug found. Its run's orphan case may have sent one
desktop notification ("kid-e") outside the sandbox.

User: "go on" (2026-12-03), on the final message: merge.

## Notes

What the user agreed with the main session on 2026-12-03 (the entries and
their checks are still to propose):

- `tmux-agent start` from an agent's pane makes that pane the owner. The
  user wants X fully independent: a way to start with no owner.
- `start --repo NAME`: finds the git repository NAME one level below each
  group folder of a root (`~/dev/<group>/<name>`), the root from a tmux
  option. No list of repos to keep. Two matches or none: an error the agent
  shows the user. The window opens in that folder.
- X already open in another repository than the one named: the agent asks
  the user (skill side).
- Outside (workshop, skill `tmux-peers`): the create step. Words that create
  X when no window has the name: delegate to, hand (off/over) to, pass to,
  assign to, give X, have X do, get X to, ask, tell, reach, send to,
  message, ping. "Check on X" and "what did X find" never create. A name one
  or two letters from an open window's name asks the user (typo guard). The
  agent waits for X's answer and reports it.

User: "ok cool I agree with those we can start it" (2026-12-03), on the
points above; earlier answers: lifetime "Fully independent", answer "Wait,
report the answer", folder "by default it should be creator folder but if I
write it like dotfiles/X then it should be dotfiles one".

