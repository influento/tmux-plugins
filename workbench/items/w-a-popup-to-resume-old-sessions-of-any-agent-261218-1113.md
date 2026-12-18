# w-a-popup-to-resume-old-sessions-of-any-agent-261218-1113 — a popup to resume old sessions of any agent

## Why

The user runs two agents (Claude Code and agy) and wants to find and resume
an old session of either in one view in tmux-agent, without each agent's own
resume command. Today each CLI lists only its own sessions, and a session's
name is its window's name, so many sessions in a list look the same.

What the user decided (2026-12-18):

- One popup for all agents. Layout A of three mockups: the list on the left,
  a preview on the right.
- Only sessions of the last 7 days: "I doubt I ever need to restore from that
  view session olden than 7 days tbh".

The layout, as the mockup showed it (the image, while it lasts:
`/tmp/claude-1000/s/333790311056/scratchpad/mock/a-list-and-preview.png`, and
`a-search-all-repos.png` beside it; its green box is a drawing mistake for
the mark `✳`):

- Top line: the search, the number of sessions, and `[this repo] all repos`,
  which Tab switches. It opens on the current repository.
- List: newest first, under a rule line for each day. A row has two lines:
  the agent's mark, the first prompt and the age; then the window's name,
  the branch (in all repos: the repository), the model in its effort's
  colour and the context share.
- Preview: window, repository, branch, model and context share, then the
  first prompt, the last prompt and the last answer.
- Keys: Enter resumes in a new window, ctrl-o in this pane, Esc closes.
- Colours, pointer and marks are the panel's.

Proposed by the agent in the mockup's talk, and not objected to: search
covers the prompts, window, branch and repository; hidden are sessions that
run now, one-shot runs (`claude -p`), sessions whose transcript or folder is
gone, and review windows.

Not decided, ask the user with the demo: whether Enter should use the
current pane when it is an empty shell, and the prefix key (check what the
user's tmux has bound; the binding itself goes in dotfiles, an `Outside:`
line).

Measured on the user's machine on 2026-12-18 (claims, verify before you
build on them): about 280 sessions pass these filters in 7 days, half of them
in one repository; over a third have no title; about a third had no window in
the event log, which then went back only 4 days. `tmux-agent revive AGENT
SESSION` resumes either agent's session by id.

First a live demo on the user's real sessions, read only, as AGENTS.md says
for a UI change; go on to the tests once the user has seen it.

Not in this item: a tie between a window and its sessions (`@revive_id` in the
record), and the commands `which`, `where` and `history`.

User: "lets do A. create agent to implement that" (2026-12-18)

## Entries

<one '### <bug|feature|spike>: <title>' for each thing that the work does, with the lines of its kind>

## Review

<each finding and its fix, or 'Review skipped: <the user's words>, <date>'>

## Notes
