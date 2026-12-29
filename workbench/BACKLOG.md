# Backlog

Open bugs, features and ideas for tmux-plugins, one entry each. In each
section the entry to take first is first.

## tmux-agent: contract

- Automations: more for a repeating schedule that starts an agent (feature;
  waits for a repeating job the user has): where it runs (a new worktree
  through workbench, or the repo root), the model and a timeout, as fields
  of `tmux-agent schedule`'s record; a list shows the last runs.
- No test holds that a held arrow in the panel leaves no queue of moves
  (test): `TestPanelHeldKey` passed and failed on the same code and is
  deleted. It sent 69 keys 30 ms apart and gave the cursor 5 s after them to
  reach the top row; fzf runs a shell for each key, which took over 130 ms at
  a load of 60, so the keys themselves were still queued. A new test must not
  depend on how fast the machine takes the keys.

## Tests

- `TestLookReadsGitUnlocked/no_session_yet` (`tmux-agent/internal/agent`)
  fails intermittently when parallel tests spawn subprocesses (bug):
  `internal/lockfile` unlocks only by closing the fd, so a child process
  forked concurrently can briefly hold a duplicated fd and keep the flock
  until exec; explicit `LOCK_UN` before `Close` avoids the race.
- `TestTmuxHookDeathShowsNothing` (`tmux-revive/internal/revive/revive_test.go`)
  fails under load (bug): it renames the test binary away and then writes a
  stub, leaving a gap where a hook finds no binary (`returned 127`).
- `TestRosterOwners` and `TestRoster` (`tmux-agent/internal/contract`)
  fail intermittently under load (bug): a git-label race between the watcher
  re-read (`watch.go`) and hooks can flip an agent's `repo` field between
  prompts.
- Three tests fail on an overloaded machine (bug).
  `TestHeadOfAheadBehindDirty` (`tmux-agent/internal/git`) gets no answer
  when a git call takes longer than `git.Timeout`, 1 s. Causes not known:
  `TestPanelKeyBackDuringGo` (`tmux-agent/internal/cli`; the cursor was on
  `=proj-a:2` after the key back and the reloads), and a test of
  `tmux-agent/internal/contract`, by its dump `TestRunNamesTheAgent`, that
  failed after its rename to `notes`; 20 runs of it alone passed.

## Tooling

- Remove temporary `temp` and `prep` entries from `workshop.leaks_allow` in
  `.workshop/workshop.conf` (cleanup): added as a workaround for false-positive
  word matches in `workshop leaks` on generic Go identifiers/comments.

## Cross-machine

The shared agent list waits for the second workstation to run the new setup
(dotfiles' main pushed, then its cutover).
tmux-agent and tmux-revive install on the workstation profile only; a server
that runs agents needs them in the common profile and a CI job for the
server's older tmux. Open for all of them: which ones, in what order, and
whether the server runs agents or is only a target for remote tmux.

- Remote tmux in a local window (feature; dotfiles only, any time): a local
  window runs `ssh <host> -t tmux attach`; a key (F12) turns the outer prefix
  off so keys reach the remote tmux, and the status line shows that. Dotfiles
  only, minutes of work, no code here.
- One agent list for all machines (feature; waits for the second workstation,
  and agents running on other machines every day): a poller merges each
  machine's `tmux-agent list --json` over a shared SSH connection; the status
  line counts per machine, and a flag on another machine shows as
  `host:session:window`. The panel,
  a pane, already works over SSH. Size M-L.
- Orchestration skill (idea; waits for the second workstation): `tmux-agent
  send` and `read` exist, and the tmux-peers skill uses them on this machine.
  A skill that teaches agents to use them over ssh on another machine (`ssh
  HOST tmux-agent send --wait NAME`) is not written.
