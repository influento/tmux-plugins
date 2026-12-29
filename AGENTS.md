# tmux-plugins

Custom tmux plugins, and jobgate, written in Go, released together as
prebuilt binaries through GitHub Releases. The repository is public.

## Repository Structure

```
tmux-plugins/
  go.mod               # one module for all plugins: github.com/influento/tmux-plugins
  Makefile             # build, vet, test, dist, dev/undev, release
  internal/tmux/       # shared tmux client (timeouts on every call, batches)
    tmuxtest/          # private-server test harness, self-install of test binaries
  internal/foreground/ # what runs in the foreground of a terminal: a shell at its prompt, or a program
  internal/typein/     # types a command into a pane's shell, and runs it once it shows whole
  internal/cells/      # how many terminal cells text takes
  internal/shell/      # quoting words for a POSIX shell or zsh
  internal/lockfile/   # flock locks: Lock waits until ctx ends, TryLock does not; a holder can hand its lock to a child
  internal/layout/     # tmux 3.8 JSON layouts: remove panes, scale, number
  internal/applog/     # a log file that moves to .old past a size
  internal/agentbox/   # an agent's box: a systemd scope tmux-agent makes, jobgate caps
  internal/hookjob/    # a tmux hook's job prints nothing and exits 0 (tmux 3.8 crash)
  tmux-warp/           # search-and-jump; tmux-warp.sh stays at this path
  tmux-agent/          # agent flags, pickers, hooks, launcher (P0 step 2)
    internal/          # its packages; the compiler keeps them from tmux-revive
  tmux-revive/         # save and restore all of tmux, attach (P0 step 3)
    internal/
  jobgate/             # heavy jobs share the machine; a measurement runs alone
    internal/
  .github/workflows/
    ci.yml             # vet + tests on every push; a v* tag also publishes
```

Each plugin's packages live under its own `internal/`, so tmux-agent and
tmux-revive cannot import each other: they meet only through tmux options
(`@revive_cmd` on a pane, `@revive_id` on a window). Shared code goes in the
root `internal/`.

## Build, test, release

- `make build`: the binaries in `bin/`. `make vet`: go vet, gofmt, and
  a check that every action in `.github/workflows` is pinned by commit SHA.
- `make test`: vet, then `go test -race ./...` (`make test-run`: the tests
  of `PKGS` alone; for `./...`, heavy tmux-server packages in `SERIAL_PKGS`
  run one by one at the end). The characterization tests run the bash scripts of
  the dotfiles checkout in `DOTFILES` (default `../dotfiles`) at the commit `DOTFILES_REF` in `ci.yml`, not at its HEAD:
  dotfiles deletes them at the cutover. The Makefile extracts them to a
  temporary folder, exported to the tests as `TMUX_PLUGINS_DOTFILES`; without
  a checkout that has the commit they skip.
- `make dev` / `make undev`: link the `bin/` builds into `~/.local/bin`, and
  remove the links. An installed release is kept as `<name>.release` and comes
  back on undev. Dotfiles' install skips symlinks.
- `make release V=vX.Y.Z`: on a clean `main` that matches `origin/main`, with
  a version after the last tag, waits until CI on the push to main for that
  commit passed (`scripts/ci-passed.sh`; it runs no tests itself), then tags
  and pushes. There is
  no tag hook: every release is an explicit command. The first release with
  three plugins is v0.2.0. An agent runs it, at the user's go; ask before
  every push to `main` and every tag.
- CI (`ci.yml`) runs in an `archlinux:base-devel` container (from Docker's
  official images on `public.ecr.aws`, not Docker Hub) on amd64, as a
  non-root user, with `TMUXTEST_REQUIRE=1` so a missing tmux fails instead of
  skipping. It checks out dotfiles at the pinned `DOTFILES_REF` for the
  characterization tests. Its tests run in two jobs on two runners: the
  contract tests (`make test-run PKGS=...`), and vet with the rest. On a
  `v*` tag only the release job runs, with no tests: it waits for the run
  of main's push for the same commit to pass, then runs `make dist` and
  publishes the release.
  Neither the tag's job nor `make release` runs tests: testing the same
  commit again was half of a release's time.
- Tests run in parallel: `.claude/rules/tests.md` (loaded with a test file).
- Release assets: `<binary>-linux-{amd64,arm64}` for each binary (`PLUGINS`),
  `tmux-warp.sh`, and `SHA256SUMS` over all of them. Dotfiles pins
  `TMUX_PLUGINS_VERSION` and the sha256 of `SHA256SUMS`. The asset names
  `tmux-warp-linux-*` must not change: older dotfiles installs follow
  `releases/latest` and fetch exactly those.
- Every binary prints `--version` exactly as its tag (`-X main.version`).

## Testing

Unit tests use synthetic data. Integration tests use `internal/tmux/tmuxtest`:

- `tmuxtest.Start` runs a private tmux server in a sandbox with its own HOME
  and XDG directories, and stubs for `notify-send`, `claude`, `swaymsg`,
  `systemctl`, `systemd-inhibit`, `busctl` and `loginctl` first on PATH; `Calls(name)` returns what each stub received, parallel
  calls included. The sandbox environment is an allowlist, so nothing
  reaches the user's desktop, tmux server or agent session, and its PATH
  leaves out the user's home, so installed copies in `~/.local/bin` never
  run in place of the code under test. At cleanup the sandbox kills every
  process still running with its environment (a notifier a hook left in
  the background), the tmux server too, before its folders go. No test
  cleanup runs `kill-server`: an exiting server starts its
  `session-closed` hook jobs, which can outrun the kill. A test process
  that dies (a signal, the panic of `-test.timeout`) runs no cleanups,
  and one that runs out of time (a throttled machine) leaves the
  runtime folder: a test process holds a lock in each sandbox's runtime
  folder, and the next test process that makes a sandbox stops and removes
  each one whose lock is free.
- The socket goes in a short directory with `-S`: a unix socket path must fit
  in 108 bytes, and `t.TempDir()` paths do not.
- Servers start with `-f` and a test config, never the user's.
- `Attach` gives a real client through `script(1)` for tests that need one
  (command-prompt, popups, client focus); the standard library has no PTY.
  `Type` sends keys to it.
- `InPane` points plain `tmux` calls in the test process at the private
  server and a pane, for in-process tests of code that runs `tmux`.
- A package whose tests run code in the test process calls `Main` (or
  `SelfMain`) from `TestMain`: it takes the user's tmux server and runtime
  and state folders out of the process's environment.
- `InstallSelf` puts the test binary on the sandbox PATH under a plugin's
  name, and `SelfMain` in `TestMain` runs the plugin's main when the binary
  starts that way. Each plugin's `selftest` package wraps the two.
  A test binary started with arguments but no `-test.` flags (a notifier
  that in-process code under test spawns as itself) refuses to run the
  tests: they would start it again, without end.

Fixtures and test names use neutral names (`proj-a`, `host-b`): no real
window, host or project names, session ids or home paths.

Keep the machine's load low: one test command at a time, no `-count=N`
loops, stress runs or parallel copies of a test (each session's go-gate
Stop hook runs `go test` too). Check `uptime` after a run. To find
the cause of an intermittent failure, you may run the test up to 20 times
here, one at a time, and 20 times on CI, on a throwaway branch. Do not ask
before or between the runs. If you find the cause, fix it. If you do not
find it, ask the user once: search more or remove the test. A flaky test
gets its cause found and proven, never a tolerance: no retry, no longer
timeout. A failing test whose cause can't be found is removed.

## Plugin: tmux-warp

Search-and-jump tool for tmux. Type a char or word, see matches with labels,
press label to jump.

### Architecture (follows tmux-jump pattern)

1. **Shell wrapper** (`tmux-warp.sh`): clears `@warp_query`, then calls
   `tmux command-prompt` to store the search query (char or word) into the
   `@warp_query` tmux option, then execs the Go binary; a prompt left with
   Esc sets no query, and the wrapper ends without the binary
2. **Go binary** (`tmux-warp`): polls the `@warp_query` option for the query,
   finds matches in pane content, renders overlay with labels to pane TTY,
   spawns `command-prompt -1` for label selection into `@warp_label`
   (multi-char labels prompt iteratively), then jumps cursor via
   `tmux copy-mode` + `send-keys -X`

The binding works both in the foreground (`run-shell`) and with
`run-shell -b` on tmux 3.8; `TestBindingModes` checks both. Dotfiles binds it
in the foreground. (An older design read the query through `run-shell`, which
deadlocked in the foreground; that is gone since input moved to tmux options.)

### How input works

- Search input goes through `tmux command-prompt` (no `-1`) which captures a
  full string (char or word) via tmux's event loop — NOT by reading from the
  pane TTY
