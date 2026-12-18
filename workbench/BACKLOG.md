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
- Automations: repeating schedules that start an agent (feature; waits for
  `tmux-agent schedule` with one-time prompts, and for a repeating job the
  user has): a scheduled run of a new agent: a name, a schedule (`--every`),
  a repo, where it runs (a new worktree through workbench, or the repo
  root), the agent, model, prompt and timeout; a list shows the last runs.
- Session-window tie (feature; waits for moving a conversation to another
  machine, which needs it): a session's record does not know its window, as
  pane ids change at a restore. Decided: the hook writes the window's
  `@revive_id` (which tmux-revive keeps across restarts) into the record; a
  window's history is every record with that id, newest first. Readers, for
  scripts and tmux-peers: `tmux-agent which <window>` (the session id),
  `where <session>` (session:window, pane, flag) and `history <window>`.
- Event stream (idea; waits for its first user): the event log
  (`events.jsonl`, version 1, read by `tmux-agent log --json`) already has
  a line for each flag change and session event, but for debugging: no
  follow mode, no line for a label's change, and no promise to tools.
  Left: a stream a tool can follow, with the label changes, as a part of
  the contract once a tool needs it. Likely first users: the live-sections
  dashboard, the cross-machine agent list, a GUI. Open: what a line carries,
  and how a reader catches up after a gap.

## Cross-machine

Moving a conversation and the shared agent list wait for the second
workstation to run the new setup (dotfiles' main pushed, then its cutover).
tmux-agent and tmux-revive install on the workstation profile only; a server
that runs agents needs them in the common profile and a CI job for the
server's older tmux. Open for all of them: which ones, in what order, and
whether the server runs agents or is only a target for remote tmux.

- Remote tmux in a local window (feature; dotfiles only, any time): a local
  window runs `ssh <host> -t tmux attach`; a key (F12) turns the outer prefix
  off so keys reach the remote tmux, and the status line shows that. Dotfiles
  only, minutes of work, no code here.
- Move a conversation to another machine (feature; waits for the second
  workstation and the session-window tie): `tmux-agent move <window> <host>`
  copies the session's transcript and the work tree to the same paths on the
  other machine, opens a window there and resumes the session through
  `tmux-agent revive`. Relies on identical paths. Check first whether claude
  on the other machine resumes a copied transcript cleanly. Open: carry
  uncommitted work with rsync, or require a WIP commit and push. Size S.
- One agent list for all machines (feature; waits for the second workstation,
  and agents running on other machines every day): a poller merges each
  machine's `tmux-agent list --json` over a shared SSH connection; the status
  line counts per machine, and a flag on another machine shows as
  `host:session:window`. Needs the version field in `list --json`. The panel,
  a pane, already works over SSH. Size M-L.
- Version field in `list --json` (feature; comes with the agent list for all
  machines, its first reader): the JSON of `start`, `close` and `task`
  carries `version`; `list --json` does not. The integration rules say every
  JSON of the contract has one. Add it before another tool reads `list` (a
  dashboard, the cross-machine agent list, workbench).
- Orchestration skill (idea; waits for the second workstation): `tmux-agent
  send` and `read` exist, and the tmux-peers skill uses them on this machine.
  A skill that teaches agents to use them over ssh on another machine (`ssh
  HOST tmux-agent send --wait NAME`) is not written.
