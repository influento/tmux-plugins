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

Measured on 2026-12-18: Claude Code's transcripts name the window, branch
and folder themselves; agy's name none of them, so they come from its record,
the event log and the folder. Of 169 agy conversations in 7 days, 77 are
subagents' with no prompt; of 188 of Claude Code's, 53 are reviewers'.

First a live demo on the user's real sessions, read only, as AGENTS.md says
for a UI change; go on to the tests once the user has seen it.

Not in this item: a tie between a window and its sessions (`@revive_id` in the
record), and the commands `which`, `where` and `history`.

User: "lets do A. create agent to implement that" (2026-12-18)

## Entries

### feature: `tmux-agent resume`, one popup with the last week's sessions of every agent

For the user, who closed a window or lost it and remembers what they asked,
not which agent or which session it was: they find it by its words, see
enough of it to be sure, and are back in it with one key.

What changes: `tmux-agent resume --popup CLIENT` (for a key binding) opens
the popup of layout A over the client's pane; `tmux-agent resume --json`
prints the same sessions for scripts and for these checks.

Decision: a session counts from its last prompt or answer, not from its
file's time: opening a session, or a warm ping, does not make it new.

Decision: a review window is a session whose agent runs as a role named
`*reviewer` (`--agent wb-reviewer`). A session that an agent started under
the name `review-x` stays: the user may want it back.

Decision: a session with no prompt of its own (agy's subagents, a session
left right after `/clear`) is hidden too: there is nothing to know it by.

Decision: agy writes no branch in its transcript, so its row shows the
branch its folder is on now, where the session would go on.

Decision: from a folder with no sessions in the last 7 days the popup opens
on all repos. Outside git, "this repo" is the folder itself.

`Failed before:` checks 1 to 8, on 03a2c5d: `tmux-agent resume --json` prints
`usage:` and exits 2; there is no such command.

Decision: the window comes back under the name it had; one that another
window has gets `-2`, as any agent's.

User (2026-12-18), on Enter over an empty shell: "I would expect enter to
basically resume that session so it has to appear in sidebar and be opened as
any other window". So Enter always opens a window.

User (2026-12-18), on the key: prefix `u`.

Checks:

1. `tmux-agent resume --json`, with sessions of both agents in two
   repositories: each session of the last 7 days once, newest first, with its
   agent, id, window, repository, branch, model, context share, first prompt,
   last prompt, last answer and folder.
   Test: `TestResumeJSON`
2. The same list leaves out: a session that runs in a pane now, a one-shot
   run, one last used 8 days ago, one whose transcript is gone, one whose
   folder is gone, a `wb-reviewer`'s, one with no prompt.
   Test: `TestResumeLeavesOut`
   Test: `TestResumeLeavesOutAgyOneShot`
3. The popup opened from a pane in proj-a shows proj-a's sessions alone
   under `[this repo]`; Tab shows proj-b's too under `[all repos]`.
   Test: `TestResumeScope`
4. A typed word keeps the sessions that have it in a prompt, the window, the
   branch or the repository, and the top line says `N of M`.
   Test: `TestResumeSearch`
5. Enter closes the popup and opens a new window, in front, in the session's
   folder, that runs `AGENT --resume ID`, for either agent.
   Test: `TestResumeEnter`
6. ctrl-o resumes the session in the pane that the popup came from when that
   pane is at a shell prompt, and changes nothing but says why when a
   program runs there.
   Test: `TestResumeHere`
   Test: `TestResumeHereRefused`
7. Esc closes the popup; no window opens and the pane is as it was.
   Test: `TestResumeHereRefused`
8. On the user's real sessions `time tmux-agent resume --json` ends within
   1 second.
   pass, 2026-12-18, 9b87b50: 0.2 s.
9. A person looks: the popup reads as layout A, with the panel's colours,
   pointer and marks.
   User: "Keep it as it is", on the live demo (2026-12-18).

Outside: dotfiles binds prefix `u`: `bind u run-shell -b "tmux-agent resume
--popup '#{client_name}'"`.

## Review

Review 1, of 60d273f. Its head line says 2 real and 1 edge; its findings are
marked 1 real and 2 edge.

1. Real: ctrl-o at a vi-mode zsh prompt typed a broken command, or ran what
   was left there. Fixed: ctrl-c clears the prompt, and Enter is pressed only
   once the shell shows the whole command, with tmux-revive's code for it
   (now `internal/typein`). Failed before: `zsh: command not found: cgent`,
   and `touch xtmux-agent revive ...` ran. Test: `TestResumeHereViMode`
2. Edge, fixed: a long folder name in wide characters crashed the popup.
   Failed before: `index out of range [2] with length 2`. Test:
   `TestLineFit`
3. Edge, fixed: Enter opened the home folder for a folder with `#S` in its
   name; `start --cwd` too. Failed before: `w-two .../home`. Test:
   `TestResumeEnterFormatFolder`

## Notes

User (2026-12-18), on the final message, all its lines: "yes", merge.