- Result is stored via `set-option -p @warp_query "%%%"` (pane-scoped, so
  concurrent runs on different panes of the same server do not collide) — NOT
  `run-shell`/`printf`. command-prompt substitutes into the template and
  re-parses the result, so sending it through a shell (`run-shell`) lets query
  metacharacters (`$ ; " ` + backtick) execute. A tmux option has no shell
  layer, and `%%%` inside double quotes escapes quotation marks and tmux
  double-quote specials, so `'`, `"`, `\`, `$`, and `;` are stored literally.
- Go binary polls `show-options -pv -t <pane> @warp_query` with 10ms ticks,
  10s timeout; the option is unset until submit (show-options exits non-zero),
  then holds the value. The binary clears the option after reading; the
  wrapper also clears it before the prompt to avoid a stale read
- For label selection after overlay is shown, Go spawns `command-prompt -1`
  with `exec.CommandContext` bounded by the input timeout, storing the key
  via `set-option -p @warp_label "%%%"`. When the `command-prompt`
  process exits (e.g. Esc cancel), it signals the poller so one final option
  read runs and a cancelled prompt returns immediately; on return or timeout,
  the context is cancelled and the child is reaped
- Multi-char labels: prompts iteratively, collecting one char at a time until
  an exact label match is found or no labels share the prefix
- `command-prompt` must NOT use `-t paneID` — it takes a target-client, not a
  pane; passing a pane ID silently breaks input. Also omit `-t <paneID>`
  inside the `command-prompt` template (`set-option -p`), because
  `command-prompt` substitutes `%1` anywhere in the template and corrupts
  pane IDs such as `%1` or `%10`

### How the jump moves the cursor

Copy mode, `top-line`, then `cursor-down` to the target row, `start-of-line`,
and `cursor-right` by grid cells. Never one flat `cursor-right` count across
rows: what a line break costs depends on `mode-keys` (vi stops on the last
cell, emacs one past it), and the old flat count landed one cell right per
row on tmux 3.8. A grid cell holds a base rune and its combining marks; a wide
rune is one step but two screen columns. `TestJumpLandsOnTarget` checks both
mode-keys settings on a real server.

### Debug logging

Off by default. Set `TMUX_WARP_DEBUG=1` to enable. Logs go to
`$XDG_RUNTIME_DIR/tmux-warp.log` (falling back to `$TMPDIR/tmux-warp-<uid>.log`),
created with mode `0600` and `O_NOFOLLOW`; override the path with
`TMUX_WARP_LOG`. Shows pane state, chars received, match counts, jump steps.
Check this first when debugging.

## Plugin: tmux-agent

Shows what each agent pane needs (flags, status counts, pickers, jump,
notifications) and starts agents through one launcher, `tmux-agent run`.
Ported from dotfiles' tmux-attention and claude-tmux in P0 step 2.
`tmux-agent --help` lists the subcommands.

Packages in `tmux-agent/internal/`:

- `attention`: the core. Flags in the `@attention*` pane options, status
  counts, sweep, list, borders, jump, notifications. Knows no agent.
- `agent`: the agent layer. The hook handler, the launcher, the
  nested-agent rule, agent names, the title sweep, the git label, the
  context share, the watcher. Knows no particular agent.
- `agent/spec`: the leaf adapter SPI (interfaces, neutral events, session
  and job types, registry, transcript line reader). Imports only the
  standard library, `store` and `tally`.
- `agent/handoff`: moves, pings and compactions of an idle session. It
  knows the agent layer only through its `Host`, which `agent/handoff.go`
  implements, and never imports `agent`. What it decides
  (`handoff_plan.go`) and what it writes (`handoff_format.go`) are
  functions of values, with no I/O.
- `agent/internal/files`: writes small private files, for `agent` and
  `agent/handoff`.
- `agent/proc`: the process table (the agent processes of a pane and of a
  hook, nested runs) and the operations on agents' boxes (`BoxEnv`). Never
  imports `agent`. `proc/proctest`: process tables for tests.
- `agent/scan`: the background reads of the agents' own files: token tallies,
  the records of ended subagents, limits, the sessions to resume. It has no
  tmux: `Env.Scan` gives its `Config` what it needs of the panes. Never
  imports `agent`, `agent/proc` or `attention`. `scan/scantest`: agents with
  files to read, for tests.
- `agent/claude`: the Claude Code adapter: hook mapping, one-shot and resume
  arguments, a move's adapter side (cache time, hold, prepare, jobs,
  `/resume ID`), the session's name (`--name`, `/rename`, its input box), the
  session's title for the token report (Claude Code's own `ai-title` from
  the transcript, cut at a word to 24 characters; the first prompt until
  then), the interrupt line of a turn cut short, the context used, the
  turn's last shell command and auto-mode blocked tool call, `/compact` and the warm ping with its rewind,
  and whether the session's `/goal` is open (its transcript's last
  `goal_status` row).
- `agent/agy`: the Antigravity CLI (`agy`) adapter: `hooks.json` mapping
  (including `EmptyReplyer` emitting `{}` on hook stdout, `Teller` via
  `injectSteps` and `ToolNoter`: `BypassSandbox`), one-shot/resume/role arguments, panel mark (`✦`), and
  `transcript.jsonl` readers (usage, context, model/effort, answers, last
  `run_command`, running tasks, stand-in title from the prompt inside
  `<USER_REQUEST>`; tool args as strings of JSON there, as JSON values in
  the `transcript_full.jsonl` the hooks name), its limits (`LimitReader`:
  `agy usage --json`), the empty chat `/new` and `/clear`
  leave on screen (`EmptyChat`; agy writes its `history.jsonl` then), and
  the warm ping (`Warmer`, `Rewinder`), whose turns its answers, title and
  usage readers tell apart.
- `agent/internal/adapter`: what the adapters share: lenient JSON fields,
  transcript tails, titles, screen text. Only packages below `agent` can
  import it.
- `git`: the one place that runs git: a folder's branch and whether it is
  a linked worktree, in one `rev-parse` (a second for a detached HEAD),
  then commits ahead, behind and uncommitted changes from one `status`
  (two more calls for a branch with no upstream).
- `store`: one JSON record per session in
  `$XDG_STATE_HOME/tmux-agent/sessions/<agent>/<id>.json` (mode 0600, never
  deleted), one per subagent in `<id>/subagents/<subagent id>.json`, the
  session's token tally in `<id>/usage.json`, and the lock.
- `tally`: adds the tallies and subagent records up into `tokens`' rows.
- `events`: the event log, `events.jsonl` (see below).
- `theme`: the colours, from the palette in tmux.conf.
- `draw`: lines of coloured text by the cell (wide characters, cuts,
  wraps), for `dashboard`, `resume` and the panel.
- `resume`: the resume popup's list, search and drawing, as text (the
  sessions are `agent/scan/resume.go`'s, the terminal and the keys `cli`'s).
- `dashboard`: draws `tmux-agent dashboard` as text (its numbers and acts
  are `tally/dash*.go`'s).
- `sidebar`: the panel as a pane that follows its client (see below).
- `ui`: fzf, notify-send, swaymsg. `cli`: the subcommands, wiring the rest.
- `parallel`: one function over a list, several items at once, in order.
- `selftest`: lets a test binary stand in for tmux-agent.
- `conformance`: one suite, two drivers: the Go code, and dotfiles' bash
  scripts (characterization). `contract`: the launcher in a real pane with
  a stub agent: exit codes, signals, Ctrl-C, Ctrl-Z, one-shot, resume,
  nested agents, revive, agents gone without a word.

Rules:

- `tmux-agent hook <agent>` prints nothing on stdout (Claude Code adds hook
  stdout to the model's context), but what it means to tell the agent
  (`Env.Reply`: a move's held prompts, the adapter's `Teller` lines) or,
  with nothing to tell, the adapter's `EmptyReplyer` text (agy's `{}`: agy
  reads every hook's stdout as JSON), recovers panics and exits 0 (exit 2 from
  PreToolUse blocks the tool call), and has a timeout on its lock and on
  every tmux call. `tmux-agent statusline <agent>` runs the same way:
  Claude Code shows a status line command's stdout, and keeps an empty row
  under its input box for one that prints nothing.
- tmux-init sets hooks only at a fixed index: `[10]` tmux-agent, `[20]`
  tmux-revive. Never `set-hook -u` without an index: it clears the whole
  array.
- A pane's live record is in pane options (`@agent*`, and `@revive_cmd` for
  tmux-revive); a window name an agent's run gave is `@agent_title`.
- `@revive_cmd` is `tmux-agent revive <agent> <session id>`, for a UUID
  session id only. A one-shot run sets none, also one the launcher did not
  start (the arguments of the hook's nearest agent process). revive marks
  the restored window name as the agent's title, so it goes when the run
  ends however it ends (the launcher releases it too); a session whose
  transcript is gone starts nothing, and gives the window its automatic
  name back. A run that resumes a session sets the command at its launch,
  and, when the session's record names a transcript, the session, the
  transcript, the model and the context share: agy sends no hook before
  its first prompt, and a pane with no command is saved as a plain shell.
- A flag's time is `@attention_at` in seconds (conformance reads it) and
  `@attention_at_ms`. A turn end that only a time tells (the interrupt
  line, the agent's idle status file) counts when it is after the flag in
  ms: an end in the flag's second, before it, is the previous turn's.
- `seen`, `status` and `sweep` end the session of a pane whose agent is
  gone without a word (killed, crashed, outside the launcher): no agent
  process left below the pane's shell (a stopped one counts). The resume
  command, the `@agent*` options and the agent's title go. A pane whose
  launcher runs, or whose run was killed (the record's end), keeps them.
  The other way round, a pane named after an agent's command, with no
  `@agent` and no launcher, becomes the agent's as a launcher's pane does
  (`@agent`, the folder its process runs in, the git label): agy sends its
  first hook only at the first prompt.
- A client has focus when `#{client_flags}` contains `focused`; tmux 3.8 has
  no `client_focused`.
- The launcher re-execs itself with the agent's name as argv[0]: tmux names
  a pane after the argv[0] of the terminal's foreground process group
  leader. It catches Ctrl-C and Ctrl-\, passes SIGTERM and SIGHUP on, stops
  itself when the agent stops itself (Ctrl-Z in a TUI), and dies from the
  agent's signal.
- A hook counts for a run only when its nearest agent process is the run's
  own and the run is above it (a Stop hook's timeout kills its process
  group: a `claude -p` it ran sends its last hooks from under init); a
  launcher started inside an agent runs the agent in its place. A hook's
  agent processes are only those up to its pane's first process, the
  child of the server in `$TMUX`: a hook sent from outside every pane (a
  test's, under the `claude -p` of a review) has none, and is neither
  nested nor one-shot.
- A turn that ends while the agent's other Stop hooks run (workbench's
  review runs `claude -p` in one) stays working, held (`@agent_held`
  `hook`): Claude Code ends the turn after its last Stop hook, and one can
  take the turn on, which sends no hook. The watcher ends it when Claude
  Code's status file goes idle, or its transcript says that it awaits
  subagents. Hooks of one event start within a second.
- A turn that ends while the agent awaits background work it started
  (`Event.Awaits`: Claude Code's running shells in Stop's
  `background_tasks`, not a Monitor; agy's Stop `fullyIdle: false`, which
  its daemon tasks leave true, unless the transcript's running tasks are
  only recurring schedules, which never end; without it the transcript's
  running tasks) shows the user its own end: done, or needs-you with
  its asks, notified as any turn's end. A background job is no state:
  it runs beside any of them. The panel's row says `⧗ N job(s)` on its
  second line (label source `jobs`, token `jobs`, Yellow), counting all
  active jobs of the pane: native shells, monitors, timers and recurring
  crons (`@agent_jobs`), plus tmux-agent-owned jobs (`tmux-agent job
  run`/`watch`, stored in `$XDG_STATE_HOME/tmux-agent/jobs/<id>.json` and
  transferable between running agents with `tmux-agent job give`, surviving
  `@agent_handoff move` because they target the pane). `tmux-agent jobs
  [--json] [TARGET]` lists all of them in one view. Inside tmux-agent the
  turn stays held (`@agent_held` `tasks`) only for finite native awaited
  jobs (`Event.Awaits`) and running subagents: its flag carries `@attention_goes_on`
  (`Flag.GoesOn`), so a `send --wait` goes on waiting and a window marked
  to close stays open, until a flag without it, a cancel or the session's
  end (`Core.Clear`); the user's look (`Seen`) clears the flag but keeps
  the mark. The work's end wakes the agent, and the next turn end that
  awaits none ends the hold. A cancel, a prompt and the session's end drop
  the hold; the watcher's idle look leaves it. A dev server started as a
  background shell holds it until it exits. `send` and held prompts type
  in as at an idle agent while no `send --wait` waits on the turn (its
  channel stays the first caller's; moves wait for native background jobs,
  while both warm pings and compactions go in), and
  the prompt that wakes the turn (Claude Code's `<task-notification>`,
  agy's last prompt again) is no receipt.
- A watcher keeps a pane live from what no hook tells, while
  its agent runs: a turn cut short, a subagent stopped, the context share,
  a new name to type in, the branch, the nested runs, a new empty chat
  (`EmptyChatReader`, agy's `/new`: the session's options, flag, age and
  record end; `@agent`, the folder and the git label stay; agy draws it
  after the write that wakes the watcher, so a file change brings a few
  more looks). It waits on inotify (the
  transcript, or its folder until Claude Code writes it at the first
  prompt; the adapter's `WatchedFiles`; the git folder's HEAD), pidfds
  (the runs, and the agent when it watches one the launcher did not
  start) and a datagram socket the hooks wake it on; it has no steady
  poll loop, only short timers for what only the screen shows, and
  gathers a burst into one look after 100 ms. Stop and SessionStart
  `compact` fire before Claude Code writes what they mean, so only a
  watcher sees it. One per pane (a lock beside the socket): the launcher
  runs it beside its agent; a hook that finds none, and `tmux-init` for
  agents started before, spawn `tmux-agent watch`, which ends the session
  when its agent exits. Seen, status and sweep stay the fallback.
- A turn cut short (No or Esc at a permission prompt) sends no hook. The
  watcher, seen, status, sweep, list, jump and the picker read the
  transcript's last message: Claude Code's interrupt line, written at or
  after the flag, clears the flag. Esc before the first token writes no
  line: the watcher follows the file Claude Code keeps for its process
  (`sessions/<pid>.json`), whose `idle` (or `shell`: idle while a
  background shell runs) at or after the flag ends a working turn,
  unless the turn is held or subagents run.
- Subagents run beside their agent, in its session and pane; Claude Code
  2.1.322 runs every one in the background. A turn that ends while one
  runs (Stop's `background_tasks`) ends as one that awaits background work
  does (`@agent_held` `tasks`, above): done or its asks, and `send` types
  in; a move, a ping and a compaction wait. The subagent's report, or its
  stop by the user, starts the next turn. Claude Code's status file stays
  `busy` meanwhile: the transcript's `turn_duration` row, written once the
  Stop hooks ran, tells that it idles (`SubagentWaiter`). A needs-you waits
  on one agent, the main one or a subagent (`@agent_wait_by`, the hooks'
  `agent_id`); only that agent's events end it, and after the main one's
  turn end they give that end back.
- Subagents (F6): the pane lists the running ones in `@agent_subagents`
  (SubagentStart adds, SubagentStop removes; a subagent the user stops
  sends no SubagentStop: the watcher sees its meta file say so, and each
  Stop sets the list); the panel shows the count
  after the name (`⑂2`), in the working colour. A SubagentStop with an
  empty type is a hidden helper: ignored. A subagent's record keeps its
  prompt and result text (Claude Code deletes old transcripts) and its
  tokens. The hook never reads Claude Code's subagent files (one ran to
  2 GB): it spawns `subagents fill`, which waits for the meta file to say
  finished or stopped, then reads the history; `tmux-init` spawns
  `subagents scan`, the pass over every session's files. A subagent runs
  on across a `/clear` (SessionEnd and SessionStart `clear` keep the
  list), its later hooks under the new session: its record stays in the
  session that started it, and its files, split at the `/clear` between
  the two sessions' folders, are read as one from the first (oldest
  write); the later part's session keeps no record of it. A complete record
  is read again when its history grew (a subagent goes on after its end at
  a message from its agent), and once by a newer reader (see token
  analytics). A subagent's own events never move the git label.
