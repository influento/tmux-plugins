# w-move-bugs-on-claude-code-2-1-337-the-print-run-s-n-261205-0300 — Move bugs on Claude Code 2.1.337: the print run's name, the false jobs alarm

## Why

`check-move.sh` is the check that a move still works after a Claude Code
update; on 2.1.337 two of its checks fail. A second process under the
pane's name can make a peer's message to that name fail, and a false
"scheduled jobs did not move" alarm flags the pane needs-you for nothing.
User: "ok go on" (2026-12-05), to the Why and the two spikes, after "whats
the goal" was answered.

## Entries

### spike: what is the second process under the pane's name on 2.1.337?

Questions:

1. Which process is it: its command line, and its file in
   `~/.claude/sessions` (`kind`, `entrypoint`, `sessionId`, `nameSource`)?
2. Where does it get the pane's name from?

How: `check-move.sh` keeps a copy of each session file that holds the
pane's name, and `/proc/<pid>/cmdline`, while the process lives, and
prints them when the check fails. The user runs it.

Findings (claims, from reading the 2.1.336 and 2.1.337 binaries,
2026-12-05):

1. The process started between 04:46:05 and 04:46:08, when the prepare
   step's print run ran.
2. Claude Code names a process from `CLAUDE_CODE_SESSION_NAME`, else, for an
   interactive one only, from its folder. tmux-agent sets no such
   variable. The code that writes the file changed only in one more
   condition on whether a process registers.
3. The user's run with the printouts (2.1.337, 2026-12-05 05:56, e87f7dc)
   passed every check: no second process showed.
4. The user's 4 more runs (2026-12-05, e87f7dc): 3 passed every check,
   the 4th stopped in its first turn (the MCP bug below). Neither bug
   showed: in 5 runs on 2.1.337 they showed once, both in the same run.
5. The user's 5 more runs (2026-12-05, 3de7b5e, with --strict-mcp-config):
   all passed every check. In 11 runs on 2.1.337 the bugs showed once,
   both in the first.
6. The user's last 9 runs (2026-12-05, 3de7b5e): all passed every check.
   In 20 runs on 2.1.337 the bugs showed once, both in the first; the
   cause is not found, and the runs the project's rule allows are used.

### spike: which job does the false alarm name, and why?

User: chose "Run it 4 more times" (2026-12-05), after a run where neither
bug showed; for both spikes.
User: chose "Run it more times" (2026-12-05), after the 4 runs where
neither bug showed (up to 15 more: 20 in all); for both spikes.
User: chose "Keep checks, park bugs" (2026-12-05), after 20 runs: both
checks and their printouts stay in `check-move.sh`, and both bugs go to
the backlog; for both spikes.

Questions:

1. Which job is 7c0bc3ad: the yearly cron, the FIG cron, the `/loop`
   wakeup, or another?
2. Why did `jobsMissing` count it as missing?

How: when "no alarm once the jobs fired" fails, `check-move.sh` prints the
move record's jobs before and after the move (id, schedule, recurring),
the listing time, and the debug log's hook events. The user runs it.

Findings (claims, from reading the code, 2026-12-05):

1. Claude Code's job list in a Stop, a wakeup's schedule (`M H * * *`) and
   the re-arm of a wakeup at a resume are the same in 2.1.336 and 2.1.337.
2. `jobsMissing` cannot name a one-shot due before about 04:54 at a look at
   04:52:01: the missing job was recurring (the yearly cron) or got a new
   id in the move.
3. The user's run with the printouts (2.1.337, 2026-12-05 05:56, e87f7dc)
   passed every check: no alarm.
4. The user's 4 more runs (2026-12-05, e87f7dc): 3 passed every check,
   the 4th stopped in its first turn (the MCP bug below). Neither bug
   showed: in 5 runs on 2.1.337 they showed once, both in the same run.
5. The user's 5 more runs (2026-12-05, 3de7b5e, with --strict-mcp-config):
   all passed every check. In 11 runs on 2.1.337 the bugs showed once,
   both in the first.
6. The user's last 9 runs (2026-12-05, 3de7b5e): all passed every check.
   In 20 runs on 2.1.337 the bugs showed once, both in the first; the
   cause is not found, and the runs the project's rule allows are used.

### bug: TestHandoffFiresAtTurnEnd fails under load

What was wrong: the contract test wanted the move typed under 1 s after
the turn's model call, and failed in a full test run under load
(workbench/checks of another item's merge, 2026-12-05 05:38, load 25; the
backlog had it from 2026-12-04, at load 35).

