# Backlog

Open bugs, features and ideas for tmux-plugins, one entry each. In each
section the entry to take first is first.

## tmux-agent: bugs

- `TestDashboardColumns` (contract) was deleted: it passes and fails on
  the same code (2026-12-17: `dashboard_test.go:177: at 300×60 the screen
  has 40 lines, the last "│  ✦ proj-a · task of proj-a …"; want block 8's
  foot on line 60 at most` at load average 26, then a pass alone). Cause:
  it waits until block 8's title shows, then reads the screen once; the
  dashboard writes a frame in one write, which tmux takes from the pty in
  chunks, so the read can catch the first frame half drawn. Write it again
  waiting until the frame's last line (block 8's foot) shows, then check
  the line count and the three columns at 300 and two at 200.
- `TestCloseDeadlineFromTurn/answer_to_the_asks` fails now and then (bug):
  on 2026-12-17, in `make test` at load average 40, `close_test.go:486:
  flag and hold = "needs-you ", want "working "`; alone at once after, it
  passed. The event log shows the stub took the prompt and the
  UserPromptSubmit hook flagged working 0.2 s later: `stays` may read the
  flag between `h.got` and the hook. Not shown.
- A held prompt never typed in (bug): on 2026-12-17 00:00 a `send` (v0.8.5)
  to a working Claude Code agent held the text (`send.held` in the event
  log, `prompts-<server>-<pane>.json` in the runtime folder), and three turn
  ends later it was still held, with no `@agent_prompt_held` on the pane,
  no line in the log, and the agent idle. Its launcher, and so its watcher,
  ran an older tmux-agent (started 2026-12-16 15:02); a dev build's `watch`
  for the same pane ran beside it, and a
  background shell of the agent's ran. Not shown which of these kept the
  prompt. Nothing tells the sender or the user that a held prompt waits
  past the turns it should have gone in at.
  Seen again on 2026-12-17 00:09 on the same pane, idle: `@agent_keep` still
  held a compaction's record from 2026-12-16 20:29 (`step` `done`, its `deadline`
  20:34 long past, its `pid` the live agent), and while `@agent_keep` is set
  `send` holds and the watcher types no held prompt. Likely cause: a done
  compaction's record that is never cleared, and nothing that ends a record
  past its deadline while its agent lives.
- A word after "agent" taken for a name (bug): the user's prompt "that
  agent cannot end his session" got the line `no agent named cannot runs`
  (2026-12-16). `notNames` in `agent/roster.go` has `can` but not
  `cannot`, nor other verbs that follow a subject: `must`, `may`, `might`,
  `can't`, `won't`, `doesn't`, `needs`, `runs`, `ends`.
- A move and Claude Code's `/goal` and `/loop` (spike, then bug if lost):
  a goal lives in its session (the transcript's `goal_status`
  attachments), so the new session likely starts with none, and an unmet
  goal stops being followed; the handoff carries it only as prose. Does
  a move keep an unmet `/goal`, and a fixed-interval `/loop` (its
  recurring cron fires in the new session)? If not, carry them, or skip
  the move with a label. A dynamic `/loop` is kept: its wakeup moves and
  fires in the new session, which goes on with it (`check-move.sh`, Claude
  Code 2.1.336). Seen 2026-12-04: the coordinator's goal was met at 03:00, before
  its move at 03:50, so nothing was lost that time.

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
- Scheduler: jobs and automations that fire while no agent runs (feature):
  tmux-agent's own scheduler fires one-shot and recurring prompts, on the
  `tmux-agent job` / `jobs` layer. A job for an agent that is closed resumes
  or starts it, then delivers the prompt. An automation is a scheduled run
  of a new agent: a name, a schedule, a repo, where it runs (a new worktree
  through workbench, or the repo root), the agent, model, prompt and
  timeout. A systemd timer calls `tmux-agent start`; a list shows the
  schedules and their last runs. tmux has no forms, so a schedule is a file
  edited in nvim in a popup. Check first what Claude Code's own scheduled
  runs lack: they cover much of the automations.
- Session-window tie and resume (feature; nothing blocks it): each window
  remembers the agent sessions that ran in it, ended ones included, and one
  key resumes one of them. Each session already has a record in
  `$XDG_STATE_HOME/tmux-agent/sessions/<agent>/<id>.json`, never deleted, with
  its title, folder, last flag, how it ended and the pane it last ran in. A
  record does not know its window: pane ids change at a restore. Decided: the
  hook writes the window's `@revive_id` (which tmux-revive keeps across
  restarts) into the record; a window's history is every record with that id,
  newest first; the user searches by window name; an agent the user exited
  stays closed after a restart, and this resumes it by hand. Proposed readers:
  a resume picker (`prefix R`: resume here, in a new window, or pick from all
  windows), and `tmux-agent which <window>` (the session id),
  `where <session>` (session:window, pane, flag) and `history <window>`, for
  scripts and tmux-peers. It overlaps `claude --resume`, which lists the
  sessions of the current folder. The process tracker, prompt and read, and
  moving a conversation to another machine build on it. Open: show all of a
  window's sessions or only the last 30 days; should a plain `claude` in a
  window with history offer to resume; a popup of its own or a mode of the
  panel. Size S, about a day; a live demo first.
- Subagent stats and view (idea): `tokens --by type` already gives the runs
  and tokens per subagent type. Not built: per type, the failed runs and the
  median time, and the runs at depth 2 or more and in the background, from the
  subagent records (proposed `tmux-agent stats subagents --since 7d`); and a
  panel view of the subagents. Not checked yet: whether a subagent's MCP
  dialog notification carries its `agent_id`, so the needs-you goes to the
  right agent.
- `wait-output` (feature; parked): `tmux-agent wait-output <pane> <pattern>`
  blocks until a pane prints a pattern, for example `listening on :3000` or
  `passed|failed`. It knows no agent and needs nothing else; about two hours.
  Useful for scripts and agents that start a server or a test run in a pane
  they can see.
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