- Nested runs: agents an agent starts outside its subagents (a script of
  `claude -p` runs in a background shell) send hooks tmux-agent drops, so
  the process tree tells: the agent processes below the pane's agent with
  no agent between, by name, in `@agent_nested`; the panel shows each
  kind's mark and count after ⑂ (`✳6`). A turn that ends while they run
  stays working, held (`@agent_held`), unless the user cut it short; the agent's next turn drops the
  hold, and the watcher ends the held turn when the last run ends.
- `send` and `read`: one agent drives another as the user would; `send`
  is the one way to reach an agent (it replaced `prompt`). The user's
  tools run it too (a hotkey, a speech daemon): a caller with no agent
  process above it in its pane (outside tmux: above it at all), and
  outside the box of an agent tmux-agent keeps a record of
  (`Env.ByAgent`, as `schedule add` tells its setter), is the user. A
  child a tool call left behind in its agent's box stays that agent's.
  A send of the user's names no sender: its event lines have no `from`
  and `by` `send-user`, so analytics, which counts a send as
  cross-agent work, leaves it out.
  `send` finds the agent by pane, window name in any session, or
  SESSION:WINDOW (two panes match: exit 2; a window in two sessions is
  one), refuses the caller's own pane. With `--start` a window name no
  agent has starts the caller's own agent under it (`start --no-owner`,
  in the folder of the agent process in the caller's pane, or `--repo`),
  then sends; a window of that name without an agent is exit 4. Under the
  lock it refuses a pane
  where no agent process runs, gone or stopped, though the session stays
  for a resume (exit 4: the shell would run the text). One that works,
  waits on the user (the agent's own state, `@agent_state`, is
  needs-you, and not for a turn's asks) or moves holds the text as a
  draft does, below, without a flag: a needs-you shows only while the
  user's draft or keys are in the way. Else it sees a done flag and flags
  the pane working as the agent's prompt hook does, so a second prompt
  before that hook sees it working. A needs-you that leaves the agent idle
  (a turn's asks, an orphan's notice) waits in `@attention_after_turn` and
  comes back at that turn's end, after the end's own flag; a wait that
  sees it gets the answer, as at a done. A turn's asks come back only
  after a turn cut short: a turn that ends with an answer shows its own
  asks or none, as the agent no longer stands by the old ones. An idle agent whose input box
  holds a draft (`DraftReader`; the faint placeholder is none; a prompt
  the user queued during agy's turn counts, as agy sends text typed in
  after one with it), or whose pane had a client's key in the last 2 s,
  or whose screen shows no box the adapter reads (a dialog: `prompt from
  <window> waits for the input box`, `the user` for the user's send, flagged only when the watcher's
  look 0.5 s later still reads none: a start or a redraw shows none for
  a moment), gets nothing typed: the prompt
  is held (`agent/promptheld.go`: a file per pane in the runtime folder,
  the count in `@agent_prompt_held`), the pane flagged needs-you `prompt
  from <window> waits behind your draft` (a notice it replaces comes back
  after the held prompt's turn), and send exits 0, or with `--wait`
  waits on. The pane's watcher types the oldest held prompt with the
  rename's readiness (`readyFor`), claimed as send claims, at a turn's
  end, a `pane-focus-out`, and while one is held 5 s after the hold, then
  every 10 s; a held prompt's own flag never comes back after its turn.
  One held longer than `@agent_prompt_hold` (1h) is dropped and logged,
  all at the end of the agent's run. A `--wait` that ends while its
  prompt is held exits 1 (or 130) and leaves it held, its answer for
  `read`; a dropped one exits 6. An adapter with no `DraftReader` holds
  nothing: the prompt is typed as before, and a draft joins it (exit 6
  below). Claude Code 2.1.334 shows no `-- NORMAL --` in vim mode, and
  pastes a prompt there too. `tmux-agent/scripts/check-prompt-held.sh`
  (after `make build`) runs a hold on the real Claude Code (Haiku, about
  60 s, with the user's settings): run it after a Claude Code update.
  Text the adapter's input box takes as a
  command (`InputCommander`: `/`, `!`) needs `--raw`. Then it takes the
  pane out of copy mode or any mode (a mode takes the keys), pastes the
  text (`load-buffer` from stdin, `paste-buffer -p`: a newline does not
  send it) and presses Enter. Delivery has a receipt: the hook of a
  prompt the agent took (an event with `Submitted`) writes
  `@agent_prompt_got`, its time in ms and the text's `PromptKey` (a hash
  without white space). Send waits 10 s for a receipt newer than its
  claim: none gives the claim back (the flag goes, as at an Esc), also
  when `--timeout` or a signal ends the wait first (exit 1 or 130), one of
  other text means a draft in the input box joined it; both exit 6, set
  the pane's `prompt` label (it shows in the panel for an hour, until a
  prompt is taken) and log. The receipt's time is the turn's start: the
  answer is at or after it, so an earlier turn's late answer is not.
  SIGINT, SIGTERM and SIGHUP take the channel off the pane (exit 130).
  `--wait` keeps a `wait-for`
  channel in the pane's `@attention_wait`; the core signals and unsets it
  at the flag's next change to anything but working (`Set`, `Clear`,
  `Sweep`), so a held turn or running subagents keep it waiting, and a
  question to the user ends it with exit 3. A closed pane or an ended
  session signals nothing: the wait looks every 2 s (exit 5). The answer
  is the adapter's (`Answerer`): for Claude Code the text of the last
  message that stops for anything but a tool call, at or after the
  receipt, looked for up to 5 s (exit 5 without one). The receipt and the
  wait hold only for a hook handled by a tmux-agent that knows
  `@agent_prompt_got` and `@attention_wait`: a demo of a
  dev build sets the agent's PATH in the window's command, as the default
  shell rebuilds it from /etc/profile.
