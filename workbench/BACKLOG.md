# Backlog

Open bugs, features and ideas for tmux-plugins, one entry each. In each
section the entry to take first is first.

## tmux-agent: bugs

- `TestHandoffStops/the user goes elsewhere` (contract) failed once in a
  full `make test` (bug; cause not proven): 2026-12-11 03:20, load average
  about 40, `@agent_session = 1111…, want 6666…` right after
  `say(t, "/clear")`; it passed alone right after. Likely cause: `say`
  waits for `agent.drawn`, which the stub writes after any line, also one
  the watcher typed (`/handoff auto`) or one still being handled, so `say`
  can return before `/clear` ran; `wantOpt` reads once, with no wait.
- `TestPanelGoDuringKeyWrite` (cli) failed once in a full `make test` (bug;
  cause not found): 2026-12-10 18:1x, load average about 13 to 20 with
  other items' tests, on branch
  w-tmux-agent-a-turn-stays-working-while-its-agent-aw-261210-1514 at
  aef2251, whose change touches no panel code; it passed in that branch's
  four full runs before and alone right after (0.67 s). The failure's
  output was not kept. Next failure: keep the output, then find the cause
  as AGENTS.md says (up to 20 runs here, 20 on CI).
- `make dev` in an item's worktree leaves `~/.local/bin` pointing at
  nothing once `workbench merge` removes the worktree (bug): every
  tmux-agent call fails ("tmux-agent is not installed" at prefix f, and
  every hook) until `make undev` in the main checkout. Seen 2026-12-06:
  w-context-per-adapter-warm-compact-or-handoff-261205-0241 ran `make dev`
  at 23:29 and merged at 00:15 without `make undev`. Fix: `make dev`
  refuses a worktree, or the item's cleanup before merge runs `make undev`.
- A second Claude Code process under a pane's name during a move (bug;
  cause not found): in the user's `check-move.sh` run on Claude Code
  2.1.337 (2026-12-05 04:45), a process that lived about a second held
  the pane's name beside its agent, between 04:46:05 and 04:46:08 (the
  prepare step's print run, or a helper the peer's SendMessage started).
  A peer's SendMessage to that name can then fail. 19 runs after it did
  not show it again. The script now prints the process's session file,
  command line and variables, and those of its parents, when "one agent
  under the pane's name during the move" fails: the next failure gives
  the cause. Item w-move-bugs-on-claude-code-2-1-337-the-print-run-s-n-261205-0300
  has what was read in the code.
- A false "scheduled jobs did not move" alarm after a move (bug; cause not
  found): the same run raised it for job 7c0bc3ad at the new session's
  first turn end (04:52:01), though the moved cron and wakeup fired
  there. `jobsMissing` cannot name a one-shot due by then: the job was
  likely recurring (the yearly cron) or got a new id in the move. 19 runs
  after it did not show it again. The script now prints the move's jobs,
  each Stop's job list and the new session's carry rows when "no alarm
  once the jobs fired" fails.
- `check-move.sh`'s move can stop at `the answer has no handoff block`
  (bug; cause not found): in 2 of 6 runs of a scratch copy (one move on
  Haiku, Claude Code 2.1.336, 2026-12-04) the handoff turn's answer had
  the numbers 1 to 60 on screen, yet tmux-agent found no `~~~handoff` …
  `~~~` block. The transcripts were not kept; the next step keeps them
  (`MOVE_KEEP=1`) and reads the answer's lines.
- `check-move.sh` failed `no delivery in 60 s` once in 4 runs (bug;
  flaky script, cause not found): after the first move's wake turn, a
  second move started at once (the script keeps `@agent_handoff on` until
  the delivery is noted, and its lead fires at every turn end), and
  `delivered.jsonl` of the first new session never got the peer's
  message, though the agent had it. Seen 2026-12-04 at load average 37.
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
- A launcher stopped while it holds tmux-agent's lock keeps it (bug):
  Ctrl-Z on a cooked-mode agent (the terminal stops the whole job) right
  after its start left the launcher (`claude run claude`, state `T`) as
  the lock's holder in `/proc/locks` until the test ended; every
  tmux-agent call on that server, other agents' hooks too, then waited
  its 2 s and logged `going on without the lock`. Once the stopped job
  did not give the shell back in 10 s. Seen 2026-12-04 with the three
  cases of `TestPromptNoRunningAgent` in parallel on one server (4 of 9
  runs, one failed); a launcher that stops itself after its TUI agent's
  Ctrl-Z may do the same. The test stays serial until this is fixed.