Root cause: the second it allows holds the turn's whole Stop hook. The
watcher types only once the agent says it idles, and the agent (Claude
Code, and the stub) says so after its Stop hooks end; the hook is a
process built with `-race` that makes several tmux calls, and its time
grows with the load. From the hook's start to its share line: 118 ms
alone, 286 ms in the contract package's run, 315 ms in a full run. In a
failing full run the move was typed 1.25 s after the hook started. No
step of tmux-agent waits on a clock there. A lead a second short of the
hour, which the test was to tell apart, types 1 s after the call: no
bound on wall time tells the two apart under load. Now the agent package
shows it at a fixed clock: with the lead of the whole hour, the look at
the call's own moment fires; one a second short fires a second later.
The adapter's side (the cache's hour counts from the call) is in
`TestCacheExpiry`.

Failed before: `handoff_test.go:1891: typed 1.281s after the turn's model call, want under a second` (one full `go test -race -count=1 ./...`, load 13 to 21, 2026-12-05)
Failed before: check 1 on dd866b5: `ok ... [no tests to run]`
Failed before: check 2 on dd866b5: `1`

User: "go on" (2026-12-05), to this entry, its checks and the old test's deletion.

Old test: tmux-agent/internal/contract/handoff_test.go — TestHandoffFiresAtTurnEnd is deleted: its bound on wall time holds the Stop hook's run, which the load moves; TestIdleMoveLeadOfTheHour checks the same at a fixed clock.

Checks:

1. `go test -race -count=1 -run '^TestIdleMoveLeadOfTheHour$' -v ./tmux-agent/internal/agent/`
   prints `--- PASS` for `1h` and `59m59s`, and `ok`.
   pass, 2026-12-05, 9fb3daf
   pass, 2026-12-05, 5e369e0
   pass, 2026-12-05, ab57899 (after review 1)
   pass, 2026-12-05, 42e8060 (rebased on main)
2. `grep -c 'want under a second' tmux-agent/internal/contract/handoff_test.go`
   prints `0`: no contract test bounds a move by wall time.
   pass, 2026-12-05, 9fb3daf
   pass, 2026-12-05, 5e369e0
   pass, 2026-12-05, ab57899 (after review 1)
   pass, 2026-12-05, 42e8060 (rebased on main)

### bug: the move check's agents load the user's MCP servers

User: "approve" (2026-12-05), to this entry and its check, in the final message.

What was wrong: run 4 of 4 by the user (2026-12-05, e87f7dc) stopped at
its first turn: agent a called a tool of an MCP server from the user's
own config and waited on its permission prompt, so the turn never ended.

Root cause: `--setting-sources project,local` leaves out the user's
settings files, not their MCP servers: Claude Code loads those from the
user's config. The prepare run already starts with `--strict-mcp-config`;
the check's two agents did not.

Failed before: `FAILED: no end of the turn of a in 120 s`, the pane at
`Claude Artifacts — Get Artifact Tool: (MCP) … Do you want to proceed?`

Checks:

1. `grep -c -- '--strict-mcp-config' tmux-agent/scripts/check-move.sh`
   prints `1` (the user runs it: the headless guard blocks any command
   of the agent's that names the script).
   pass, 2026-12-05, ab57899 (the user ran it: `1`)
   pass, 2026-12-05, 42e8060 (rebased on main)

## Review

Review 1 (on ab57899): no bug found. The reviewer ran check 1 of the
flaky test's entry (pass). It could not run `check-move.sh` (the headless
guard), and read it: the fields its printouts read match the code, the
`note-stop` hook prints nothing and holds no turn, and the printouts run
only when a check fails. Old tests: both changes judged right.

## Notes

User: "go merge" (2026-12-05).

From the backlog (the user, 2026-12-05: "Own item now"). Both failed in
the user's `check-move.sh` run on Claude Code 2.1.337, 2026-12-05 04:45;
every other step passed. Output: the dotfiles session's task file
`b7n6nuy18.output`; ask the dotfiles agent if it is gone.

- A move's print run shows under the pane's name: "one agent under the
  pane's name during the move" failed. Two files in `~/.claude/sessions`
  held the pane's name: the pane's own interactive session and a
  short-lived process, gone at once. Likely the prepare step's print run
  (`claude/handoff.go`). It gets no `--name` so that it would not
  register; `nameSession`'s comment says so, for 2.1.336. Where it gets
  the name from on 2.1.337 is not known. tmux-agent already keeps two
  windows from sharing a name (it adds `-2`); this run has no window.
- A false "scheduled jobs did not move" alarm: "no alarm once the jobs
  fired" failed. The moved cron and wakeup fired in the new session, and
  the old one got none. Still, about 4 minutes after the move, the log has
  `alarm: scheduled jobs did not move: 7c0bc3ad` at a turn end of the new
  session. `jobsMissing` (`move.go`) skips a job that `came`. Which job
  7c0bc3ad is, and why `came` was false for it, is not known. A guess: the
  one-shot wakeup had fired and left the list.
- `check-move.sh` runs real Claude Code sessions: only the user runs it,
  with `! CLAUDE_SCRIPTED_OK=1 bash tmux-agent/scripts/check-move.sh`
  (the guard; the user's ban of 2026-12-04).
