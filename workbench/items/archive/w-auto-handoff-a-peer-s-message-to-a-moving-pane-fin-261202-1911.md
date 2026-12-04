# w-auto-handoff-a-peer-s-message-to-a-moving-pane-fin-261202-1911 — auto-handoff: a peer's message to a moving pane finds two agents under its name

## Why

During a move, another agent's SendMessage to the pane's name can find two
agents under that name, and Claude Code then sends nothing: the message is
lost unless the sender's model picks one. Seen once in 6 runs of
`tmux-agent/scripts/check-move.sh` on 2026-12-02 (Claude Code 2.1.334), in
the item w-auto-handoff-a-moved-session-shows-its-handoff-to-261202-1740.

User: "create item for that to review" (2026-12-02).

## Entries

### spike: which process is the second agent under the pane's name

Questions:
1. Which process was the second `mv…-a` (ref `621d9a`, "no activity
   shown"): the run that prepares the new session (`claude -p --name
   <the pane's name>`, `Prepare` in `agent/claude/handoff.go`), or another?
2. Does a `claude -p` run with `--name` count as a SendMessage target, and
   for how long (while it runs, or its session file after it)?
3. If it is the preparing run: can it name the new session without
   registering under the name, and does the in-place switch then keep the
   name?

Findings:
1. The second agent is the preparing run. In one `check-move.sh` run on
   2026-12-04 (Claude Code 2.1.336), each of the 3 preparing runs (`claude
   -p ... --name mv2613454-a`, and `-b` for b's move) wrote
   `~/.claude/sessions/<pid>.json` with `kind: "interactive"`,
   `entrypoint: "sdk-cli"`, `nameSource: "user"` and the pane's name,
   while the pane's own agent held that name. Seen by a watcher outside
   the script that copied each session file named `mv…`; no `claude -p` was
   run by hand.
2. Yes, while it runs. In 2.1.336's code every run registers, print mode
   too (`d_()` rules out only diskless runs, teammates and child sessions),
   with kind `interactive` when `CLAUDE_CODE_SESSION_KIND` is unset, and
   writes `--name` as the registered name. Only an interactive run yields
   a taken name (`-2`); a print run does not. The file goes at the
   process's exit: the run lasts about 1 s (its rows span 01:48:42.08 to
   43.0), and its file was gone after it.
3. Yes, from the code: `--name` does two things in the run, the
   registration and two rows at the top of the new transcript,
   `{"type":"custom-title","customTitle":NAME,"sessionId":ID}` and
   `{"type":"agent-name","agentName":NAME,"sessionId":ID}`. An in-process
   `/resume` names the process from the resumed transcript's `agentName`
   (`autoOnly` when it has no `customTitle`), and a name given at launch
   stays with the process across the switch anyway. So a run without
   `--name`, with tmux-agent writing the same two rows before the switch
   (where `closeBlocked` writes its row), names the new session as now
   and registers no second agent under the name. Not yet run: the fix's
   checks run it.

### bug: a peer's message during a move finds two agents under the pane's name

What was wrong: while a move prepares the new session, another agent's
SendMessage to the pane's name finds two agents under it, and Claude Code
sends nothing.

Root cause: `Prepare` runs `claude -p --name <the pane's name>`. Claude
Code registers every run, print mode too, in `~/.claude/sessions/<pid>.json`
as kind `interactive` under its `--name`, and only an interactive run
yields a taken name. For the run's life (about 1 s) the pane's name has two
live agents. `--name` was there for the two rows it writes at the top of the
new transcript (`custom-title`, `agent-name`), which name the process after
the `/resume`.

Checks:
1. `tmux-agent/scripts/check-move.sh` (after `make build`) prints
   `ok: one agent under the pane's name during the move`. It watches
   `~/.claude/sessions` during the first move and starts no `claude -p` of
   its own.
   pass, 2026-12-04, d8472ab; after the review: pass, 2026-12-04, 94774f1; rebased on main: pass, 2026-12-04, 6d910fc
2. `go test ./tmux-agent/internal/agent/claude -run TestPrepareNamesSession`
   prints `ok`: the stub `claude` that `Prepare` runs gets no `--name`, and
   the new transcript holds one `custom-title` and one `agent-name` row with
   the name.
   pass, 2026-12-04, d8472ab; after the review: pass, 2026-12-04, 94774f1; rebased on main: pass, 2026-12-04, 6d910fc

Failed before:
- check 1: `FAILED: one agent under the pane's name during the move`, with
  `/home/…/.claude/sessions/2843299.json` and `…/2859562.json` (the pane's
  agent and the preparing run)
- check 2: `claude got "--name"; want no name: it would register under it`

Old test: tmux-agent/internal/contract/handoff_test.go — `TestHandoffCycle`
expected the preparing run to get `--name proj-a-win`; it now expects no
`--name`, and the new session's rows to carry the name.

Decision: a run that made no session gets no name rows; the move's check
then stops it with "the new session does not hold the handoff", as before.

Decision: the run writes the two name rows at the end of the new
transcript, after its own rows, where `/rename` writes them too; `--name`
wrote them at the top. After the move the pane's agent keeps its name on
the new session (seen in the sessions folder in a check-move.sh run).

User: "Approve (Recommended)", fix and both checks, the watcher in
check-move.sh included (2026-12-04).

## Review

Review 1 (94774f1): no finding. The two old-test changes were judged right.

User: merge: "yes" (2026-12-04). The merge's checks failed TestHandoffFiresAtTurnEnd (backlog: fails under load), then passed on the same code; User: "Merge again" (2026-12-04).

## Notes

- What run 6 showed, session b's tool result: "Not sent — 2 agents are named
  'mv1640894-a' ('mv1640894-a' on this machine, 'mv1640894-a' on this
  machine); asked Claude to pick one", with `mv1640894-a [bfc0c3], active 3
  seconds ago` and `mv1640894-a [621d9a], no activity shown`. Session a was
  at the handoff turn's end, its Stop hooks held by check-move's gate.
- Reading the 2.1.334 binary did not settle question 2: the agent listing
  keeps only kinds `interactive` and `bg`; SendMessage's own resolution was
  not followed to the end.
- The user's headless-guard hook bans running `claude -p` by hand. Ask the
  user whether a diagnostic in check-move.sh, which only watches tmux-agent's
  own preparing run, is fine before using it: on a failed wait, list the
  files in `~/.claude/sessions/` that carry the pane's name, with each
  process's command line.