- `check-prompt-held.sh` starts its agent with the user's MCP servers
  (bug): `--setting-sources project,local` leaves them in, and a model that
  calls one of their tools stops at a permission prompt. The move check
  got `--strict-mcp-config` for this (2026-12-05).
- The context share misses some of what sets Claude Code's compaction
  point (bug): `CLAUDE_CODE_AUTO_COMPACT_WINDOW`, which wins over every
  settings file; `modelSettings.<model>.autoCompactWindow`, which wins over
  the top-level value; an `autoCompactWindow` of `auto` (tmux-agent skips
  that whole file); with no `autoCompactWindow` set anywhere, a default
  below the context window (the catalog's
  `runtime.default_auto_compact_window`, a server's or an experiment's);
  and, for a pane whose agent has no status line command,
  a window below the catalog's (a model whose long window is an opt-in, an
  account held to less). Read from Claude Code 2.1.332's code, none seen
  on the user's machine.
- The window a status line told is wrong for a moment in three orders
  (bug, minor; each ends at the agent's next status line run): a session
  resumed in a new process with another model reads with the old
  process's window; `/clear`, when the new session's status line runs
  before the old session's SessionEnd hook, loses the new window; a
  second agent of the same type with a status line inside the pane takes
  the pane's window away. Found by a review, 2026-11-28; none seen.
- Panel: a split window's pane rows show no number. They show tmux's
  pane index (".1", ".2"), which the user finds odd; in the window the
  panel has joined they show ".2", ".3", as the panel takes index 1
  (seen at the demo of the open row, 2026-11-16; main does the same).
- Panel: the cursor shows one frame on another row (bug): when rows above the
  cursor come or go in a reload, fzf can draw the cursor for one frame on
  another row before place puts it back. Minor and cosmetic. Check first
  whether it still shows since one background go at a time.
- Phantom working flag (bug; waits for it to happen again): an idle agent pane
  went back to working with nothing to cause it. Seen once, on 2026-11-14 with
  v0.3.7: the turn ended at 03:16:51, and at 03:19:53 the flag went to
  working. Ruled out: no prompt in Claude Code's history, no transcript entry
  between the turn's end and Claude Code's recap (03:20:41), no subagent, no
  install or tmux-init, and the watcher never sets working. A recap in another
  pane left its flag alone. The likely cause is a hook event that Claude Code
  fired without a transcript line. No repro. Check first that
  `TMUX_AGENT_DEBUG=1` is in the agents' environment, so that
  `$XDG_STATE_HOME/tmux-agent/log` names each hook event. When it happens
  again, note the time and what was done in that window just before, and read
  the log around that minute.
- Panel: the client flicks between two windows (bug; waits for it to happen
  again): with the panel open, the client switched between a working agent's
  window and the window of the first agent row, about twice a second. Clicks
  and keys did not stop it; closing the panel did. Seen once, on 2026-11-15,
  on a dev build made before one background `sidebar go` at a time (580d4e9),
  so that change may have fixed it. Since v0.3.23 the log always traces each
  panel move, each switch the follow hook sees and each place, with the cause
  and `$FZF_ACTION`. When it happens again, note the minute and read
  `$XDG_STATE_HOME/tmux-agent/log` around it.

## tmux-agent: speed

- A hook makes about 15 tmux calls (display-message, set-option,
  list-panes), each 2.6 ms of CPU: about 15,000 a contract run, some 40 s
  of its 289 s of CPU, and every real hook pays them too. One batched
  read and one batched write per hook would cut most of them. Measured
  2026-12-04 (item w-the-contract-e2e-tests-take-104-s-make-the-slowest).
- The contract run ends in a drain of 2.5 to 6.5 s with fewer than 8
  tests running: parallel subtests, which go test queues after every
  top-level test (`TestHandoffLog`'s "moved" cases twice, as subtests of
  a subtest), and `TestPromptNotSubmitted`'s two cases of 11 s each,
  which wait out send's receipt. Starting the tests that wait out a
  product timeout first, as top-level tests, would cut part of it.
  Measured 2026-12-04 with `scripts/test-gaps.sh` over the whole run.

## tmux-agent: contract

- The tmux-peers skill's rules move into the session-start context
  (feature; the user agreed 2026-12-06, through workshop): beside the
  commands' usage (`cli/tools.go`), tmux-agent tells every agent what the
  skill still holds, then workshop deletes the skill. The text is
  workshop's `skills/tmux-peers/SKILL.md` at ec29077; its commit message
  has the blind runs per sentence. Only the sentences that changed
  behaviour move: a `--timeout` on `--wait`, and `--wait` in the
  background for a long turn; no text that starts with `/` or `!`, never
  `--raw`; on exit 3 tell the user and send nothing again; one agent
  unless the user names each one (a plural word: ask which). Exits 2, 4
  and 6 and the choice of `--wait` changed nothing: left out. Once a
  release has it, tell workshop (its backlog: "delete skills/tmux-peers
  when that release ships").
- Warm a session under `@agent_handoff_min_tokens` (120k) too: the skip
  is a move's, and a ping at 69k costs about a cent against about 50 cents
  to write the cache again.
- Each agent says its own state, and compaction mid-work (spike): the
  user (2026-12-05) asks whether tmux-agent should track the work per
  agent, with the agent itself saying whether it works or is done/idle,
  so that a compaction comes only at done/idle and a working agent is
  left to its own (Claude Code's auto-compaction). Questions: does
  stopping a working agent to compact, then going on, hurt its work; what
  Claude Code's own auto-compaction does mid-turn, and what it loses;
  what an agent with no compaction of its own does at its context limit,
  and whether tmux-agent should compact it by the same rule.
- Jobs as one thing for all agents (feature; after auto-handoff's core):
  what an agent has scheduled (crons, wakeups) and what runs for it in the
  background (shells, Monitors, watchers) seen as one kind of job, in one
  interface for all agents. Auto-handoff carries only scheduled jobs; a
  session with a running background shell or Monitor is not moved, and the
  user's agents often run such watchers. Then, too: give a job to another
  running agent, and fire one while its agent is closed, which needs
  tmux-agent's own scheduler.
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
- A moved session's first line starts with Claude Code's own "UserPromptSubmit
  operation blocked by hook:" before tmux-agent's header and the handoff. The
  user would rather not see it ("ofc would be better to not see that
  userpromptsubmit operation blocked by hook but I can live with that",
  2026-12-02). It is the way the preparing run puts the handoff in the
  session without a model call; another way needs one that Claude Code shows
  without the prefix.
- Version field in `list --json` (feature; waits for a second reader of
  `list`): the JSON of `start`, `close` and `task` carries `version`;
  `list --json` does not. The integration rules say every JSON of the contract
  has one. Add it before another tool reads `list` (a dashboard, the
  cross-machine agent list, workbench).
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
- Orchestration skill (idea): `tmux-agent send` and `read` exist, and the
  tmux-peers skill uses them on this machine. A skill that teaches agents
  to use them over ssh on another machine (`ssh HOST tmux-agent send
  --wait NAME`) is not written.
- Git label: ahead, behind and uncommitted (idea; waits until it is missed):
  the git label shows the branch and `wt` only. `↑3 ↓1` for commits ahead and
  behind, and `*` for uncommitted changes, were left out because each costs
  one more git call per hook event.
- A second agent's adapter (idea; waits for a need): the agent layer takes
  another agent with one adapter package, one registry line and its hook
  config in dotfiles. Codex is the likely next: hooks for turns, the pane
  title (through tmux's `pane-title-changed` hook) for working and needs input
  where its hooks lack them, and `codex exec` as a one-shot run. Without an
  adapter an agent already gets a failed flag on a non-zero exit.
- Process tracker (feature; optional, waits for the user to want it): a list
  of every process an agent started (shells, background jobs, dev servers,
  apps), under its session; what an ended session left shows as "no session",
  with keys to jump, kill, kill the group and show output, and a count on the
  pane's row. Orphan test, Claude Code 2.1.325: background Bash tasks stop at
  `/exit` (the default "Exit and stop tasks") and at kill-pane, but keep
  running after `kill -9` on claude; a `nohup … &` job always keeps running,
  and its parent is pid 1 at once, so a process tree cannot find it. None were
  left on a workstation after 10 hours. Full design: the launcher starts each
  run in its own systemd user scope in `agents.slice`; the cgroup keeps
  detached children; a live scope whose agent is gone holds leftovers; a hook
  finds its scope in `/proc/self/cgroup`, and the session records map scope to
  session to window. Not caught: apps started through `swaymsg exec`,
  `xdg-open` or D-Bus activation. Risk: a scope per agent changes the shutdown
  order that tmux-revive's shutdown guard was tested against; the guard then
  needs a new test. A cheaper form: list the processes with `CLAUDECODE=1` in
  their environment and no live claude above them, with a kill key; no scope
  and no change to shutdown, but it cannot tell which session a detached job
  belongs to. A use: workbench's merge or drop could kill what an item's
  agents left running in the worktree that goes. Open: at a session's end with
  processes left, list them, kill them after a delay, or ask; include
  processes the user starts in an agent pane; keep a log of finished
  processes; a popup of its own or rows in the panel. Size S-M.
- Event stream (idea; waits for its first user): `tmux-agent events`, one JSON
  line per change of a flag or a label, with a version. A part of the contract
  comes only when a tool needs it. Likely first users: the live-sections
  dashboard, the cross-machine agent list, a GUI. Open: what a line carries,
  and how a reader catches up after a gap.
- Automations (feature; parked): scheduled agent runs, each with a name, a
  schedule, a repo, where it runs (a new worktree through workbench, or the
  repo root), the agent, model, prompt and timeout. A systemd timer calls
  `tmux-agent start`; a list shows the schedules and their last runs. tmux has
  no forms, so a schedule is a file edited in nvim in a popup. Parked because
  Claude Code's own scheduled runs cover much of it. Check first what they
  lack.

## tmux-agent: panel and views

- Panel: two-press kill and a start marker (idea): ctrl-x could ask for a
  second press before it kills a window or pane; the row the panel opened on
  could keep a marker (Esc goes back to it).
- Usage and quota page (idea): what each agent subscription has used and when
  it resets, beside `tmux-agent tokens`. Offered, not decided. The readings
  are in tmux-agent's `usage.jsonl`.
- A log of what agents did (idea; its place is open): the user runs no
  workbench commands; agents do, so the user wants a log of what they did,
  workbench calls included. Not in tmux-agent for now. Suggested: workbench
  logs its own calls, since only it knows the item, the stage and the result;
  every agent's tool calls are in Claude Code's transcripts already, which a
  reader could show later; a workbench label could show the last action in the
  panel.
- Several live sections (idea; waits until the user knows which sections): a
  dashboard with more than the panel, for example the selected row's details
  (labels, the agent's last message, a task's state), an event log, git or
  tasks. The technique: a sway window, opened and closed by one key, runs a
  tmux session of its own with one pane per section in a fixed layout, as a
  second client on the same server. fzf's focus event sets a tmux option and
  the other sections redraw on it; the panel targets the work client by name,
  so Enter and Esc still move it. Data from `list --json` with a version, and
  the event stream. tmux-revive leaves the session out through
  `@skip_sessions`. Not chosen: a sway window per section, an own TUI, a web
  page. Check first by hand: a terminal window with a tmux session of a few
  panes (the panel's command, lazygit, a `watch` over `list --json`), no code.
- Dock inside a window (idea; the work is in dotfiles): a tool tied to one
  window or repo, such as lazygit, as a split pane that is a nested client of
  a hidden tmux-overlay session. One key shows and hides it; closing it, even
  with `prefix x`, loses nothing; a tinted background marks it. tmux-revive
  must leave such panes out of the save, which `@revive_skip` already does.

## tmux-agent: agy

Follow-up work to bring the Antigravity CLI (`agy`) adapter closer to Claude
Code's feature set.

- Model list prices (`Pricer`) (feature): add Gemini model prices in
  `agy/price.go` so `tokens spenders` reports dollar estimates instead of `?`.
- In-process session switch (`ResumeInputer`) (feature): support `/resume
  <id>` in-process if `agy` accepts a conversation ID directly.
- Hold `send` behind an unsent draft (`DraftReader`) (feature): inspect
  `capture-pane -e` for `agy`'s input box chrome to distinguish the faint
  placeholder from typed user text.
- Permission prompt `needs-you` notifications (feature): `agy` has no
  `PermissionRequest` hook; detect `agy`'s approval prompt in the watcher
  via `capture-pane` when `working` and quiet, and flag `needs-you`.
- Live idle detection (`Idler`) (feature): query
  `ConversationService/GetConversation` (`state.runState`) as the equivalent
  of Claude Code's `sessions/<pid>.json`, and handle `Stop:USER_CANCELED`
  clearing the flag cleanly.
- Account quota / rate limits (`StatusReader`), cache warming (`Warmer`),
  auto-handoff (`Handoffer`), and cross-session channel blocking (`Peer`)
  (parked): Claude-specific features without direct `agy` equivalents today.

## tmux-revive

- A deliberate `tmux kill-server` comes back by itself (feature): once
  dotfiles' tmux-attach runs `tmux-revive attach` again after its client
  exits, every open window restores the server the user stopped on
  purpose. A short-lived "stopped on purpose" mark that tmux-revive writes
  (a command the user runs in place of `kill-server`), which attach
  respects, would keep it stopped. The client exits 1 either way, so
  tmux-attach cannot tell the two apart.

## Cross-machine

Moving a conversation and the shared agent list wait for the second
workstation to run the new setup (dotfiles' main pushed, then its cutover).
tmux-agent and tmux-revive install on the workstation profile only; a server
that runs agents needs them in the common profile and a CI job for the
server's older tmux. Open for all three: which ones, in what order, and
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
