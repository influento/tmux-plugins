# Backlog

Open bugs, features and ideas for tmux-plugins, one entry each. In each
section the entry to take first is first.

## tmux-agent: contract

- Automations: more for a repeating schedule that starts an agent (feature;
  waits for a repeating job the user has): where it runs (a new worktree
  through workbench, or the repo root), the model and a timeout, as fields
  of `tmux-agent schedule`'s record; a list shows the last runs.

## Tests

- Test servers of a cut-off suite run stay (bug): 23 private tmux servers,
  with their stub agents and folders, still ran hours after suite runs that
  were cut off, though later runs made sandboxes. `tmuxtest` is meant to stop
  and remove each sandbox whose lock is free when the next one is made. The
  cause is not known.
- A session resumed with a warm cache may never be pinged (bug): when the
  ping is due at the resume, the watcher's one look comes before the agent has
  drawn its input box, logs `skipped: the agent is not idle at an empty input
  box` and does not try again. Shown by a stub that draws its box 1 s late.
  `TestWarmResumed` passed and failed on the same code because of it, and is
  deleted: bring it back with the fix, with a late box.
- A prompt typed as a warm ping ends can be rewound with the ping (bug):
  `keepStep` looks at `Kept`, a prompt that came after the ping, only before it
  types `/rewind`, and the prompt hook sets it only until then. A prompt taken
  in between is followed by the rewind, which may drop it from the
  conversation. Seen on CI: the rewind began 46 ms before the prompt's hook.
  `TestUserPromptDuringPing` passes and fails on the same code because of it.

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
