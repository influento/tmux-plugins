# Backlog

Open bugs, features and ideas for tmux-plugins, one entry each. In each
section the entry to take first is first.

## tmux-agent: contract

- Judge agy's warming (decision; from 2026-12-19, a few days after v0.8.2;
  only agy sessions restarted on v0.8.2 or later count): `tmux-agent dashboard --json`'s `cache_life` for agy
  gives the pings that kept the cache (`pings`), the returns after warming
  (`warmed`) and without it (`gaps`), by gap; each session's tally keeps
  them for good. If pings miss often (each miss reads the whole context
  again), turn agy's warming off or change `@agent_warm_every`. There is
  no off switch per agent: `@agent_warm_for_agy 0` falls back to the
  default (12h); a limit under the interval (`1m`) sends no ping, and
  `@agent_handoff off` stops compaction too. If warmed returns keep the cache where unwarmed ones
  did not, keep it. Before v0.8.2, 30-60 min unwarmed returns kept the
  cache 82% of the time, 1-2 h 45%, past 2 h 2%.
- Automations: more for a repeating schedule that starts an agent (feature;
  waits for a repeating job the user has): where it runs (a new worktree
  through workbench, or the repo root), the model and a timeout, as fields
  of `tmux-agent schedule`'s record; a list shows the last runs.
- Event stream (idea; waits for its first user): the event log
  (`events.jsonl`, version 1, read by `tmux-agent log --json`) already has
  a line for each flag change and session event, but for debugging: no
  follow mode, no line for a label's change, and no promise to tools.
  Left: a stream a tool can follow, with the label changes, as a part of
  the contract once a tool needs it. Likely first users: the live-sections
  dashboard, the cross-machine agent list, a GUI. Open: what a line carries,
  and how a reader catches up after a gap.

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
- TestScheduleHeldStaysWithSession (bug in a test; deleted): it read session
  A's transcript at once after `schedule look` returned. The look returns at
  the receipt, which the agent's UserPromptSubmit hook writes, and the stub
  writes the prompt's transcript row only after that hook exits, so the
  read can miss the prompt (`its conversation got ["turn in A"]`, while the
  log says `taken`). Bring it back with a wait for the prompt's row. It
  checked that a prompt held in a pane goes to the conversation it was set
  for, not to the one the user resumes there by hand.