- Names: an agent's name in its own channel (`Peer`, Claude Code's
  session name) is its window's name, so the user and the agents call it
  one thing. The launcher starts an interactive agent of an adapter that
  names (`Namer`) under the name its arguments give, else its window's,
  else, in a window tmux names, `<repo>-<agent>` (the git label's `repo`;
  outside git the folder's name), which the window takes as a name the run
  gave (released at the run's end). A name another window or another
  agent has gets `-2`, `-3`; the window takes the number too, except for a
  second agent split into an agent's window: the agent that took the
  window's name holds it (`@agent_holds`), whatever the pane order. The
  window-renamed hook (`renamed`, only for a window tmux does not name,
  and not for an empty name) puts the window's new name on each agent pane
  (`@agent_name`), the holder first; the pane's watcher types the
  adapter's rename (`/rename NAME`) once `Ready` says the agent idles (its
  status file: idle, or no status before the first turn) at an empty
  input box (read from the screen: a draft, vim's normal mode, a dialog
  wait), and no client that shows the pane had a key in the last 1 to 2 s
  (tmux keeps `client_activity` in whole seconds; a look that waits on
  that alone looks again in 1 s). A rename a draft held is tried again when the user
  leaves the pane (`pane-focus-out`, needs `focus-events`) or at the
  watcher's next look. `@agent_name_given` is the name typed last. No
  Claude Code command renames a running session from outside it. A name
  goes to `rename-window` after `--`, its `#` as `##`. `start --name N`
  exits 3 also when an agent runs under `N`.
- `send` is the one channel between agents. The hook of a prompt an
  agent sent (its `PromptKey` in `@agent_prompt_sent`) tells the agent
  `this prompt came from agent <window>` (`@agent_prompt_from`, the
  caller's window); a prompt the user types or sends gets no such line,
  whatever its text, and gets the lines on the names it uses (below).
  An agent's own channel between its sessions (Claude Code's
  `SendMessage`, `Peer`) is refused to an agent in another pane: the
  hook of the tool call (`Event.PeerTo`) denies it, naming `tmux-agent
  send <window>`; a message to any other address (a subagent, a
  teammate) goes through. For Claude Code a session's addresses are its
  `name` (a `NAME [ref]` counts as `NAME`) and `uds:` with its socket,
  both in the file it keeps for the agent process (`sessions/<pid>.json`),
  of the pane's session only. `list --json` gives no such address.
- What an agent knows of its commands (`ContextMax` bounds it: past
  that the agent is told nothing): each session's start, a resume,
  a `/clear` and a compaction tell it, as context, the usage of the
  commands an agent runs (`cli/tools.go`: `agentCommands`), cut from
  `--help`'s own text, and after them the adapter's line on how its agent
  runs them (`ToolNoter`; agy's: outside its sandbox, which shows tmux's
  socket folder unsafe). A test fails for a command `--help` lists that is
  neither there nor in its list of the user's, tmux's and the hooks'.
- The live agents (`agent/roster.go`): an agent's hook tells it the
  other agents' window names (and the git label's `repo`) beside its
  prompt or after its tool call (`Teller`), whenever the list differs from
  the one its session got last (`@agent_roster`, its `PromptKey`); a
  session start and a compaction clear it. The list marks the agents it
  started (`started by you`, their `@agent_owner` is its pane) and its own
  owner (`your owner`): no state or age, which would change the list each
  minute. A list past the agent's hook limit (`ContextMax`) is shortened
  (marked peers first) with a count of the rest, and idle lines that do
  not fit wait for the next hook. An agent it started that has not worked for 10 min (no flag,
  done, or waiting on the user; from its last flag, else its run's start)
  gets a line of its own, once each time it stops working
  (`@agent_nudged`). An idle agent gets these with its
  next prompt: nothing wakes it. A hook that told the agent something
  already (a handoff's held prompts, whose text must arrive whole) tells
  it at the next event. A prompt of the user's, not one `send` typed,
  that uses a word as a name (after `ask`, `tell`, `reach`, `ping`,
  `message`, `agent`, or before `agent`) that no live agent has, gets a
  line: near a live name (one letter, two past 5), ask the user; after
  `agent` (not "X agent Y"), `send --start` starts it. The `tmux-peers`
  skill (workshop) follows these lines.
- `start` and `close` (step 5) are the contract for tools such as
  workbench, which then call no tmux for agent windows; their JSON has
  `version` (`contractVersion`), as `list --json`'s does: `{"version",
  "panes"}`, each row with `visible` (on screen in a focused client, as
  `Core.Visible` tells), and an agent's with `agent_state`
  (`@agent_state`) and `asks` (`@agent_asks`): send holds a prompt when
  both states are needs-you and `asks` is empty (a permission prompt, a
  dialog). `start` opens a window that runs
  `tmux-agent run --then-shell SHELL` as its first process, so tmux names
  the pane after the agent; the launcher becomes a login shell once the
  run is over (and leaves `TMUX_AGENT_START` out of it), unless a hangup
  ended the run: the window closed, and the profile must not run. It waits on a
  tmux `wait-for`
  channel it names in the window's environment (`TMUX_AGENT_START`). The
  launcher keeps it in `@agent_starting` before the agent starts, and
  leaves it out of the agent's environment; the hook of the session's
  start signals it, the launcher itself for an agent with no hooks, and
  the run's end or a missing program too, so start never waits out its
  timeout for an agent that is gone. A name in use is exit 3. `--repo
  NAME` opens the window in the git repository `<root>/<group>/NAME`,
  `<root>` the tmux option `@agent_repo_root` (dotfiles sets it); none,
  two, or no root is exit 4. The
  window's PATH is the caller's (tmux takes it from a client with no
  session); its other variables come from tmux's environment. `close`
  matches window names in every session and closes the caller's own
  window last, through the panel's kill. Agents run workbench, not the
  user: tmux-agent has no keys, menus or palette for workbench commands.
- An agent that closes its own window (`close`, `task end --close` from a
  tool call: a process below an agent process of the caller's pane) keeps
  its turn: closing it at once killed the agent mid-turn, and the
  worktree's Stop hook goes with a merge, so workbench cannot wait. The
  pane gets `@attention_closing` (the ask's time in ms) and the JSON
  `"closing": "turn-end"`. The core closes the window at the turn's real
  end, the flag's change to done or a busy flag cleared (a cut-short
  turn, the session's end), as `send --wait` ends there: a turn held by
  Stop hooks, tasks or runs goes on. A turn that ends asking the user
  (needs-you with `@agent_asks`) stays open until the user leaves the
  pane (`pane-focus-out`); a needs-you within the turn has no asks. Also
  the launcher's end, the sweep of an agent gone without a word, and a
  sweep `attention.CloseDeadline` (10 min) after the ask or the start of
  a later turn (an answer to the asks), unless the pane waits on the
  user, close it. The close runs in a process of its own
  (`closing PANE`, spawned): the caller can be in the window; a hook's
  waits for the hook to exit, and the launcher closes it last. A pane
  that works again with a mark short of the deadline started a turn
  meanwhile (a turn's start, a wake from a held turn too, moves the mark):
  closing leaves it to that turn's end. While
  marked, `send` refuses the pane (exit 4), the roster leaves it out,
  and the watcher types nothing in (`whyClosing`).
- Owners: `start` from a pane where an agent process (or the launcher
  of `@agent_run`) runs makes that
  pane the new agent's owner (`@agent_owner`, and `@agent_owner_name`,
  its window's name, for when the pane is gone: the window-renamed hook
  and each sweep keep it current while the owner's agent runs, as its
  launcher's end gives the window an automatic name back); `--no-owner`
  starts an agent with none, one the user and other agents reach by name
  that outlives its starter; `adopt TARGET` (as
  `send` names it) moves an agent to the caller's pane, refusing a
  loop of owners. When no agent process is left below the owner's pane,
  or the pane is gone, the owned agent gets a needs-you flag
  `orphaned: <owner> ended` (a notification) and its owner goes. A
  busy agent (working, or waiting on the user) keeps its own flags and
  notifications: the core sets the orphan flag (`@attention_after_turn`)
  when its turn ends, done or cleared, after that end's own flag, so a
  `send --wait` gets its answer; the agent's end first (its session
  end, the launcher's end, the sweep's) and a new run drop it. While another
  notice waits there (a turn's asks), the pane stays owned: the turn end
  that drops the notice, or a later sweep, sets the orphan flag. Adopt takes the
  orphan flag back, or the one that waits, and leaves another notice. The launcher's end looks at once, also when its
  pane is gone (a closed window runs no hook that sweeps), and so does a
  watcher's end, for an agent outside the launcher; both also drop their
  own pane's owner (a SessionEnd does not: `/clear` sends one); seen, status, sweep
  and list look too. The sweep leaves an owned pane where no agent runs
  alone (its agent may not have started yet); the pane's launcher's end,
  or the sweep's end of a session gone without a word, drops its owner,
  and `list` names an owner only on an agent's row. The session's record
  keeps its owner's session (start, adopt; an orphan keeps it, as at a
  shutdown the owner's run can end first): its
  resume after a restart holds it in `@agent_owner_session` until a pane
  runs that session, whichever resumes first, and is owned by that pane.
- Tasks (T1): `start --task ID --source S [--title T]` binds the new
  window's pane (`@agent_task` source/id, `@agent_task_title`) to an open
  task, `$XDG_STATE_HOME/tmux-agent/tasks/<source>/<id>.json`, opened if
  new; a window NAME open already joins it, and start still exits 3.
  `task end` deletes it and unbinds its panes, or with `--close` closes
  their windows, the caller's own last; an unknown task exits 4 and
  closes nothing (the tool closes by name). A session that starts in a
  bound pane notes the task in its record; its resume after a restart
  binds the new pane again while the task is open. No history.
- Roles: `@agent_role` is the agent type the pane's agent runs as, read
  from its arguments by the adapter (`Roler`): by the launcher, by the
  hook at a session start, and at a turn end for an agent started before.
  `@agent_nested_roles` lists the nested runs that have one, as
  role@start (unix). The git label carries the token `repo`: the main
  checkout's name, for a worktree too.
- Schedules (`agent/schedule.go`, `cli/schedule.go`, `cli/clock.go`): a
  prompt at a set time, once or again and again (`--every`), for a
  conversation (`--to`) or for a new agent (`--start`), one record each in
  `$XDG_STATE_HOME/tmux-agent/schedules/<id>.json`. No agent's own
  scheduling is used: its timers end with its process. For a conversation
  the record names the agent and its session, never a window: it follows the
  session through a move, its undo, a `/clear` and agy's `/new`
  (`followSchedules`), but not through a `/resume` of another conversation:
  a prompt held in that pane goes back (`scheduleHere`), and the next
  look gives it to its own conversation. An empty chat after a `/clear`
  cannot be resumed, so the record keeps the session before it (`before`).
  For a new agent it has no session but a folder; the
  pane that the look opens gets the schedule's id (`@agent_schedule`)
  before its agent is ready, so a look that dies meanwhile leaves the pane
  to the next one, and agy, which has no session before its first prompt,
  is found too. A systemd user timer, whose units tmux-agent writes to the
  runtime folder and runs only while a schedule is open, has the tmux server
  that armed it last run `schedule look` each minute; so with no server
  nothing happens, and what came due meanwhile goes in after the next start.
  A look claims the pane as `send` does and types, or holds the prompt
  without `@agent_prompt_hold`'s end. The record goes only when the agent's
  prompt hook sees the prompt's mark, so a look that dies loses nothing;
  after 3 prompts that did not arrive, or a session or folder that is gone,
  it stays as failed, with a notification. A look opens no window in the
  server's first 2 min (`@agent_schedule_grace`): tmux-revive may still
  bring the session back. The prompt's first line says who set it and that
  it approves nothing, in the text itself: an agent must not give itself a
  yes for later. An agent that ends while its conversation has a schedule
  tells the user (`notifySchedules`, from the launcher's end and the sweep);
  the schedule stays, at the user's word. One that repeats keeps its record, whose due time moves to
  the next one ahead when the prompt is taken (`NextRun`, counted from the
  first time): missed times give one prompt, and a `--start` one goes on
  with the agent it started while that runs. 3 prompts that did not arrive
  skip to the next time, with a notification.
- Boxes: the launcher moves itself into a systemd scope of its own,
  `agents.slice/agent-<its pid>.scope` (`internal/agentbox`, through
  systemd's D-Bus `StartTransientUnit`, which can move a running process),
  before the agent starts, so the agent and every process it starts are in
  it, in any repository; `@agent_box` names it, `Session.Box` and
  `$XDG_STATE_HOME/tmux-agent/boxes/<box>.json` keep its tie to the session
  and window after exit (pruned once the scope is gone), and `list --json`
  gives it as `box`. No user systemd, or no answer within 2 s: the agent
  runs as before, with no box. The login shell after the run (start's) is
  the user's: the launcher first moves to a scope of its own,
  `tmux-shell-<pid>.scope`, in the slice it came from (tmux's pane scope
  ended when it left). jobgate caps the boxes for a measurement.
  `tmux-agent procs [--json]` lists non-agent processes in live and detached
  boxes (excluding the launcher, `tmux-agent` helpers and their children,
  and zombies). While the agent process runs, its own tree (tool calls,
  background shells) never counts, and a process that left it counts once
  it is 60 s old; with no agent process (a detached box, the launcher's
  end) every process counts at once. `procs --all` drops both rules, for a
  caller that stops what a box holds (workbench at a merge): it leaves out
  only the agent process itself. `tmux-agent box kill` stops a
  box (`SIGTERM`, brief grace, `cgroup.kill`); `tmux-agent box give` moves
  non-agent processes into another live agent's box via direct
  `cgroup.procs` writes (systemd's user manager rejects
  `AttachProcessesToUnit` on non-delegated scopes) and tells that agent what
  it now owns. When a session ends with non-agent processes still in its
  box, the launcher (or sweep) sends a non-blocking desktop notification
  naming the window and commands and logs `box.leftover` without killing
  them. `tmux-agent/scripts/check-box.sh` (after `make build`) checks it on
  the real machine.
- A one-shot run (`claude -p`) is flagged working at launch and done or
  failed at exit by the launcher; its own hooks only name the session.
- `popup` waits until the user closes the popup, with no timeout; `pick`
  gives the tmux calls after the choice their own deadline. The 30 s
  command deadline leaves out the time the user takes.
- The panel (`prefix f` runs `popup`, which opens or closes it): a tmux
  pane at the left edge, full height, 40 columns, one per client (pane
  option `@sidebar_client`), that moves with join-pane into every window
  the client goes to. A window holds one panel: the clients of a session
  show one window, so a panel that would join a window that holds another
  closes, and a client's key opens none there. Each window keeps its main area's layout (its panes
  without the panel) in `@sidebar_main`; the panel's arrival, departure
  and every resize lay the whole window out again from it, in one command
  list with the move and the switch, so tmux draws once. tmux 3.8's
  `select-layout` takes JSON, places panes by their `"I"` id, refuses two
  panes with one `"i"`, and does not scale: `internal/layout` scales. The
  hooks (follow, keep, reload) run only while `@sidebar_open` is set.
  Keep's hooks start a process only when the window's panes are not as
  `@sidebar_mark` says (`KeepNeeded`): a move changes layouts several times.
  A step (prefix n) tells the panel the row to open as soon as the client is
  there, before the sidebar notes where it left things.
  The wheel over the status line is tmux-init's binding
  (`sidebar.WheelBinding`), unless the user has one of their own: with the
  panel open the first tick switches at once, tmux only counts those that
  follow within 25 ms, and at the end the client goes to the window they add
  up to (`sidebar wheel`, started at the second tick). The counts are hidden
  variables of tmux's environment: setting an option redraws every client.
  Keep puts the panel back after a split, a resize, a preset or a swap;
  not while zoomed, nor in a window that looks as it left it
  (`@sidebar_mark`). The README's `|` and `-`, with the focus in the
  panel, split the main pane that had the focus last (`@sidebar_last`,
  which the after-select-pane hook records without a process) in its
  folder, through `run-shell -C` with no process: tmux draws once. A split
  of the panel some other way (the mouse, tmux's own keys) splits the
  panel: keep moves the new pane to that main pane, split the same way at
  half its size, and starts a default shell again in that pane's folder
  only if the folder differs and the pane is under 2 s old or at an idle
  prompt with no child processes; the panel's split shows for a moment. A panel left alone in its window moves
  elsewhere with its client; kill and kill-session move it out first. The panel is no
  row and carries `@revive_skip`. Its window shows no label lines (tmux
  sets `pane-border-status` per window): the panel stays the window's full
  height, so a move gives fzf no resize. The lines go off before the join,
  in the move's command list (after it, the terminal gets a row less
  first), and the window it leaves gets back the lines `borders` gives it
  (`attention.LabelLines`, one tmux command).
  `join-pane` without `-d` also makes the window its session's current
  one: a follow joins with `-d` and gives the panel its focus back with
  `select-pane`, or a switch just after the one it read is undone.
  `display-message -c CLIENT` does not read that client's pane (it takes
  the newest session's): read it through `list-clients`. Two views, Tab
  switches: the tree (opens first) lists each session's agent windows,
  then its other windows one dim row each, which the cursor and the
  client go to as to any row. By state lists only agents under Needs you, Working,
  Done (✗ included) and Idle. Both are one table: flag, the agent's mark
  (its adapter's `Mark`), name, role or model, context share, age; no reasons
  (notifications keep them), no index, no session column. A row with no
  role has its model's short name there, in the colour of its effort
  (five levels: each adapter's `ModelParts` puts its
  efforts on that scale; another effort is dim); a name too long for its
  column is cut with `…` in place so the columns stay on line one. A task's windows are one bold row, its title, standing for
  the pane that waits for the user, else the one that works; a role run
  below that pane's agent (a review in a hook) shows instead, with `–` for
  its share. Agents group by the git label's `repo` under rule lines
  (labels) when there are two or more repositories; tasks first in each;
  the session's plain windows then go under a rule line with no name.
  An owned agent's row comes right after its owner's rows in the same
  session (whatever its repository), `└` before its mark, two columns
  further in for each level; the by-state view puts `← <owner>` first on
  its second line, a task's row too.
  An idle agent's age counts
  from `@attention_idle_at`, the time its last flag was set. A split
  window lists its panes only when two or more run an agent or have a
  flag; with one, the window's row goes to that pane. An agent row's second
  line is always shown (including for a clean `main`/`master` branch, and the
  shortened folder outside git) so rows keep a fixed height: stable left
  (`← <owner>` first in by-state view, then git branch or folder, then other
  labels joined by ` · `, cut with `…` to fit) and live right-aligned (`♨`
  with age or `cold · WHY`, then `⧗N` for active jobs, then `▣N` for box
  processes, never cut or moved). Dim, but a branch/folder, a move's labels,
  live indicators and a session's line have colours of their own
  (`Core.colours`). The row under the cursor is open with lines one and two
  unchanged, and below them only what lines one and two do not show: full
  left-side labels wrapped when line two cut them, full model and effort ·
  tokens in context (`opus 5.5 high · 610k in context`), the full name when
  line one cut it, one line per active job (`⧗ command, age`), and at most
  three box process lines (`▣ command, age, folder`) followed by `+N more`. fzf
  shows a row only as it read it, so each move of the user's reads the
  rows again: the focus event's reload opens the row by its key (fzf's
  field 10: a pane's or window's id, which the panel's join
  does not renumber as it does a target's pane index; in a window that
  is in two sessions, grouped or linked, after the session's id, as each
  session has a row for it). With no row under
  the cursor fzf runs no command that names a field, so every other
  reload opens the row the last rows had open (`.place`), or the row a
  move or place asked open (`.open`, written before its reload starts)
  when that is another: fzf kills a running reload for a new one, so a
  move's reload can end unread. Place, when it moves the cursor, reads
  them again; one that a process outside fzf sent does not while `.open`
  names that row, whose reload it would stop. A change of the query
  puts the cursor on the first row once: the change sets fzf's input
  label (shown nowhere), and the result event of the first rows read
  for that query (each row's last field) clears it, unless the user
  moved meanwhile. fzf's own result for the rows it shows comes first,
  with the new query; every later reload places as without a search,
  or the client, moved some other way or by the panel, went back to
  the first row. fzf only
  displays: `pick-rows --fzf` builds the rows (NUL-separated, a row can
  have lines) and filters by session and window name, so a session's
  name keeps all its windows; rows have the width fzf had when it read
  them, so a resize that changes it reads them again (a panel alone in its
  window, which a closed window leaves for a moment, is as wide as the
  window). A move's and place's reload (`--open`) prints the rows of the last
  read (`.place`) with its own row open, as tmux is busy with the switch
  then; the place at its result has them read again, so a change whose
  reload it stopped shows too. `pick` gives fzf's processes the server's
  folders (`TMUX_AGENT_VARS_OF`), which every other run asks tmux for; `pick-key` gives Tab's actions.
  After a reload, fzf's result event, and the follow hook for a client
  moved some other way (`Follow` names those clients: a go's switch runs
  the hook too), run `pick-key place`: the cursor goes to the
  client's window, read at that moment, in the rows `pick-rows` noted.
  A window read inside the reload's `pick-rows` could be from before a
  move's switch, and put the cursor back on the old row. So the arrows
  start the go in their own binding, right after the
  move: fzf fires focus only when it draws, and a reload's result can
  come first. Each row carries the moves of up and down past the labels
  next to it, and the key of the row each lands on: one shell per key,
  and fzf never draws the cursor on a label. The key writes the row's
  key to the panel's `.want` file and starts `sidebar go CLIENT` in the
  background unless one runs (the `.going` folder): one go at a time
  takes the client, under the panel lock, to the row in `.want` that
  is not in `.gone` (place notes the client's own row in both, as done) (a
  pane's row to its pane), again while it changes, notes each row it is done with (taken,
  or given up on an error) in `.gone`, which it removes before it takes
  the next (a key back to the last row is a move on its way), and looks
  once more after it removes `.going`. A go that held up fzf's next key left a queue of
  moves that ran on for seconds after a held key; a go per key starved
  a slow machine. A go compares the client's own window, not
  `@sidebar_went`: the client can have moved some other way. Place keeps
  the cursor on the `.want` row while it is not in `.gone` (not
  `.going`, which a go removes a moment before it takes the next row),
  or its window is the client's; else it goes to the client's window
  and writes that row to `.want` and `.gone`. It reads the client's
  window after both files: a go can end meanwhile. A row that a status-line
  wheel noted in `.want` since place read it stays (`panelCursor`). All but
  the keys, whose shell writes only `.want`, change the two files under
  `.want.lock`. Outside a panel each key
  goes itself, then writes its row to `.want` and `.gone`. No `--track` or `track-current`: fzf
  undoes a key pressed during a reload that tracks. The focus event
  starts the go for the user's other moves (a click, a page): a
  reload's or a place's move fires focus with `$FZF_ACTION` `rebind`,
  `reload` or `reload-sync` (`change-header` when a resize came between), an arrow's with `up` or `down`. A go to the
  window the panel went to or placed its cursor in last
  (`@sidebar_went`) does nothing.
  The wheel over a panel has no shell per tick: fzf takes hundreds of
  ticks one by one, and a hard spin's went on for seconds after it. A tick
  is a plain up or down (`newWheel`). The first one's focus event starts
  the go; then the focus event is unbound and fzf's list label (shown
  nowhere) holds the way of the turn and the row it went to. A look every
  60 ms goes to the cursor's row, stepping off a label, once no tick came
  for 50 ms, and clears the label. While the label is set, a reload's
  result and place leave the cursor alone. In a picker outside a panel a
  tick is as an arrow.
  A change of a flag, reason or label reloads the open panels
  (`Core.Changed`): the sender tells the panel's `pick` on its `.ask`
  socket, and `pick` tells fzf, one reload at a time (`cli/reload.go`), as
  fzf stops a reload under way for the next one: 8 agents that ended at
  once showed nothing until the last of 16 changes. `pick-rows` tells
  `pick` on its `.tick` socket that a read is over, and when the rows
  change next with no event (an age's next value, a label's end), at which
  second `pick` reloads. What fzf waits on (pick-rows, pick-key)
  sends no reload.
  The view is fzf's header label, which shows
  nowhere. Labels (session names, group titles) the cursor steps over.
  A session's name is marked ▾ for the client's session (read through
  `list-clients`: the panel pane's `session_name` is the session that used
  a grouped or linked window last), ▸ for the others; its repository rule
  lines are indented under it.
  The client and the panel follow the cursor (`sidebar go`); Enter stays
  and closes the panel, Esc goes back to where it opened, `/` shows the
  search, hidden at the start (letters type nothing); `/` or Esc hides it
  and clears the query, ctrl-x kills the
  window, pane or detached box and reloads, ctrl-g opens a live-agent picker
  to give a box's non-agent processes to another live agent, C-l gives focus
  to the pane on the right (vim-tmux-navigator sends C-l to fzf). Live agent
  rows with non-agent processes in their box show `▣N` right-aligned on line
  two and list up to three processes (`▣ command, age, folder`, then `+N
  more`) when open; boxes whose agent exited
  with processes left appear under a `detached` group after the sessions
  (Enter jumps to the source window if it still exists). Open schedules are
  a `scheduled` group before it: the agent (a new one with its folder), its
  time, how it repeats, what holds it, and the time left, which counts down
  by `.tick`;
  Enter goes to its agent's window, ctrl-x removes it.
- Labels (C1): what a source says about a pane, in the pane option
  `@labels` (a JSON list, one entry per source in the order they first
  reported). `tmux-agent report --source S --text T --token k=v --ttl D`
  sets one under the lock, `--clear` removes it; the core validates names
  (a-z, 0-9, `_`, `-`) and refuses control characters, and drops a label
  past its time. The panel shows each label's text (else its tokens'
  values), joined by ` · `; `list --json` gives them whole. The core knows
  no source.
- The git label (F4): every Claude hook carries the session's `cwd`, which
  follows the agent into a worktree (EnterWorktree, `claude -w`). At a
  session start, a turn end, or when the folder changes, the agent layer
  reads the branch and sets source `git`: `⎇ <branch>`, plus ` wt` in a
  linked worktree, `↑N` and `↓N` for the commits ahead of and behind its
  base (`git.Head`), and `*` for uncommitted changes (tokens `ahead`,
  `behind`, `dirty`). The `cwd` follows the agent's shell too: one outside git
  counts as the folder the agent process runs in (a `cd` to read a file),
  and the label clears only when that is outside git as well. It goes when
  the session ends (the hook, the launcher, the sweep).
- The context share (step 4): the pane option `@agent_context`, a percent
  the panel shows before the age: dim, in the failed colour from 80, the
  needs-you colour from 95; the tokens behind it, its numerator, in
  `@agent_context_tokens`, kept and cleared with it. Read by the watcher at each write of the
  transcript, by the hook at a session start, a compaction and the
  main agent's turn end, and by `statusline` when the window it tells
  changes; written only when it changes. The tokens of the transcript's last main-agent model
  call (input and cache; Claude Code's own `<synthetic>` lines skipped),
  or what a compaction left, over the limit read again each time: Claude
  Code's `CLAUDE_CODE_AUTO_COMPACT_WINDOW`, else its `autoCompactWindow`
  (managed, `$CLAUDE_PROJECT_DIR` local and shared, user settings, merged
  as Claude Code does: the first that sets it, `modelSettings.<model>`
  in any file before the top-level one; a watcher takes the agent
  process's folder for the project; `auto`, or none, is the catalog's
  `default_auto_compact_window`), capped by the model's window, less the 33k Claude Code keeps free (20k for the answer, a 13k
  buffer): its `% until auto-compact` counts to that point. The window
  is the one Claude Code gave its status line command for the pane's
  session: `tmux-agent statusline claude` as the `statusLine` command
  keeps `context_window.context_window_size` in the pane option
  `@agent_window`, with its session's id. Claude Code runs the command
  without waiting for its session-start hook, so a window can come before
  the pane holds its session: it counts once the pane does.
  Without one it is the model catalog's (`cache/model-catalog/*-cc.json`
  in Claude Code's folder): `runtime.max_input_tokens` of the last call's
  model, from the newest catalog that lists it; 1M for a model none lists.
  The catalog gives the most a model takes: Claude Code counts a model
  whose long window is an opt-in (`claude-opus-4-6` without `[1m]`) with
  200k, which only the status line tells. The share goes with the session;
  the window when the session ends for good (one told for another session,
  a `/clear`'s new one, stays), and at a launcher's start: the agent
  process that told it is gone. An agent started inside the pane's agent
  tells none.
- The model: the pane option `@agent_model`, the model of the
  transcript's last main-agent model call and that call's effort, as the
  adapter names them (`ModelTeller`; Claude Code's `claude-opus-5-5` at
  `perTurnEffort`, else `effort`, high is `opus 5.5 high`). Read and
  written where the share is, and gone with it; a `/model` or `/effort`
  shows after the next call. `tmux-init` fills it, and the tokens in
  context, for each agent pane that has none (one started before a release
  that keeps them) while an agent
  process runs below it, from its transcript, so an idle agent shows its
  last turn's.
- Token analytics (step 4b): `tokens` reads every transcript in the
  agent's files (not only the sessions tmux-agent ran) from where the
  session's tally stopped, then reports. Each model call counts once, by
  its message id: Claude Code writes one line per block of an answer, with
  the same usage, and a tool's result can come between them, so a tally
  keeps the last ids across reads. The kinds stay apart (cache reads are
  ~95% of all tokens); no prices. The hit rate is cache reads over all
  input, from each row's sums. A call's effort (Claude Code's
  `perTurnEffort`, else `effort`, since 2.1.296) is kept beside its model.
  A tally or complete subagent record that an older reader made
  (`UsageVersion`, an adapter's own `UsageVersioner`, `SubagentVersion`)
  is read again once while its files last; one whose files are gone stays,
  its effort unknown. A subagent
  counts at its start, from its record. Compactions and Claude Code's
  side calls are in no transcript. A report reads the subagents' files
  first: no hook tells of a `claude -p` run's.
  Most sessions are `claude -p` runs other sessions start. A run's
  parent is, first, what its hook read from the process tree: every hook
  notes its agent process (pid and start time) → session in
  `$XDG_RUNTIME_DIR/tmux-agent/agents/`, and a nested hook records the
  note of the agent above its own as `parent` in the run's tally
  (`agent/lineage.go`; `tokens scan` prunes notes of gone processes).
  Else, for history, the path: a run in a session's scratchpad (the
  adapter's `RunOwner`, or, for a path with no session id, the
  `scratchpads` a tally keeps from its transcript) counts for that
  session. A session's folder is
  where it started (its session record's, for a transcript that names
  none: agy's), a `.worktrees/` folder as its repo, a folder below
  one where an interactive session started as that one, never the home
  folder (`tally/attribute.go`). By session or path a parent's row is its
  own work; its runs are child rows (by title, by folder) and a total
  with them; `--flat` gives each session its own row.
  The read runs without the lock; the write, under it, drops a read when
  another pass moved the tally. `tmux-init` spawns `tokens scan`; one
  pass reads at a time (`tokens.lock`), and a report waits for it.
- What sessions cost (`tally/spend.go`): `tokens spenders` and `tokens
  idle` price the tallies when they report, at the adapter's list prices
  (`Pricer`); a tally holds no dollars. For that it keeps apart the cache
  writes that last an hour and the tokens of calls with a long context
  (`Tokens.Long`, its own price), each call's context by hour, and the idle
  returns, found as it reads (`agent/scan/usage.go`): a call's gap, and what it
  wrote again, need the call before. agy writes no cache: its idle return
  reads the context again as plain input, at the input price. A tally from before `store.UsageCalls`
  whose transcript is gone has no contexts (`?`) and counts its writes as an
  hour's.
- The dashboard (`tmux-agent dashboard`, for a popup): the numbers in
  `tally/dash*.go` (`--json` gives them all), the drawing in `dashboard`.
  It prices as `tokens spenders` does, per agent, and reads the usage log
  for each plan: an agent's set of limits, agy's per group (`LimitReader`
  names a model's group). It draws the tallies as they are at once, then
  reads what the transcripts gained (seconds: every subagent's files) in
  the background, and again each minute; the keys and clicks (the
  header's chips, through the terminal's SGR mouse) never wait for it. A plan's week projects from the pace since the
  window's start, once a reading is 12 h in. Each block ends with an Act
  line for each of its rules that fires; the thresholds are the constants
  in `dash_acts.go`. Block 5 counts each session's own spend (its runs are sessions of
  their own) by its main agent's p90 context in the period; block 8 counts
  a session with its runs, its share of its agent's spend. agy's cache
  lives for no time Google tells: its tally keeps each return after 5 min
  or more (`store.GapReturn`; not after a change of model or a
  compaction), and `--json`'s `cache_life` counts them by gap, and those
  that kept the cache: the user's returns with no ping between (`gaps`),
  those after pings, by the gap from the user's last call (`warmed`; one
  that found the cache cold is an idle return too), and the pings
  themselves (`pings`, each from the call before), whose tokens are spent
  as any call's. A read that ends between a ping's prompt and its call
  hands that on in its ids. Block 6–7 shows it per agent (`cache after
  idle`): a row per idle span (5–10m and 10–30m as one), kept over
  returns with no ping and after pings, a bar of the share kept and the
  rate from 10 returns, the counts and `few` under that, `–` for none;
  the pings in its head line.
- The resume popup (`resume --popup CLIENT`, `--json` for scripts): every
  agent's sessions of the last 7 days that can go on (`Env.PastSessions`),
  read from the agents' transcripts, so sessions tmux-agent never ran are
  there too. What each transcript told is kept for the next list
  (`agent/scan/pastread.go`: `resume.gob` in the runtime folder, as it holds
  prompts) and read again only when the file's size or time, or the
  program, is another: the first list after a restart takes 0.13 s for a
  week of them, the next ones 0.05 s. The adapter reads
  a transcript (`Recapper`); the event log and the session's record add
  what it does not tell: the window, agy's folder, a one-shot agy run
  (`one_shot`). A session's time is its last prompt or answer, not its
  file's, which a resume or a ping writes too. Enter runs the launcher in a
  new window, as `start` does, under the session's old window name; ctrl-o
  types the command of tmux-revive (`ReviveCommand`) into the pane the
  popup came from, at a shell prompt only (`internal/typein`, as a restore
  does, after a ctrl-c). The popup draws itself, as
  the dashboard does: in fzf a cursor that steps over the day lines needs
  all the panel's machinery for its labels.
- The logs for analytics (`store/log.go`), JSON lines that are never trimmed,
  hold what no transcript does: `usage.jsonl` (readings of the account's
  limits, from the status line; a reading the pane told before, in
  `@agent_usage`, is no news; agy's from `agy usage --json`, which a turn's
  end starts in the background as `limits agy`, at most once in 5 min on
  the machine, once the hook exited (below the agent, `agy usage` would
  count as a run of the turn's and hold it), one line per group of models, `group` `gemini` or `3p`; a
  line is written when its agent and group's last line differs), `handoffs.jsonl` (each move and skip, and the
  new session's first prompt and turn) and `marks.jsonl` (`tokens mark`).
  Nothing that a transcript holds is copied there. A new way for a move to
  end must log its line too. `tokens moves` (`tally/moves.go`) prices each
  move from its lines, the two sessions' transcripts and the move's record
  (when its handoff turn ran), and names a session by its transcript's
  last `agent-name` line (its window's name; the tally's title is the
  first prompt until Claude Code writes one).
- Keeping the context (`agent/handoff/keep.go`; `Compactor`, `Warmer` and
  `Rewinder` the adapter): unless `@agent_handoff off` (unset is on), at the times a move would fire (see
  Fire below), an agent that compacts its own context compacts a session
  that ended a turn full (Claude Code: `/compact` typed in), and one that
  keeps warm gets a ping before its idle session's cache goes cold, for
  up to its warm-for after its last real turn (`@agent_warm_for_<agent>`,
  else `@agent_warm_for`, else the adapter's: Claude Code 24h, agy none;
  `off` or `0` is none, over the ones after it: `cold · off`),
  from a context
  of `@agent_warm_min_tokens` (40000; a move's is
  `@agent_handoff_min_tokens`, 120000). An agent that tells no cache's
  expiry (no `Handoffer`: agy) is pinged `@agent_warm_every` (40m) after
  its last real turn or ping, and its cache counts as warm for an hour
  after it (`warmHorizon`). A ping (`Reply
  with only: ok`) is the agent's, not the user's: its hooks change nothing
  of the pane (`WarmTurn`), and once it is answered the watcher takes it
  back with the agent's rewind (`/rewind`, read from the screen a key at a
  time: `RewindKey`), then empties the input box (`InputClearer`). An agent
  with no rewind keeps the ping in its session; an agent without `Handoffer`
  (agy) keeps its record in `@agent_keep`, done, so the next ping counts
  from it. A prompt that comes
  after the ping (the user's, a job's) keeps the ping in the session: a
  rewind to before it would drop that prompt too. One taken as the rewind is
  typed in runs first, and the rewind then opens after its turn: the watcher
  closes it (`leaveRewind`). A background job (a
  turn held by it, a shell) keeps a move off, not a ping: the ping stays
  in the session, whose job's end wakes the agent as before.
  A session whose goal is open (`GoalReader`: Claude Code's `/goal`,
  unmet and not cleared) gets no ping and no move (`cold · goal open`):
  every prompt wakes the goal, whose checks take the turn on up to 9
  times, and the agent acts on it in a turn a rewind takes back; a
  move's handoff block is then not the turn's last answer, and a new
  session has no goal.
  `tmux-agent/scripts/check-warm-job.sh` (after `make build`) runs a ping
  beside a job on the real Claude Code (Haiku, about 3 min): run it after
  a Claude Code update. Claude Code's answers
  (`read`, `send --wait`) leave out the ping's. A ping not taken back in
  `@agent_handoff_timeout` stops the warming (`↻ stopped: …`). One record
  in `@agent_keep` says what is under way; meanwhile `send` holds its text
  and no rename or held prompt is typed. `@agent_warm` holds an idle
  session's cache state, `SINCE UNTIL[ WHY]`, until its next prompt: the
  watcher keeps since (the last real turn's end) and until (when the cache
  goes cold) at each look, for every agent with a `Handoffer` or a
  `Warmer`, `@agent_handoff`
  on or not; a skip, a stop or the option off writes why the session is
  not kept warm past until, in a word or two (`draft`, `under 40k`,
  `24h over`). The panel shows `♨ 5h` on the row's second line while the
  cache is warm, Peach from 4 h, Red from 12 h, and `cold · WHY` in Red
  once it went cold (`cold` with no why). A move stays for an agent with neither, for
  a compaction that does not end, and for every agent with
  `@agent_handoff move`. `tmux-agent compact [PANE]` is the same
  compaction at the user's word, which waits for its end.
- Auto-handoff (in `agent/handoff`: `handoff.go` the watcher's steps, `move.go` the
  record and the hook's side, `moveheld.go` what is held,
  `movejobs.go` the jobs that go along, `handoffcopy.go` the
  copies of the files a handoff names; `Handoffer` the adapter): an
  idle session moves to a new one before its prompt cache goes cold, with
  `@agent_handoff move`, or on (unset) for an agent that neither compacts nor
  keeps warm (`off` per pane opts out). The pane's agent
  ends up in a new session with the handoff, every message and every
  session job, or stays in the old one with a label that says why
  (`↻ stopped: …`) or, when the switch was typed and not seen, an alarm.
  - Fire: a real turn's end arms the pane, and so does the resume of a
    session whose cache is still warm, but an undo (the turn's end is the
    session record's `turn_ended`; its last call stands for it in an
    older record); a prompt disarms it. The
    watcher fires `@agent_handoff_lead` (3m) before the cache goes cold
    (an hour from the last call's request),
    or at once at a context share of `@agent_handoff_full` (90). The one
    at once waits while an attached client, focused or not, shows the pane
    (`shown`), until the lead's time. What the user's keys keep off, or
    an input box not on the screen (an agent that starts, a dialog), and a
    ping that a mode of the pane does, tries again until the cache goes
    cold (an agy compaction, with no such time, is skipped); a draft ends
    the wait. `armed`
    and `hindrance` hold the skips;
    one is the pane's last reading of the 5-hour limit (`limitFull`). A
    turn end the watcher sees (a turn held by other Stop hooks or by runs)
    is taken on in the same look or the next one, as a hook's is.
  - Freeze: from the handoff prompt to the switch the hook blocks every
    other prompt of the session, a peer's, a job's or the user's alike, and
    keeps it in `held.jsonl` (`hold`). The user decided that their own
    prompt is no exception: it goes to the new session.
  - Prepare, check, switch: as the comment in `handoff.go` says. The new
    session is on disk, checked, before one `/resume NEW` is typed; until
    then the old session is not touched. A step that types asks the agent's own
    status whether it idles, not the flag alone: a key sent while its
    turn-end hooks run cancels them (seen in 2.1.332).
  - After it, moved or stopped, `wakeStep` types one prompt if any were
    held, whose hook gives them as context; it checks the transcript holds
    them, else they wait again. A held prompt of the user's that Claude Code
    put back in its input box is cleared from there.
  - One record per move, `move.json` in the old session's handoff folder
    (`handoffDir`), says all that is known; `@agent_move` names it. A move
    counts only while its process lives and its deadline is ahead, so a
    watcher that dies leaves none behind; the sweep ends those
    (`SweepMoves`). While one is under way the pane takes no rename, and
    `tmux-agent send` holds its text until the move is over.
  - The panel shows a move as a line under the old session's row, whose name
    is dim: the new session, in the move's colour, and the step in a word
    (`MoveStep`: writing, checking, switching). It is a line of the row, not
    a row: both are one pane. `list --json` has the word as `move`.
  - A done flag nobody saw goes with the move (`@attention_unread`, dropped
    when the pane is seen): the handoff turn takes it, and its own end sends
    no notification. So does a needs-you of a turn's asks (see below), which
    seeing the pane does not drop and a move that stops gives back; it
    holds no move up, as it leaves the agent idle.
  - Jobs: Claude Code's crons and wakeups live in their session. Their list
    comes with each Stop (`session_crons`); the new session's transcript
    gets Claude Code's own carry row, undocumented, so the first Stop after
    the move is checked (`jobsCame`) and one that did not come is an alarm.
  - `handoff undo [PANE]` types `/resume <old id>`, and brings jobs and
    undelivered messages back (`@agent_moved`).
  - The unit and contract tests run a stub agent whose records were copied
    from real ones. `tmux-agent/scripts/check-move.sh` (after `make build`)
    runs a move, an undo, a stop and jobs that fire after a move on the
    real Claude Code (Haiku, a private server, about 7 min): run it after a
    Claude Code update, and after a change here.
- The event log (`events`), `$XDG_STATE_HOME/tmux-agent/events.jsonl`
  (to `events.jsonl.old` past 16 MiB): one JSON line for each thing
  tmux-agent saw or did around a session, with its time, pane, window,
  agent, session and `by` (the subcommand, or `sweep`), for debugging;
  `tmux-agent log` reads it. No prompt or answer text, and no line for a
  hook that changes nothing: the agent's transcript holds the content,
  and each line names its session. The core knows no agent: it calls
  `Core.OnFlag` at a change of a flag's state or look, with what
  `Core.EventFormat` (the window, `@agent`, `@agent_session`) gave in the
  read of the flag it makes anyway, so a line costs no tmux call. The
  agent layer writes through `Env.Emit`, the cli through `app.emit`. A
  session's end has a line from each part that tells it (the hook, the
  launcher, the sweep), the launcher's also when its window closed. A
  part that knows only the pane (a hook or launcher whose pane is gone, a
  watcher's step) writes no window: `log` gives such a line its pane's
  last window, and the pane's session until that session's end
  (`events.Filler`). A close line is written only for a window that
  closed, but the caller's own, before it closes. No lock and no fsync: two writers' lines never mix
  (one write each), and a move to `.old` by two at once can lose the older
  half. A label's line (`label`: `source`, `from` and `to` the text
  shown, `tokens` after) comes from `Core.OnLabel`, when `Report` changes
  what a source's label says; a label that only gets a new time, or that
  goes past its time, writes none.
  `log --follow` is the stream for tools (a dashboard, a GUI, the
  cross-machine list): after the lines it prints each line as it is
  written, woken by inotify on the state folder (the watcher's
  `agent.WatchFolder`), from a log made after it started and across the
  move to `.old` (`events.Follower`), each line once. A tool that keeps
  state catches up so: note the time T (RFC 3339, to the nanosecond),
  take `list --json`, then start `log --follow --json --since T`: each
  line from T on comes, from the log as it is or as it is written. Not
  `--tail 0`: the follower's first read ends at a moment the tool cannot
  know (a rotated log takes a few hundred ms), and drops what came
  meanwhile. A line can repeat a change the snapshot already shows (a
  line is written after its change), so a tool applies a line's
  after-state, not a difference.
- The log, `$XDG_STATE_HOME/tmux-agent/log` (to `log.old` past 4 MiB),
  gets every error no caller can show: the hook's, the watcher's. It
  always gets the panel's trace: each move of a client or a panel and why,
  each switch the follow hook sees (whoever made it), and each place that
  moves the cursor or rewrites `.want`: where to look when the client went
  somewhere on its own. A run from fzf adds `$FZF_ACTION`, fzf's last
  action: in a key's transform, the one before the key. With
  `TMUX_AGENT_DEBUG` in the agent's environment it also gets each hook
  event, a dropped one too, each change of the context share and of the
  window a status line told, and each
  panel `sidebar go` with its `$FZF_ACTION`: where to look when a flag,
  a share or a panel move was wrong. Panel tests set it and print the
  log when they fail. A watcher's look that fails
  still follows the files; the next change is the next try.
- tmux-agent draws the flags: every change sets `@attention_mark` on the
  pane and `@attention_win_mark` on its window (the window shows its
  best-ranked pane), a ready-to-print glyph in its colour,
  or nothing. `tmux-init` redraws every mark and the counts, so prefix r
  applies new colours.
- A turn's asks: a response ends with the free answer, an optional
  `## ✅ Done` section, then an optional `## 🔴 Needs you` section, last
  (workshop's rule `response-ending.md`; dotfiles' mod `needs-you-card`
  draws them). At a turn's end the agent layer (`agent/asks.go`) reads the
  turn's last message (`Event.Answer`; for an agent whose turn end
  carries none, agy's, the transcript's last answer, `Answerer`, if it
  is from the turn): a last heading outside a code
  fence that names "Needs you", with content under it, flags the pane
  needs-you, not done, with `<n> asks: <first point>` or the section's
  first line as the reason. A turn whose last tool call was blocked by auto
  mode and waits on the user to allow and retry it (`BlockedReader`) flags
  `blocked: <tool>`. A turn whose last tool call ran `workbench
  summary` (the adapter's `LastCommander`) flags `item summary waits for
  you`. Else a message whose last paragraph outside code fences (a
  fence is a paragraph that asks nothing, a list's last point one of
  its own) ends with `?` flags needs-you with its last sentence; the
  agent's own state (`@agent_state`) stays done, so a `send --wait`
  gets the answer, where the other asks end it with exit 3. The reason is in `@agent_asks` while the flag shows, and while a
  held turn waits for its end, which sets it then. The user's next prompt
  clears it as any needs-you; seeing the pane does not, nor another
  agent's prompt (see `send`), unless that turn ends with an answer. The handoff turn's
  own section counts for nothing.
- A non-zero exit is a done flag with reason `failed: <cause>` and the pane
  option `@attention_failed`; its window gets `@attention_win_failed`. It
  still behaves as done (seen clears it, it ranks as done) but shows a ✗ in
  its own colour, counts apart in the status, and notifies as
  "<window> failed". `tmux-agent flag done --failed` sets it by hand.
- An agent with no adapter gets only what the launcher knows: no flag while
  it runs, nothing on exit 0, failed on any other exit.
- A conformance case's expectation changes only after you show that the
  bash script behaves differently.
- In tests, the sandbox runs the test binary as tmux-agent
  (`selftest.Install`). Under `-race` those runs skip the race runtime's 1 s
  sleep at exit (`GORACE=atexit_sleep_ms=0`), and any race they report
  fails the test.

## Plugin: tmux-revive

Saves all of one tmux server on every change and brings it back after a
restart: sessions, windows, panes, layouts, names, folders, programs,
scrollback, each pane's `@revive_cmd` and each client's tty and session. It replaces tmux-resurrect,
tmux-continuum and dotfiles' tmux-attach. `tmux-revive --help` lists the
subcommands.

Packages in `tmux-revive/internal/`:

- `snapshot`: the snapshot types, their comparison (`Equal`, `SameShape`,
  `Lost`, `LostCommands`) and the store in `$XDG_STATE_HOME/tmux-revive/`:
  `snapshots/` (the newest `@revive_snapshots`, one JSON file each),
  `protected` (pinned snapshot filenames, newest last, capped at 3),
  `scrollback/<pane id>` and `log` (moved to `log.old` past 256 KiB). Folders 0700, files 0600; writes go
  through a temp file, fsync and rename.
- `revive`: save, restore, attach, forget, scrollback capture and paint,
  and typing a pane's command. Locks go in `$XDG_RUNTIME_DIR/tmux-revive/`.
- `cli`: the subcommands, and the hooks that `tmux-init` sets.
- `selftest`: lets a test binary stand in for tmux-revive.
- `conformance`: the attach rules of dotfiles' tmux-attach, run against
  the bash script (characterization) and tmux-revive.

Options: `@revive_ready` and `@revive_clients` (server), `@revive_forgotten` (session),
`@revive_id` (window), `@revive_pane`, `@revive_cmd`, `@revive_painting` and `@revive_skip`
(pane: not saved, and its cell left out of the window's layout; tmux-agent
sets it on the panel), and in
tmux.conf `@revive_programs`, `@revive_scrollback_lines` (2000),
`@revive_scrollback_interval` (300 s, 0 for off), `@revive_snapshots` (20)
and `@skip_sessions` (`ov-*`).

Rules:

- What closes tmux from outside (reboot, logout, kill-server, a crash)
  comes back in full. What the user closes inside tmux stays closed.
- `stop` is the user's way to stop tmux on purpose: a window cannot tell
  that from a death (its client exits 1 either way, and dotfiles'
  tmux-attach retries with `attach --reattach`). It saves, captures, writes
  the mark `stopped` (its time) in the runtime folder, then kills the
  server. A `--reattach` that finds a young mark restores nothing and exits
  0, so tmux-attach closes the window; it leaves the mark for the other
  windows. A plain attach and every restore remove it. It refuses (exit 1)
  from a pane with tmux-agent's `@agent` (an agent never stops tmux), and
  when the state could not be saved (for example, a server not yet ready,
  or a save skipped while stopping).
- tmux-init sets its hooks only at `[20]` (see tmux-agent). The save hooks
  run `tmux-revive save` in the background; `after-set-option` saves only
  for `@revive_cmd` and `automatic-rename` (`#{hook_argument_0}`).
- Sessions in `@skip_sessions` (tmux-overlay's `ov-*`) are not saved:
  their owner rebuilds them on demand. A save that cannot reach the
  server, or finds no sessions besides those, writes nothing: `kill-server` runs `session-closed` hooks as the server goes
  down. There is no `after-kill-session` hook in tmux 3.8. A save that
  loses panes, or a pane's command or program, while systemd reports `stopping`
  (system or `--user`) or its state cannot be determined writes nothing either:
  programs die before tmux.
- Saves wait for `@revive_ready`. Attach and restore set it, even past
  their deadline, once the saved state is back; tmux-init sets it only on
  a server that already has sessions (prefix r, the first run after an
  upgrade). At server start tmux.conf runs before the first session, so a
  server started some other way cannot replace the snapshot a restore
  still needs. Attach restores onto every server without it, live work
  or not (a plain `tmux` typed before the first terminal): to keep a new
  server empty, set it before the first terminal.
- A terminal whose client died with its server runs `attach --reattach`
  (dotfiles' tmux-attach): it lands on the session its tty's client had
  in the snapshot the server was restored from, which restore keeps in
  `@revive_clients` (the save after a restore has no clients yet).
  Without the flag the tty counts for nothing: Linux reuses
  `/dev/pts/N`. Attach exits 3 when tmux takes connections but does not
  answer, so tmux-attach gives the plain shell instead of a retry.
- Saves coalesce: a save that finds another one queued exits; the queued
  one waits `--settle`, then takes the save lock. Restore and scrollback
  capture hold the save lock too, so neither sees a half-restored server.
  Because `tmux-revive paint` runs inside each restored pane after restore
  releases the lock, restore marks those panes `@revive_painting` (`1`,
  with `-po` so a paint that already finished is not overwritten), `paint`
  sets it to `0` once it prints the scrollback, and capture keeps marked
  panes in `live` without overwriting their files.
- Attach does not wait for the typing: a shell can take 30 s to show its
  prompt, and the terminal shows nothing until attach is the client. Once
  the layout is back and the server is marked ready (the terminals behind
  the first attach at once too), attach starts `tmux-revive
  finish-restore` in a session of its own, with the commands on its stdin
  and the open file of the save lock (`lockfile.LockFile`, `Inherit`), and
  becomes the client. The lock stays held until the typing ends, so no
  save sees a shell before its program; finish-restore then logs the
  restore and saves. If it cannot start, attach types as `restore` always
  does: before it returns.
- A save with the same state writes nothing. A save with the same
  sessions, windows and panes (other folders, layouts, names) replaces the
  newest snapshot, so resizes and `cd` do not push older states out.
- `forget-session` marks the session `@revive_forgotten` and saves before
  the session goes, so it stays closed after a restore.
- A window linked into several sessions is saved once, with the first;
  window links and grouped sessions are not restored, and a session whose
  windows are all linked from earlier sessions is omitted from the snapshot.
- Restore adds only what is missing, by session name and window id. A
  restored pane whose `@revive_pane` a live pane holds gets a new id and no
  scrollback. A session, window or pane tmux refuses costs only itself; the
  rest are still made. It types `@revive_cmd` once into a pane: it waits
  for the shell's prompt, takes the pane out of copy mode or any mode the
  user scrolls in, sends the text literally, checks the text shows,
  then sends Enter; it clears the line and tries again on a timeout. Text
  with a newline or another control character is not typed (the shell
  would act on it as it arrives) and shows as not typed. A program on the
  `@revive_programs` list starts again; a pane with scrollback runs
  `tmux-revive paint`, which waits (up to 3 s) until restore has placed
  the pane and its terminal has the pane's size, prints it and execs the
  login shell. tmux sets a terminal's size a moment after a layout: a zsh
  started at the old width shows a stray `%`.
- A restore that fails (including a lock wait that times out) pins its
  source snapshot in `protected` (up to 3 unique names, newest last) so
  later saves neither replace nor prune it past `@revive_snapshots`, and
  its scrollback stays kept; a later successful restore of that snapshot
  clears its pin.
- Names and folders that go into `-s`, `-n` or `-c` escape `#` as `##`;
  tmux expands formats there.
- Capture of a pane on the alternate screen (a full-screen program) saves
  what the program covers: the history, and the saved normal screen
  (`capture-pane -a`) up to the line above `#{alternate_saved_y}`. Capture
  removes files of panes neither live nor in a kept snapshot.
- Scrollback is captured every `@revive_scrollback_interval`, and at a
  shutdown or logout by the shutdown guard (`shutdown-guard`, one per
  server, started by tmux-init; `internal/logind`). It holds a logind
  delay lock (`systemd-inhibit --what=shutdown --mode=delay`) with
  `shutdown-wait` under it, which waits on `PrepareForShutdown` (`busctl
  wait`, systemd 257), saves and captures, then ends: logind waits for it
  up to its `InhibitDelayMaxSec` (5 s). While a shutdown is under way
  logind refuses a new lock; the guard takes one once it is cancelled.
  Logout has no lock: tmux dies when the user's service manager stops,
  `UserStopDelaySec` (10 s) after the last session, so the guard saves and
  captures at a `SessionRemoved` that leaves the user `closing`. A power
  cut, a crash or a forced reboot still loses up to one interval.
- Known gaps: `exit` in the last shell runs no hook; swap, move, join and
  break of panes or windows have no `after-` hooks in 3.8, so the next
  save picks them up; a pane has no `@revive_pane` until its first save,
  so capture skips it until then.

## jobgate

Runs the machine's heavy jobs (gates, builds, test suites) and its precise
measurements so that no job waits while the machine has room, and none
stays stuck. It knows no tmux but for two things: a waiting job names a
holder by its tmux window, and shows its wait as the pane's label through
`tmux-agent report --source jobgate`. tmux-agent tells each agent
jobgate's usage at a session's start when jobgate is on PATH (`MoreTools`).
`jobgate --help` gives the command line.

- A job is a JSON file in `$XDG_RUNTIME_DIR/jobgate/` (unset:
  `/run/user/<uid>/jobgate/`, never a folder of its own) beside a lock its
  jobgate process holds: a job whose process died counts for nothing, and
  the next reader removes it. Each decision holds `gate.lock`, and marks a
  starting job running before it lets go.
- A heavy job runs at nice 19 beside the others. Its class is short (an
  expected time of 1 min or less, or a key with no passing runs) or long;
  the expected time is the median of the key's last passing runs (exit 0)
  in `$XDG_STATE_HOME/jobgate/runs.jsonl`. Every heavy job waits while an
  exclusive job runs or waits, or while `MemAvailable` is under the floor
  (a short job 5 min at most). A long job also waits while the CPU is
  full (`/proc/pressure/cpu` some avg10; `gate.DefaultLimits`), and behind
  every waiting short job; among the long ones the least expected run
  time less time waited goes first, one each 200 ms look. A short job on
  a full CPU costs the long ones little; waiting behind them cost it its
  whole run. `jobgate stats` counts the short and new jobs that ran over
  1 min (`RAN LONG`).
- An exclusive job is one sample of a measurement (`--max` 2 min). It
  runs at the caller's priority, after earlier exclusive ones, and, with
  the agents' boxes (tmux-agent's), at once: under the decision lock it
  writes `gate.CapValue` (5% of a core, the spike's) to `cpu.max` of every
  `agents.slice/agent-*.scope` but its own, and holds new heavy jobs while
  its command runs. It still waits for the running heavy jobs no cap
  reaches (outside a box, or in its own), as it does for all of them
  without boxes; while it waits for those it holds new ones, or it would
  wait without end. At its end or its `--max` (released: heavy jobs go
  on, no other exclusive command starts while its command runs) it gives
  each box its `cpu.max` back. `gate.caps` in the jobs folder holds the
  sample under way, so any jobgate lifts the caps of a holder that died
  (each decision), and the holder's guard (`jobgate guard ID`, in a
  session of its own and, through systemd, a scope of its own in
  `app.slice`: a kill of the holder's box stops all in it) does within
  0.5 s of its death; `gate.caps` can also outlive an ended sample
  (`Ended`) to retry boxes whose `cpu.max` could not be restored. A
  guard whose looks fail for 10 min in a row ends, and leaves them to
  the next decision. When `gate.caps` cannot be read, the guard or a
  decision lifts the caps once no sample may run: each box at
  `gate.CapValue` gets systemd's default, as its own `cpu.max` is lost.
  `gate.sample` keeps
  the last one's end: after a sample that held a job or throttled a box
  (`throttled_usec` in `cpu.stat`), the next waits a gap as long. Two
  measurements at once spoil both. The jobs folder's `*.json` are jobs
  only: a reader removes one whose lock is free.
- A job's command has `JOBGATE_JOB` (its id): a jobgate run inside it
  (a gate an agent wrapped that wraps its own steps) is part of the job,
  and runs at once, as it is. Waiting there would wait on its own parent.
  A command can clear its environment, so a job's process above the run
  tells too. An exclusive run that cannot read whether it is nested exits 1:
  no `--wait-max` ends its wait for an exclusive parent.
- Every wait ends: `--wait-max` (an exclusive job's only past heavy jobs),
  a lock or a read that fails, a jobs folder it cannot write: a heavy job
  then runs (at nice 19), an exclusive one exits 1 and runs nothing, as
  beside unseen jobs a measurement gives wrong times. A live job's file that
  cannot be read costs only itself: the other jobs still count, and only an
  exclusive job refuses to run beside it. What no caller sees goes to
  `$XDG_STATE_HOME/jobgate/log`.
- `$XDG_STATE_HOME/jobgate/events.jsonl` (to `.old` past 16 MiB) has a
  JSON line for each thing that happens: a job's `ask`, `wait` (a
  `reason_code` stats count by, only when it changes), `start` (the load
  the decision read), `end`, a sample's `cap_on` and `cap_off` (why:
  `end`, `released`, `recovered`; its length, the capped boxes' throttled
  time, whether it held a job), and every `error`; one job's lines share
  its `job_id`. `jobgate log` reads it, `jobgate stats` judges it: short
  jobs' waits beside the 2 min target, long jobs', the samples, errors by
  kind. `runs.jsonl`
  keeps one line per run, the expected times' source.
- Pinning a measurement to its own cores was tried and dropped: on this
  machine (one L3, one power budget) a build on the other cores slowed a
  single-core benchmark by 8%, pinned or not. ionice does nothing with the
  NVMe scheduler `none`.

## How Dotfiles Consumes This

The dotfiles repo pins `TMUX_PLUGINS_VERSION` and the sha256 of the release's
`SHA256SUMS`, downloads the binaries and `tmux-warp.sh` into `~/.local/bin/`,
and checks them against `SHA256SUMS`. (Until the P0 cutover it still follows
`releases/latest` and fetches the wrapper from the tree at
`<tag>/tmux-warp/tmux-warp.sh`, which therefore stays at that path.)
tmux.conf binds: `bind s run-shell '~/.local/bin/tmux-warp.sh'`

tmux.conf places `@attention_status` in the status line and
`@attention_win_mark` in the window list; tmux-agent draws both. tmux.conf
sets the theme's palette by colour name (`@color_red`, `@color_overlay0`:
dotfiles renders it from its theme; package `theme` reads it). What a colour
means is tmux-agent's, never an option.
Colours are named Catppuccin Mocha colours, never blends. Propose a colour
by its name and hex.

At the cutover, tmux-revive takes over from tmux-resurrect, tmux-continuum
and tmux-attach. The terminal starts `tmux-revive attach`; tmux.conf runs
`tmux-revive tmux-init` and binds `C-r` to `tmux-revive restore` and `X` to
`forget-session` before `kill-session`; zshrc evals
`tmux-revive shell-init zsh`. The README has the exact lines.

## Working here

- Judge a proposed improvement by its tails on the user's real data
  (transcripts, sessions): median, p90, p99 and worst. A change that helps
  only the median is not worth building. For analytics, collect every
  field first (`--json`), then decide with the user what the table shows.
- Keep a speed-up only when it takes at least 30% off the time of the action
  it targets. An idea expected to give less is not worth building.
- A UI change (picker, panel, popup) gets a live demo before any layout
  question: a dev build from `bin/` on a throwaway tmux server
  (`tmux -L <name> -f <demo.conf>`, its own HOME and XDG_STATE_HOME so
  tmux-revive never saves it) in a ghostty window opened with `swaymsg
  exec`. Iterate from the user's screenshots. Take a screenshot only when
  swaymsg shows the demo window focused.
- While a demo runs, ask the user every question it can answer, all at once.
  Stop it only after the user answered them all.
- A demo's `XDG_RUNTIME_DIR` needs a short path: the watcher's socket goes
  there, and a unix socket path must fit in 108 bytes (a scratchpad path
  does not; the watcher then fails to bind).
- A demo's `tmux-agent` calls (`tmux-init`, `popup`) run with `TMUX` set to
  the demo's server, as `tmux -L` does not reach them: else they act on the
  user's server, with its folders (a run in tmux takes `HOME` and the XDG
  folders from its server).
- An experiment's background tmux client through `script(1)` reads
  `</dev/null`, never `</dev/zero`: `script` buffers all of it in memory,
  and the out-of-memory killer then stops the whole scope of the agent's
  pane, the agent included. A trap on EXIT kills the client and the server.
- Up to 3 items run at once, each in its own session: start the next
  without waiting for one to finish. Items that change the same files
  run one after the other.

## Images in tmux

tmux 3.8 shows no images: it only passes kitty escapes through
(`allow-passthrough on`), and Ghostty has no sixel. The decision is to wait
for native support in a tmux release (PR #5445, kept current with master on
the branch `image_merge`), not to use kitten's Unicode placeholders or a
self-built tmux. On 2026-11-11 that branch merged into master without
conflicts, detected Ghostty's `kittygraphics`, and passed `make test`. When
a release has it, run `make test` against it.

## Code Conventions

### Go
- No external Go dependencies (stdlib only) — keeps builds simple and
  binaries small
- tmux calls go through `internal/tmux`, which puts a timeout on each. It
  speaks to the server's socket itself (`direct.go`), as running the tmux
  program costs about 2.5 ms a call. The program runs only where that cannot
  work: no server yet, another protocol version, a command that has the
  client open a file. So a stub `tmux` on PATH sees no calls: a test that
  watches, holds or refuses them uses `tmuxtest`'s `Relay`. The timeout's
  exceptions are tmux-warp's label `command-prompt`, which holds its client
  until answered and is started without waiting, and tmux-agent's
  `display-popup -E`, which runs through `Client.Interactive` and waits
  until the user closes the popup, and `Client.WaitFor` (`wait-for`), which
  ends with its context. `Option` returns ok=false
  only for an unset `@option`; any other failure is an error. An argument
  that ends in `;` is escaped, since tmux reads it as a command separator;
  only a lone `;` separates commands. tmux 3.8 refuses a command line over
  about 16 KiB or 1,000 arguments ("command too long"): a list that grows
  with the number of panes or windows goes in batches (`tmux.Batches`,
  `Client.RunAll`).

### Shell scripts
- All scripts use `#!/usr/bin/env bash` shebang
- Every script starts with `set -euo pipefail`
- Use `shellcheck`-clean bash
- Indent with 2 spaces, no tabs
- Functions use `snake_case`
- Quote all variable expansions

### Git
- Before every commit/push, audit the staged diff for sensitive information
  leaks: usernames, passwords, API keys, tokens, private IPs, email
  addresses, or any data that should not appear in a public repository. Flag
  any findings to the user before proceeding

## Codebase audits

Periodic full-repo audits follow a sharded dual-model workflow:

- **9 non-overlapping scopes** (~2–7k LOC each, read-only during discovery):
  1. Shared `internal/` + `tmux-warp`
  2. `jobgate`
  3. `tmux-revive`
  4. `tmux-agent` core lifecycle, hooks & watcher
  5. `tmux-agent` orchestration & background work
  6. `tmux-agent` adapters (`claude` & `agy`)
  7. `tmux-agent` attention, panel & UI
  8. `tmux-agent` storage, telemetry & git
  9. `tmux-agent` CLI & wiring
- **Discovery:** run both models independently per scope across four
  categories — weak spots (shallow bug/race radar, no deep debugging),
  improvements, simplification, and cleanup — then deduplicate into one
  prioritized list (consensus findings first).
- **Remediation:** execute bottom-up (`internal/` → core/storage/attention
  → adapters → orchestration/watcher → UI/CLI → standalone binaries). One
  issue per worktree and commit, capped at ≤5/5 workers/reviewers without
  file overlap, opposite model as read-only reviewer, explicit
  `STATUS: NO_CHANGE` escape hatch for false positives or intentional
  behavior, a regression test per fix, and `main` kept green between merges.

## References

- tmux man page: `capture-pane`, `send-keys -X`, `copy-mode`,
  `display-message`, `command-prompt`, `set-hook`

<!-- stack:start -->
## Stack

Chosen for this project with `stack add`. How to work with each is in
its rule and skills.

- **go-practices** (practices) — Before you write or change Go code, load the Go skill that fits the task with the Skill tool: go-fundamentals (types, naming, design), go-reliability (errors, concurrency, context, tests), go-security-perf (security, performance), go-database (PostgreSQL, pgx), go-tooling (CLI, linting, dependencies, Go versions). Skills `go-database`, `go-fundamentals`, `go-reliability`, `go-security-perf`, `go-tooling`.
<!-- stack:end -->
