# w-tmux-agent-agents-start-persistent-agents-by-name-261203-0114 — tmux-agent: agents start persistent agents by name, in a named repo

## Why

The user tells an agent "delegate it to X" (or ask, tell, reach X…). When no
agent named X runs, the agent starts X as an interactive agent in its own
window, then gives it the task and reports X's answer. X stays: it is an
agent the user and other agents can reach by name later, and it comes back
after a restart. `repo/X` starts X in that repository instead of the
caller's folder.

## Entries

<proposed by the item's session; see Notes>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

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

