# f-agents-that-start-agents-recognised-owned-flagged-261129-0106 — agents that start agents: recognised, owned, flagged when orphaned

## Why

An agent that opens another agent with `tmux-agent start` (the auditor's
`ah-probe`) leaves it unseen and unowned:

- The panel and `list` take the started agent for a plain window: the
  pane's command is the `sh` of start's wrapper, not the agent. No flag,
  no share, no age; a dim `sh` row.
- Nothing records who started it. The starter's row shows nothing, and
  when the starter's agent ends, the started agent stays open and idle
  with nobody told.
- A plain window sits under the last repository's rule line, so it looks
  like a member of that repository.

What changes for the user:

- An agent that `start` opens is an agent row, like any other.
- `start` run from an agent's pane makes that pane the new agent's owner.
  The panel's tree shows the started agent under its owner (`└`); the
  by-state view and `list --json` name the owner. A `start` from a pane
  where no agent runs gives no owner.
- When the owner's agent ends (it exits, is killed, its pane closes)
  without handing the agent over, the started agent gets a needs-you flag
  with reason `orphaned: <owner> ended`, and a notification.
- `tmux-agent adopt NAME`, run from an agent's pane, makes that pane the
  owner of the agent in window NAME, and clears an orphan flag.
- A plain window in a session with repository groups goes under a rule
  line with no name.

## Check

Setup, once, in the item's worktree (bash):

```
make build
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'EOF'
#!/bin/sh
printf '{"hook_event_name":"SessionStart","source":"startup","session_id":"%s","cwd":"%s"}' \
  "$(cat /proc/sys/kernel/random/uuid)" "$PWD" | tmux-agent hook claude
sleep 86400
EOF
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
t -f /dev/null new -d -s s -n parent 'tmux-agent run claude'
t new-window -d -t s: -n other 'tmux-agent run claude'
t new-window -d -t s: -n plain 'sh'; sleep 1
p=$(t display -p -t =s:parent '#{pane_id}'); o=$(t display -p -t =s:other '#{pane_id}')
tmux-agent report --pane "$p" --source demo --token repo=r1
tmux-agent report --pane "$o" --source demo --token repo=r2
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
tree() { tmux-agent pick-rows | sed 's/\x1b\[[0-9;]*m//g' | cut -f3; }
```

1. `TMUX_PANE=$p tmux-agent start --name child claude; row child`
   prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}`.
2. `tree` prints the `child` row right after the rows of `parent`, with
   `└` before its mark.
3. `t kill-pane -t "$p"; row child; sleep 1.5; cat "$d/notify.log"` prints
   `{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}`,
   then a line that holds `child`.
4. `TMUX_PANE=$o tmux-agent adopt child; echo $?; row child` prints `0`,
   then `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}`.
5. `c=$(t display -p -t =s:child '#{pane_id}'); TMUX_PANE=$o tmux-agent start --name child2 claude; TMUX_PANE=$c tmux-agent adopt child2; t kill-pane -t "$o"; row child2`
   prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}`.
6. `TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent start --name loose claude; row loose`
   prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}`.
7. `for r in r1 r2; do t new-window -d -t s: -n "${r}b" 'tmux-agent run claude'; tmux-agent report --pane "$(t display -p -t "=s:${r}b" '#{pane_id}')" --source demo --token "repo=$r"; done; tree`
   prints a line of only `─` (after its indent) between the last agent's
   rows and the `plain` row.
8. The user, on a demo server with this branch's build: the panel's tree
   shows a started agent under its owner as in the mockup (`└`, mark,
   share, age); Tab to the by-state view shows `← <owner>` on its second
   line; after the owner ends, the agent shows the needs-you flag at the
   top; a plain window sits under an unnamed rule line.

## Proof

### Agreement

- 2026-11-29, on the check: "I agree. got only one question. how we make sure agents basically will use tmux-agent cli? I mean.. how agents even know about its existance? or what am I missing here"
- 2026-11-29, on the setup and step 7 changed from `--source git` to `--source demo` (the stub's start hook clears the git label, so the rule lines raced): "Accept"
- 2026-11-29, on the orphan flag as needs-you and `adopt` as its own command: "agree with your choices go on"

### Before the change (main at 6474880)

The check's setup and steps 1–7 as one script, run with `bash check.sh` in the main checkout after `make build`:

```

d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'EOF'
#!/bin/sh
printf '{"hook_event_name":"SessionStart","source":"startup","session_id":"%s","cwd":"%s"}' \
  "$(cat /proc/sys/kernel/random/uuid)" "$PWD" | tmux-agent hook claude
sleep 86400
EOF
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
t -f /dev/null new -d -s s -n parent 'tmux-agent run claude'
t new-window -d -t s: -n other 'tmux-agent run claude'
t new-window -d -t s: -n plain 'sh'
p=$(t display -p -t =s:parent '#{pane_id}'); o=$(t display -p -t =s:other '#{pane_id}')
tmux-agent report --pane "$p" --source demo --token repo=r1
tmux-agent report --pane "$o" --source demo --token repo=r2
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
tree() { tmux-agent pick-rows | sed 's/\x1b\[[0-9;]*m//g' | cut -f3; }
echo "== STEP 1"; TMUX_PANE=$p tmux-agent start --name child claude; row child
echo "== STEP 2"; tree
echo "== STEP 3"; t kill-pane -t "$p"; row child; sleep 1.5; cat "$d/notify.log"
echo "== STEP 4"; TMUX_PANE=$o tmux-agent adopt child; echo $?; row child
echo "== STEP 5"; c=$(t display -p -t =s:child '#{pane_id}'); TMUX_PANE=$o tmux-agent start --name child2 claude; TMUX_PANE=$c tmux-agent adopt child2; t kill-pane -t "$o"; row child2
echo "== STEP 6"; TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent start --name loose claude; row loose
echo "== STEP 7"; for r in r1 r2; do t new-window -d -t s: -n "${r}b" 'tmux-agent run claude'; tmux-agent report --pane "$(t display -p -t "=s:${r}b" '#{pane_id}')" --source demo --token "repo=$r"; done; tree
echo "== CLEANUP"; t kill-server; sleep 1; grep -l "XDG_STATE_HOME=$d/state" /proc/[0-9]*/environ 2>/dev/null; rm -rf "$d"
```

Output:

```
== STEP 1
%3
{"command": "sh", "rank": 4, "state": null, "reason": null, "owner": null}
== STEP 2
▾ s
  ─ r1 ───────────────────────────────
   ✳  parent

  ─ r2 ───────────────────────────────
   ✳  other

      plain                          sh
      child                          sh

== STEP 3
{"command": "sh", "rank": 4, "state": null, "reason": null, "owner": null}
cat: /tmp/tmp.ap1w3Kzkjm/notify.log: No such file or directory
== STEP 4
usage:
  tmux-agent run AGENT [ARGS...]       start an agent through the launcher
  tmux-agent start [--name NAME] [--cwd DIR] [--session NAME] [--focus] [--timeout 30s]
                   [--json] [--] AGENT [ARGS...]
                                       open a window (in the caller's session, in the
                                       background unless --focus) that runs the agent
                                       through the launcher, then a login shell; return
                                       once the agent's session started. Prints the
                                       pane, or with --json the pane, window, session
                                       and the agent's session. Exit 3: a window NAME
                                       is open already
                   [--task ID --source S [--title T]]
                                       bind the window to a task, opened if new (a
                                       window NAME open already joins it too)
  tmux-agent prompt [--wait] [--timeout D] [--json] [--raw] TARGET [TEXT]
                                       type TEXT (else stdin) into the agent in TARGET (a
                                       pane, a window name, or SESSION:WINDOW), press
                                       Enter and wait for the agent to take it as its
                                       prompt; --wait prints its answer, the text of the
                                       turn's last message, once the turn ends. Text the
                                       input box takes as a command (/, !) needs --raw.
                                       Exit 3: the agent works or waits on the user; 4: no
                                       agent runs in TARGET; 5: the turn ended without an
                                       answer; 6: the agent took no prompt, or other
                                       text; 130: interrupted
  tmux-agent read [--last N] [--json] TARGET
                                       the agent's last N answers (1), oldest first
  tmux-agent task end ID --source S [--close] [--json]
                                       forget a task; with --close, close its windows,
                                       the caller's own last. Exit 4: no such task
  tmux-agent task list [--json]        the open tasks, their windows and roles
  tmux-agent close [--json] NAME...    close every window with one of the names, in
                                       any session, the caller's own last; prints each
  tmux-agent revive AGENT SESSION      resume a session through the launcher, as a
                                       restore types it; nothing when it is gone
  tmux-agent hook AGENT                handle one hook event (JSON on stdin)
  tmux-agent statusline AGENT          as the agent's status line command: take the
                                       context window from its input (JSON on stdin);
                                       prints nothing
  tmux-agent flag STATE [--reason TEXT] [--pane ID] [--owner CMD] [--quiet] [--failed]
                                       flag a pane: needs-you, done, working or clear;
                                       --failed marks a done flag as a failure;
                                       prints the previous state when it changed
  tmux-agent report --source NAME [--text TEXT] [--token KEY=VALUE]... [--ttl DURATION]
                    [--pane ID] [--clear]
                                       set what a source says about a pane: the panel
                                       shows TEXT (else the tokens' values) on the
                                       pane's second line; --ttl drops it after that
                                       long; --clear removes the source's label
  tmux-agent seen [PANE]               done → idle; run when a pane gets focus
  tmux-agent list [--json]             every pane, flagged first
  tmux-agent jump [--pane ID]          go to the next pane that needs you, else the next done
  tmux-agent pick [CLIENT [ORIGIN]]    pick a session, window or pane with fzf; the
                                       client shows each row as the cursor reaches it;
                                       the panel runs it, ORIGIN the pane it opened from
  tmux-agent popup [CLIENT]            open the panel, a pane at the left edge that
                                       follows the client, or close it
  tmux-agent sidebar ACTION [ARGS]     the panel's moves: go CLIENT TARGET, step CLIENT
                                       +|-|N (prefix n, p, 1-9), layout CLIENT NAME|next|
                                       previous (preset layouts), close CLIENT; for the
                                       hooks: follow, keep, reload
  tmux-agent pick-rows [--fzf [--open=KEY]] [QUERY]
                                       the rows pick lists in the tree: the windows whose
                                       session or window name holds every word of QUERY;
                                       --fzf takes the query, view and width from fzf,
                                       and --open=KEY shows that row's whole name and labels
  tmux-agent pick-key KEY [ARG]        what tab, resize or place CLIENT (the cursor to its
                                       window) does in the panel, as fzf actions
  tmux-agent kill TARGET               kill a picker row's session, window or pane,
                                       unless it ends the last session
  tmux-agent rows                      one line per session, its windows' flags inline
  tmux-agent kill-session NAME         kill a session, unless it is the last one
  tmux-agent status                    render the counts into @attention_status
  tmux-agent sweep [--window ID]       drop dead flags, sessions and titles; set the
                                       window's borders
  tmux-agent borders WINDOW            borders on for a split window, off otherwise
  tmux-agent renamed WINDOW            give the window's agents its new name (the
                                       window-renamed and pane-focus-out hooks)
  tmux-agent shell-init SHELL [NAME...]  shell functions that start agents through run
  tmux-agent tmux-init                 set tmux-agent's hooks, at index [10]
  tmux-agent subagents scan            fill the records of ended subagents from each
                                       agent's own files: those from before tmux-agent
                                       kept records, and any whose end no hook told
  tmux-agent tokens [--since 7d|Nh|YYYY-MM-DD|all] [--by day|session|path|model|type|agent]
                  [--sort total|fresh|cache|output] [--path FOLDER] [--model NAME]
                  [--effort LEVEL|?] [--top N] [--flat] [--json]
                                       the tokens agents spent: fresh in (input and cache
                                       writes), cache reads, the hit rate (cache reads of
                                       all input) and output, and the model and effort
                                       with the most tokens (+ when there are others);
                                       --json has each row's models and efforts. By
                                       model, a row is one model at one effort. By
                                       session or path, a session lists under it the
                                       runs it started (claude -p), by title or folder,
                                       and its total with them; --flat gives each its
                                       own row. Days in order, other rows the most
                                       first. --path keeps what counts for FOLDER or
                                       below, --model the models whose name holds NAME,
                                       --effort what ran at LEVEL (? for unknown). It
                                       first reads what the transcripts gained
  tmux-agent tokens scan               only that read; tmux-init runs it
  tmux-agent watch AGENT PANE PID     keep the pane's flags, title, labels and context
                                       share live while process PID runs; the hooks
                                       and tmux-init start it for agents without one
  tmux-agent subagents fill AGENT SESSION TRANSCRIPT ID...
                                       the same for a few subagents of one session,
                                       waiting for their files; the hooks run it
  tmux-agent --version
2
{"command": "sh", "rank": 4, "state": null, "reason": null, "owner": null}
== STEP 5
%4
usage:
  tmux-agent run AGENT [ARGS...]       start an agent through the launcher
  tmux-agent start [--name NAME] [--cwd DIR] [--session NAME] [--focus] [--timeout 30s]
                   [--json] [--] AGENT [ARGS...]
                                       open a window (in the caller's session, in the
                                       background unless --focus) that runs the agent
                                       through the launcher, then a login shell; return
                                       once the agent's session started. Prints the
                                       pane, or with --json the pane, window, session
                                       and the agent's session. Exit 3: a window NAME
                                       is open already
                   [--task ID --source S [--title T]]
                                       bind the window to a task, opened if new (a
                                       window NAME open already joins it too)
  tmux-agent prompt [--wait] [--timeout D] [--json] [--raw] TARGET [TEXT]
                                       type TEXT (else stdin) into the agent in TARGET (a
                                       pane, a window name, or SESSION:WINDOW), press
                                       Enter and wait for the agent to take it as its
                                       prompt; --wait prints its answer, the text of the
                                       turn's last message, once the turn ends. Text the
                                       input box takes as a command (/, !) needs --raw.
                                       Exit 3: the agent works or waits on the user; 4: no
                                       agent runs in TARGET; 5: the turn ended without an
                                       answer; 6: the agent took no prompt, or other
                                       text; 130: interrupted
  tmux-agent read [--last N] [--json] TARGET
                                       the agent's last N answers (1), oldest first
  tmux-agent task end ID --source S [--close] [--json]
                                       forget a task; with --close, close its windows,
                                       the caller's own last. Exit 4: no such task
  tmux-agent task list [--json]        the open tasks, their windows and roles
  tmux-agent close [--json] NAME...    close every window with one of the names, in
                                       any session, the caller's own last; prints each
  tmux-agent revive AGENT SESSION      resume a session through the launcher, as a
                                       restore types it; nothing when it is gone
  tmux-agent hook AGENT                handle one hook event (JSON on stdin)
  tmux-agent statusline AGENT          as the agent's status line command: take the
                                       context window from its input (JSON on stdin);
                                       prints nothing
  tmux-agent flag STATE [--reason TEXT] [--pane ID] [--owner CMD] [--quiet] [--failed]
                                       flag a pane: needs-you, done, working or clear;
                                       --failed marks a done flag as a failure;
                                       prints the previous state when it changed
  tmux-agent report --source NAME [--text TEXT] [--token KEY=VALUE]... [--ttl DURATION]
                    [--pane ID] [--clear]
                                       set what a source says about a pane: the panel
                                       shows TEXT (else the tokens' values) on the
                                       pane's second line; --ttl drops it after that
                                       long; --clear removes the source's label
  tmux-agent seen [PANE]               done → idle; run when a pane gets focus
  tmux-agent list [--json]             every pane, flagged first
  tmux-agent jump [--pane ID]          go to the next pane that needs you, else the next done
  tmux-agent pick [CLIENT [ORIGIN]]    pick a session, window or pane with fzf; the
                                       client shows each row as the cursor reaches it;
                                       the panel runs it, ORIGIN the pane it opened from
  tmux-agent popup [CLIENT]            open the panel, a pane at the left edge that
                                       follows the client, or close it
  tmux-agent sidebar ACTION [ARGS]     the panel's moves: go CLIENT TARGET, step CLIENT
                                       +|-|N (prefix n, p, 1-9), layout CLIENT NAME|next|
                                       previous (preset layouts), close CLIENT; for the
                                       hooks: follow, keep, reload
  tmux-agent pick-rows [--fzf [--open=KEY]] [QUERY]
                                       the rows pick lists in the tree: the windows whose
                                       session or window name holds every word of QUERY;
                                       --fzf takes the query, view and width from fzf,
                                       and --open=KEY shows that row's whole name and labels
  tmux-agent pick-key KEY [ARG]        what tab, resize or place CLIENT (the cursor to its
                                       window) does in the panel, as fzf actions
  tmux-agent kill TARGET               kill a picker row's session, window or pane,
                                       unless it ends the last session
  tmux-agent rows                      one line per session, its windows' flags inline
  tmux-agent kill-session NAME         kill a session, unless it is the last one
  tmux-agent status                    render the counts into @attention_status
  tmux-agent sweep [--window ID]       drop dead flags, sessions and titles; set the
                                       window's borders
  tmux-agent borders WINDOW            borders on for a split window, off otherwise
  tmux-agent renamed WINDOW            give the window's agents its new name (the
                                       window-renamed and pane-focus-out hooks)
  tmux-agent shell-init SHELL [NAME...]  shell functions that start agents through run
  tmux-agent tmux-init                 set tmux-agent's hooks, at index [10]
  tmux-agent subagents scan            fill the records of ended subagents from each
                                       agent's own files: those from before tmux-agent
                                       kept records, and any whose end no hook told
  tmux-agent tokens [--since 7d|Nh|YYYY-MM-DD|all] [--by day|session|path|model|type|agent]
                  [--sort total|fresh|cache|output] [--path FOLDER] [--model NAME]
                  [--effort LEVEL|?] [--top N] [--flat] [--json]
                                       the tokens agents spent: fresh in (input and cache
                                       writes), cache reads, the hit rate (cache reads of
                                       all input) and output, and the model and effort
                                       with the most tokens (+ when there are others);
                                       --json has each row's models and efforts. By
                                       model, a row is one model at one effort. By
                                       session or path, a session lists under it the
                                       runs it started (claude -p), by title or folder,
                                       and its total with them; --flat gives each its
                                       own row. Days in order, other rows the most
                                       first. --path keeps what counts for FOLDER or
                                       below, --model the models whose name holds NAME,
                                       --effort what ran at LEVEL (? for unknown). It
                                       first reads what the transcripts gained
  tmux-agent tokens scan               only that read; tmux-init runs it
  tmux-agent watch AGENT PANE PID     keep the pane's flags, title, labels and context
                                       share live while process PID runs; the hooks
                                       and tmux-init start it for agents without one
  tmux-agent subagents fill AGENT SESSION TRANSCRIPT ID...
                                       the same for a few subagents of one session,
                                       waiting for their files; the hooks run it
  tmux-agent --version
{"command": "sh", "rank": 4, "state": null, "reason": null, "owner": null}
== STEP 6
%5
{"command": "sh", "rank": 4, "state": null, "reason": null, "owner": null}
== STEP 7
▾ s
  ─ r1 ───────────────────────────────
   ✳  r1b

  ─ r2 ───────────────────────────────
   ✳  r2b

      child2                         sh

      loose                          sh

      plain                          sh
      child                          sh

== CLEANUP
```

### Tests

One contract test per command step, in `tmux-agent/internal/contract/owner_test.go`: step 1 `TestStartOwnedRow`, 2 `TestStartOwnedTree`, 3 `TestStartOwnerEnds`, 4 `TestAdopt`, 5 `TestAdoptHandsOver`, 6 `TestStartFromShellUnowned`, 7 `TestTreePlainRule`. Each fails on its step's expected result on the smallest break of the code, undone with `git checkout` after each run (`git status` clean after):

```
$ git diff -U0 tmux-agent/internal/cli/start.go
diff --git a/tmux-agent/internal/cli/start.go b/tmux-agent/internal/cli/start.go
index 797e718..fde223c 100644
--- a/tmux-agent/internal/cli/start.go
+++ b/tmux-agent/internal/cli/start.go
@@ -138 +138 @@ func (a *app) start(args []string) int {
-	if owned {
+	if false && owned {
$ go test -race -run '^TestStartOwnedRow$' ./tmux-agent/internal/contract/
--- FAIL: TestStartOwnedRow (0.44s)
    owner_test.go:79: row = {Window:kid-a Command:claude Rank:3 State: Reason: Owner:}, want {Window:kid-a Command:claude Rank:3 State: Reason: Owner:own-a}
    launcher_test.go:295: pane:
        bash-5.3$
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
    launcher_test.go:298: processes:
            PID    PPID    PGID   TPGID STAT COMMAND
        2680722 2680721 2680722 2680722 Ss+  bash --norc --noprofile
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/contract	0.454s
FAIL
$ git checkout -- tmux-agent/internal/cli/start.go
$ git diff -U0 tmux-agent/internal/attention/panel.go
diff --git a/tmux-agent/internal/attention/panel.go b/tmux-agent/internal/attention/panel.go
index 459e6ae..5b2c766 100644
--- a/tmux-agent/internal/attention/panel.go
+++ b/tmux-agent/internal/attention/panel.go
@@ -585 +585 @@ func (c *cell) nest(depth int, glyph, mark string) {
-	if depth == 0 {
+	if depth >= 0 {
$ go test -race -run '^TestStartOwnedTree$' ./tmux-agent/internal/contract/
--- FAIL: TestStartOwnedTree (0.43s)
    owner_test.go:103: the line after own-a's is "   ✳  kid-a", want kid-a's with └ before its mark; tree:
        ▾ proj-a
           ✳  own-a
           ✳  kid-a
           ✳  mid-a
              sh                           bash
    launcher_test.go:295: pane:
        bash-5.3$
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
    launcher_test.go:298: processes:
            PID    PPID    PGID   TPGID STAT COMMAND
        2680981 2680980 2680981 2680981 Ss+  bash --norc --noprofile
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/contract	0.441s
FAIL
$ git checkout -- tmux-agent/internal/attention/panel.go
$ git diff -U0 tmux-agent/internal/agent/owner.go
diff --git a/tmux-agent/internal/agent/owner.go b/tmux-agent/internal/agent/owner.go
index 82f651c..90736cc 100644
--- a/tmux-agent/internal/agent/owner.go
+++ b/tmux-agent/internal/agent/owner.go
@@ -136 +136 @@ func (e *Env) sweepOwners(ctx context.Context) error {
-		if err := e.orphan(ctx, p); err != nil && !isGone(err) {
+		if err := error(nil); err != nil && !isGone(err) {
$ go test -race -run '^TestStartOwnerEnds$' ./tmux-agent/internal/contract/
--- FAIL: TestStartOwnerEnds (5.44s)
    owner_test.go:116: row = {Window:kid-a Command:claude Rank:3 State: Reason: Owner:own-a}, want {Window:kid-a Command:claude Rank:0 State:needs-you Reason:orphaned: own-a ended Owner:}
    owner_test.go:118: timed out after 5s waiting for a notification
    launcher_test.go:295: pane:
        bash-5.3$
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
    launcher_test.go:298: processes:
            PID    PPID    PGID   TPGID STAT COMMAND
        2681636 2681635 2681636 2681636 Ss+  bash --norc --noprofile
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/contract	5.447s
FAIL
$ git checkout -- tmux-agent/internal/agent/owner.go
$ git diff -U0 tmux-agent/internal/agent/owner.go
diff --git a/tmux-agent/internal/agent/owner.go b/tmux-agent/internal/agent/owner.go
index 82f651c..0a41a3d 100644
--- a/tmux-agent/internal/agent/owner.go
+++ b/tmux-agent/internal/agent/owner.go
@@ -188 +188 @@ func (e *Env) Adopt(ctx context.Context, owner, pane string) error {
-	return e.Core.Clear(ctx, pane)
+	return nil
$ go test -race -run '^TestAdopt$' ./tmux-agent/internal/contract/
--- FAIL: TestAdopt (0.76s)
    owner_test.go:137: row = {Window:kid-a Command:claude Rank:0 State:needs-you Reason:orphaned: own-a ended Owner:own-b}, want {Window:kid-a Command:claude Rank:3 State: Reason: Owner:own-b}
    launcher_test.go:295: pane:
        bash-5.3$
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
    launcher_test.go:298: processes:
            PID    PPID    PGID   TPGID STAT COMMAND
        2682295 2682294 2682295 2682295 Ss+  bash --norc --noprofile
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/contract	0.773s
FAIL
$ git checkout -- tmux-agent/internal/agent/owner.go
$ git diff -U0 tmux-agent/internal/agent/owner.go
diff --git a/tmux-agent/internal/agent/owner.go b/tmux-agent/internal/agent/owner.go
index 82f651c..0a13a57 100644
--- a/tmux-agent/internal/agent/owner.go
+++ b/tmux-agent/internal/agent/owner.go
@@ -181 +181 @@ func (e *Env) Adopt(ctx context.Context, owner, pane string) error {
-	if err := e.optsOf(ctx, pane, map[string]string{attention.OptOwner: o.id, attention.OptOwnerName: o.window}); err != nil {
+	if err := e.optsOf(ctx, pane, map[string]string{attention.OptOwnerName: o.window}); err != nil {
$ go test -race -run '^TestAdoptHandsOver$' ./tmux-agent/internal/contract/
--- FAIL: TestAdoptHandsOver (0.77s)
    owner_test.go:154: row = {Window:kid-b Command:claude Rank:0 State:needs-you Reason:orphaned: kid-a ended Owner:}, want {Window:kid-b Command:claude Rank:3 State: Reason: Owner:kid-a}
    launcher_test.go:295: pane:
        bash-5.3$
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
    launcher_test.go:298: processes:
            PID    PPID    PGID   TPGID STAT COMMAND
        2682710 2682709 2682710 2682710 Ss+  bash --norc --noprofile
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/contract	0.783s
FAIL
$ git checkout -- tmux-agent/internal/agent/owner.go
$ git diff -U0 tmux-agent/internal/agent/owner.go
diff --git a/tmux-agent/internal/agent/owner.go b/tmux-agent/internal/agent/owner.go
index 82f651c..0b746ed 100644
--- a/tmux-agent/internal/agent/owner.go
+++ b/tmux-agent/internal/agent/owner.go
@@ -85 +85 @@ func (e *Env) OwnerFor(ctx context.Context, pane string) (opts map[string]string
-	if !found || tree == nil || !e.runsAgent(p, tree) {
+	if !found || tree == nil {
$ go test -race -run '^TestStartFromShellUnowned$' ./tmux-agent/internal/contract/
--- FAIL: TestStartFromShellUnowned (0.39s)
    owner_test.go:164: row = {Window:kid-a Command:claude Rank:0 State:needs-you Reason:orphaned: sh ended Owner:}, want {Window:kid-a Command:claude Rank:3 State: Reason: Owner:}
    launcher_test.go:295: pane:
        bash-5.3$
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
    launcher_test.go:298: processes:
            PID    PPID    PGID   TPGID STAT COMMAND
        2683227 2683226 2683227 2683227 Ss+  bash --norc --noprofile
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/contract	0.398s
FAIL
$ git checkout -- tmux-agent/internal/agent/owner.go
$ git diff -U0 tmux-agent/internal/attention/panel.go
diff --git a/tmux-agent/internal/attention/panel.go b/tmux-agent/internal/attention/panel.go
index 459e6ae..b7029f4 100644
--- a/tmux-agent/internal/attention/panel.go
+++ b/tmux-agent/internal/attention/panel.go
@@ -385 +385 @@ func renderTree(rows []Row, sessions []string, p Panel) []PickRow {
-		if len(plain) > 0 && slices.ContainsFunc(groups, func(g repoGroup[*entry]) bool { return g.rule }) {
+		if false && len(plain) > 0 && slices.ContainsFunc(groups, func(g repoGroup[*entry]) bool { return g.rule }) {
$ go test -race -run '^TestTreePlainRule$' ./tmux-agent/internal/contract/
--- FAIL: TestTreePlainRule (0.33s)
    owner_test.go:187: no line of only ─ between rep-b's row and sh's in
        ▾ proj-a
          ─ repo-a ───────────────────────────
           ✳  rep-a
        
          ─ repo-b ───────────────────────────
           ✳  rep-b
        
              sh                           bash
    launcher_test.go:295: pane:
        bash-5.3$
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
        
    launcher_test.go:298: processes:
            PID    PPID    PGID   TPGID STAT COMMAND
        2683474 2683473 2683474 2683474 Ss+  bash --norc --noprofile
FAIL
FAIL	github.com/influento/tmux-plugins/tmux-agent/internal/contract	0.345s
FAIL
$ git checkout -- tmux-agent/internal/attention/panel.go
```

### Decisions for cases no step covers

- Step 3's notification comes from the notifier, which waits 1 s before it looks (existing behaviour, as for every flag): `cat "$d/notify.log"` shows the line from 1 s after the `row child`.
- `start`'s window runs `tmux-agent run --then-shell SHELL` as its first process: the launcher becomes a login shell after the run, as the `sh` wrapper did (`TestStartReady/a_shell_stays_after_the_agent` still passes; D6 shows `zsh` in the pane after the run).
- adopt: the caller's own pane is exit 2 (as prompt); a caller's pane where no agent runs is exit 1; a target where no agent runs is exit 4 (as prompt); a target that owns the caller, through any number of owners, is exit 1 and changes nothing.
- The owner's window renamed: the orphan's reason names the new name.
- The owner's agent exits while its pane stays (a start window back at its shell): the owned agent is flagged the same way.
- An owner in another session: list names the owner; the tree shows the agent in its own session, with no `└`.
- An orphaned agent's flag is a needs-you of the main agent: its next prompt ends it, as for any needs-you flag (no code of its own).

The check's setup, then these lines, run with `bash decisions.sh` in the worktree after `make build`:

```
sleep 1; q=$(t display -p -t =s:plain '#{pane_id}')
TMUX_PANE=$p tmux-agent start --name child claude >/dev/null; row child; c=$(t display -p -t =s:child '#{pane_id}')
echo "== D1 adopt of the caller's own pane"; TMUX_PANE=$o tmux-agent adopt other; echo "exit $?"
echo "== D2 adopt from a pane where no agent runs"; TMUX_PANE=$q tmux-agent adopt child; echo "exit $?"; row child
echo "== D3 adopt of a window where no agent runs"; TMUX_PANE=$o tmux-agent adopt plain; echo "exit $?"
echo "== D4 adopt of the caller's own owner"; TMUX_PANE=$c tmux-agent adopt parent; echo "exit $?"; row child
echo "== D5 the owner's window renamed, then closed"; t rename-window -t =s:parent boss; tmux-agent list >/dev/null; row child; t kill-pane -t "$p"; row child
echo "== D6 the owner's agent exits, its pane stays"; TMUX_PANE=$c tmux-agent start --name grand claude >/dev/null; row grand
cp=$(t display -p -t "$c" '#{pane_pid}'); ag=$(ps -o pid= --ppid "$cp"); kill $(ps -o pid= --ppid $ag) $ag; sleep 1
t display -p -t "$c" '#{pane_current_command} #{pane_dead}'; row grand
echo "== D7 an owner in another session: the tree shows the agent in its own session"
t new -d -s s2 -n boss2 'tmux-agent run claude'; sleep 1; b=$(t display -p -t =s2:boss2 '#{pane_id}'); TMUX_PANE=$b tmux-agent start --session s --name far claude >/dev/null; row far; tree | grep -n "far\|boss2\|^▸\|^▾"
echo "== CLEANUP"; t kill-server; sleep 1; grep -l "XDG_STATE_HOME=$d/state" /proc/[0-9]*/environ 2>/dev/null; rm -rf "$d"
```

Output:

```
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D1 adopt of the caller's own pane
tmux-agent adopt: %1 is the caller's own pane
exit 2
== D2 adopt from a pane where no agent runs
tmux-agent adopt: no agent runs in the caller's pane %2
exit 1
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D3 adopt of a window where no agent runs
tmux-agent adopt: no agent in plain
exit 4
== D4 adopt of the caller's own owner
tmux-agent adopt: parent owns the caller's pane, so the caller cannot own it
exit 1
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D5 the owner's window renamed, then closed
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
== D6 the owner's agent exits, its pane stays
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}
zsh 0
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: child ended", "owner": null}
== D7 an owner in another session: the tree shows the agent in its own session
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss2"}
1:▸ s
6:   ✳  far
13:▾ s2
14:   ✳  boss2
== CLEANUP
```

### Review 1 findings, fixed

1. An adopted orphan lost the question it waited on: adopt now brings back the agent's own flag (needs-you or working, quiet), else clears. 2. The by-state view named no owner on a task's row: it now does, for task rows as for pane rows.

Both findings' commands as one script, `bash findings.sh` in the worktree after `make build` (a stub claude that asks a permission on SIGUSR1):

```
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'STUB'
#!/bin/bash
sid=$(cat /proc/sys/kernel/random/uuid)
hook() { printf '{"hook_event_name":"%s","session_id":"%s","cwd":"%s"%s}' "$1" "$sid" "$PWD" "${2-}" | tmux-agent hook claude; }
ask() { hook UserPromptSubmit ',"prompt":"deploy"'; hook PermissionRequest ',"tool_name":"Bash","tool_input":{"command":"make deploy"}'; }
trap ask USR1
echo $$ >"$STUB_DIR/$(basename "$(dirname "$PWD")")-pid" 2>/dev/null
hook SessionStart ',"source":"startup"'
while :; do sleep 1 & wait $!; done
STUB
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
t -f /dev/null new -d -s s -n parent 'tmux-agent run claude'; t new-window -d -t s: -n other 'tmux-agent run claude'
sleep 1
p=$(t display -p -t =s:parent '#{pane_id}'); o=$(t display -p -t =s:other '#{pane_id}')
echo "== FINDING 1"
TMUX_PANE=$p tmux-agent start --name child claude >/dev/null
c=$(t display -p -t =s:child '#{pane_id}'); kill -USR1 "$(ps -o pid= --ppid "$(t display -p -t "$c" '#{pane_pid}')")"; sleep 1
echo "== child asks permission"; row child
t kill-pane -t "$p"; echo "== owner ended"; row child
TMUX_PANE=$o tmux-agent adopt child; echo "adopt exit $?"
echo "== adopted, agent still waits on permission"; row child
echo "== FINDING 2"
TMUX_PANE=$o tmux-agent start --name tchild --task T1 --source wb --title "Task one" claude >/dev/null
TMUX_PANE=$o tmux-agent start --name pchild claude >/dev/null
row tchild
echo "== state view"
FZF_HEADER_LABEL=state tmux-agent pick-rows --fzf | tr '\0' '\n' | sed 's/\x1b\[[0-9;]*m//g' | grep -v '^$' | cut -f1-3 | tr '\t' '|'
echo "== CLEANUP"; t kill-server; sleep 1; grep -l "XDG_STATE_HOME=$d/state" /proc/[0-9]*/environ 2>/dev/null; rm -rf "$d"
```

Before the fix (5dc0483):

```
== FINDING 1
== child asks permission
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": "parent"}
== owner ended
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
adopt exit 0
== adopted, agent still waits on permission
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}
== FINDING 2
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}
== state view
IDLE|| IDLE · 4
|=s:0.0|   ✳  Task one
      ⎇ f-agents-that-start-agents-rec…|=s:0|
|=s:1.0|   ✳  other
      ⎇ f-agents-that-start-agents-rec…|=s:1.0|
|=s:2.0|   ✳  child                        2s
      ← other · ⎇ f-agents-that-start-…|=s:2.0|
|=s:3.0|   ✳  pchild
      ← other · ⎇ f-agents-that-start-…|=s:3.0|
== CLEANUP
```

After the fix:

```
== FINDING 1
== child asks permission
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": "parent"}
== owner ended
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
adopt exit 0
== adopted, agent still waits on permission
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": "other"}
== FINDING 2
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}
== state view
NEEDS YOU|| NEEDS YOU · 1
|=s:2.0| ? ✳  child                        2s
      ← other · ⎇ f-agents-that-start-…|=s:2.0|
IDLE|| IDLE · 3
|=s:0.0|   ✳  Task one
      ← other · ⎇ f-agents-that-start-…|=s:0|
|=s:1.0|   ✳  other
      ⎇ f-agents-that-start-agents-rec…|=s:1.0|
|=s:3.0|   ✳  pchild
      ← other · ⎇ f-agents-that-start-…|=s:3.0|
== CLEANUP
```

Same fault elsewhere: adopt is the only code that takes an orphan flag back; the tree places task rows under their owner already (`ownedEntries` covers items), and `list --json` names the owner on every row.

### Review 2 finding, fixed

Review 2 of c056de1 could not drive fzf (the by-state view: user step 8) and found one bug: closing a start window while its agent ran (`close`, kill-window, ctrl-x) ran the user's login profile once per window, since the launcher became the login shell after the hangup. Asked how to go on, 2026-11-29, the user chose: "Fix it, then re-review (Recommended)".

Fix: the launcher becomes the login shell only when no SIGHUP ended the run; a SIGHUP makes it die as before. A SIGTERM to the launcher alone still leaves a login shell, as main's wrapper did.

The finding's command as a script, `bash hangup.sh` in the worktree after `make build` (`default-shell` zsh, a `.zprofile` that logs each run):

```
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'STUB'
#!/bin/sh
printf '{"hook_event_name":"SessionStart","source":"startup","session_id":"%s","cwd":"%s"}' \
  "$(cat /proc/sys/kernel/random/uuid)" "$PWD" | tmux-agent hook claude
sleep 86400
STUB
chmod +x "$d/stub/claude"
printf 'print "profile ran $$" >> %s/profile.log\n' "$d" > "$d/.zprofile"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
t -f /dev/null new -d -s s -n plain 'sh'; t set -g default-shell /usr/bin/zsh
pl=$(t display -p -t =s:plain '#{pane_id}')
for how in close kill-window; do
  TMUX_PANE=$pl tmux-agent start --name a1 claude >/dev/null
  echo "== $how: launcher pid $(t display -p -t =s:a1 '#{pane_pid}')"
  if [ $how = close ]; then TMUX_PANE=$pl tmux-agent close a1; else t kill-window -t =s:a1; fi
  sleep 2; echo "profile.log:"; cat "$d/profile.log" 2>/dev/null; : > "$d/profile.log"
done
echo "== a run that ends by itself still leaves a login shell"
TMUX_PANE=$pl tmux-agent start --name a2 claude >/dev/null
lp=$(t display -p -t =s:a2 '#{pane_pid}'); ag=$(ps -o pid= --ppid "$lp"); kill $(ps -o pid= --ppid $ag); sleep 2
t display -p -t =s:a2 '#{pane_current_command} pid #{pane_pid}'; echo "profile.log:"; cat "$d/profile.log"
echo "== SIGTERM to the launcher alone still leaves a login shell"; : > "$d/profile.log"
TMUX_PANE=$pl tmux-agent start --name a3 claude >/dev/null
lp=$(t display -p -t =s:a3 '#{pane_pid}'); kill -TERM "$lp"; sleep 2
t display -p -t =s:a3 '#{pane_current_command} pid #{pane_pid}'; echo "profile.log:"; cat "$d/profile.log"
echo "== CLEANUP"; t kill-server; sleep 1; grep -l "XDG_STATE_HOME=$d/state" /proc/[0-9]*/environ 2>/dev/null; rm -rf "$d"
```

Before the fix (c056de1; the script had no SIGTERM case yet):

```
== close: launcher pid 1888675
@1 a1
profile.log:
profile ran 1888675
== kill-window: launcher pid 1889311
profile.log:
profile ran 1889311
== a run that ends by itself still leaves a login shell
zsh pid 1889677
profile.log:
profile ran 1889677
== CLEANUP
/proc/1889744/environ
/proc/1889856/environ
```

After the fix:

```
== close: launcher pid 1899346
@1 a1
profile.log:
== kill-window: launcher pid 1900026
profile.log:
== a run that ends by itself still leaves a login shell
zsh pid 1900292
profile.log:
profile ran 1900292
== SIGTERM to the launcher alone still leaves a login shell
zsh pid 1900615
profile.log:
profile ran 1900615
== CLEANUP
/proc/1900362/environ
/proc/1900520/environ
```

Same fault elsewhere: ThenShell is set only by `run --then-shell`, which only start's window uses; revive's runs never exec a shell.

### Review 3 finding, fixed

Review 3 of 423f593 could not drive the panel in fzf (user step 8) and found one bug: an owner's window closed (`close`, kill-window, the panel's kill) left its agent unflagged until the next seen or status, since no hook sweeps after a window closes and the launcher's end skipped its check once its pane was gone. Asked how to fix it, 2026-11-29, the user chose: "Launcher checks at its end (Recommended)".

Fix: the launcher's end looks for orphans in every case, its pane gone too.

The finding's command as a script, `bash closewin.sh` in the worktree after `make build` (the check's setup, then):

```
tmux-agent tmux-init
t new-window -d -t s: -n boss 'tmux-agent run claude'; sleep 1
for how in close kill-window kill; do
  TMUX_PANE=$(t display -p -t =s:boss '#{pane_id}') tmux-agent start --name "kid-$how" claude >/dev/null
  echo "== $how of boss, kid-$how's owner"
  case $how in
    close) TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent close boss ;;
    kill-window) t kill-window -t =s:boss ;;
    kill) TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent kill =s:boss ;;
  esac
  sleep 3; t list-panes -a -F '#{window_name} flag=#{@attention} reason=#{@attention_reason} owner=#{@agent_owner_name}' | grep "^kid-$how "
  echo "notify:"; grep "kid-$how" "$d/notify.log"
  t new-window -d -t s: -n boss 'tmux-agent run claude'; sleep 1
done
echo "== CLEANUP"; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (423f593):

```
== close of boss, kid-close's owner
@3 boss
kid-close flag= reason= owner=boss
notify:
grep: /tmp/tmp.0XvarU8H1f/notify.log: No such file or directory
== kill-window of boss, kid-kill-window's owner
kid-kill-window flag= reason= owner=boss
notify:
grep: /tmp/tmp.0XvarU8H1f/notify.log: No such file or directory
== kill of boss, kid-kill's owner
kid-kill flag= reason= owner=boss
notify:
grep: /tmp/tmp.0XvarU8H1f/notify.log: No such file or directory
== CLEANUP
```

After the fix:

```
== close of boss, kid-close's owner
@3 boss
kid-close flag=needs-you reason=orphaned: boss ended owner=
notify:
-a tmux kid-close needs you orphaned: boss ended
== kill-window of boss, kid-kill-window's owner
kid-kill-window flag=needs-you reason=orphaned: boss ended owner=
notify:
-a tmux kid-kill-window needs you orphaned: boss ended
== kill of boss, kid-kill's owner
kid-kill flag=needs-you reason=orphaned: boss ended owner=
notify:
-a tmux kid-kill-window needs you orphaned: boss ended
-a tmux kid-kill needs you orphaned: boss ended
== CLEANUP
```

Same fault elsewhere: `tmux-agent watch`, for agents outside the launcher, ends without this check; the user chose the launcher only, and the sweep still catches those.

### Review 4 finding, fixed

Review 4 of 0b0e5c0 could not drive the panel in fzf (user step 8) and found one bug: an owner that ended while its agent worked on a `prompt --wait` replaced the working flag with the orphan flag, so the wait exited 3 and lost the answer. Asked what should happen, 2026-11-29, the user chose: "Flag it after its turn (Recommended)".

Fix: a working orphan keeps its flag and loses its owner at once; the core sets the orphan flag when the working flag ends, after the end's own flag (which signals the wait). Adopt before then drops the pending flag; the launcher's end and a new run drop it too.

The finding's command as a script, `bash midturn.sh` in the worktree after `make build` (a stub claude that answers each line after 4 s):

```
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'STUB'
#!/bin/bash
sid=$(cat /proc/sys/kernel/random/uuid); tr=$PWD/.$sid.jsonl; : > "$tr"
hook() { printf '{"hook_event_name":"%s","session_id":"%s","transcript_path":"%s","cwd":"%s"%s}' "$1" "$sid" "$tr" "$PWD" "${2-}" | tmux-agent hook claude; }
hook SessionStart ',"source":"startup"'
while IFS= read -r line; do
  hook UserPromptSubmit ",\"prompt\":\"$line\""
  sleep 4
  printf '{"type":"assistant","timestamp":"%s","message":{"id":"msg_1","stop_reason":"end_turn","content":[{"type":"text","text":"the job is done"}]}}\n' "$(date -u +%Y-%m-%dT%H:%M:%S.%3NZ)" >> "$tr"
  hook Stop
done
STUB
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
raw() { t list-panes -a -F '#{window_name} cmd=#{pane_current_command} flag=#{@attention} reason=#{@attention_reason} owner=#{@agent_owner_name}' | grep "^$1 "; }
cd "$d"
t -f /dev/null new -d -s s -n plain 'sh'
t new-window -d -t s: -n boss 'tmux-agent run claude'
t new-window -d -t s: -n asker 'tmux-agent run claude'; sleep 1
b=$(t display -p -t =s:boss '#{pane_id}'); a=$(t display -p -t =s:asker '#{pane_id}')
TMUX_PANE=$b tmux-agent start --name kid claude >/dev/null
echo "== asker prompts kid and waits; boss's agent ends mid-turn"
( TMUX_PANE=$a tmux-agent prompt --wait kid "do the long job"; echo "prompt exit $?" ) &
sleep 2; raw kid
lp=$(t display -p -t =s:boss '#{pane_pid}'); ag=$(ps -o pid= --ppid "$lp"); kill $ag
sleep 1; raw kid
wait; sleep 0.5; raw kid
sleep 1.5; echo "notify:"; grep kid "$d/notify.log"
echo "== CLEANUP"; cd /; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (0b0e5c0):

```
== asker prompts kid and waits; boss's agent ends mid-turn
kid cmd=claude flag=working reason= owner=boss
tmux-agent prompt: kid waits on the user: orphaned: boss ended
prompt exit 3
kid cmd=claude flag=needs-you reason=orphaned: boss ended owner=
kid cmd=claude flag=needs-you reason=orphaned: boss ended owner=
notify:
-a tmux kid needs you orphaned: boss ended
== CLEANUP
```

After the fix:

```
== asker prompts kid and waits; boss's agent ends mid-turn
kid cmd=claude flag=working reason= owner=boss
kid cmd=claude flag=working reason= owner=
the job is done
prompt exit 0
kid cmd=claude flag=needs-you reason=orphaned: boss ended owner=
notify:
-a tmux kid needs you orphaned: boss ended
== CLEANUP
```

Same fault elsewhere: the orphan flag is the only flag tmux-agent sets on a pane for another pane's sake; every other needs-you comes from the pane's own agent.

### Review 5 finding, fixed

Review 5 of 924ca9c could not drive the panel in fzf (user step 8) and found one bug: a sweep (`list`, `seen`, `status`) while `start` started the new agent dropped its owner for good, since the sweep dropped the owner of an owned pane where no agent process ran yet. Asked how to fix it, 2026-11-29, the user chose: "Sweep leaves it; launcher clears (Recommended)".

Fix: the sweep neither drops nor flags an owned pane where no agent runs; the launcher's end (and the sweep's end of a session gone without a word) drops the pane's owner; `list` names an owner only on an agent's row. Also, a pane counts as an agent's when its launcher (`@agent_run`, a live tmux-agent process) runs, so an owner whose agent is about to start is one: while fixing, a run of the check script gave step 1 `"owner": null`, because step 1's `start` ran before the parent's stub agent existed (two reruns passed; one listed no process under the parent's launcher at step 1). That run's output:

```
== STEP 1
%3
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
```

(the rest of that run followed from it: step 3 `owner": null` and no flag.) After the fix the check script gave each step's expected output again.

The finding's command as a script, `bash race.sh` in the worktree after `make build` (the check's setup, then):

```
sleep 1
for i in 1 2 3; do
  ( while :; do tmux-agent list >/dev/null 2>&1; done ) & lp=$!
  TMUX_PANE=$p tmux-agent start --name "kid$i" claude >/dev/null
  kill $lp; wait $lp 2>/dev/null
  echo "== start $i with a list loop running"; row "kid$i"
done
t kill-pane -t "$p"; echo "== parent's agent ends"; for i in 1 2 3; do row "kid$i"; done
echo "== CLEANUP"; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (924ca9c, formatted):

```
== start 1 with a list loop running
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
== start 2 with a list loop running
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
== start 3 with a list loop running
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
== parent's agent ends
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
== CLEANUP
```

After the fix:

```
== start 1 with a list loop running
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== start 2 with a list loop running
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== start 3 with a list loop running
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== parent's agent ends
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
== CLEANUP
```

Same fault elsewhere: `OwnerFor` (start) and `Adopt` read whether an agent runs the same way, through `runsAgent`, now with the launcher counted.

### Review 6 finding, fixed

Review 6 of ee7c230 drove the panel through fzf on an attached client (tree, by-state view, arrow moves); only how it looks is left to user step 8. It found one bug in two forms: an agent waiting on the user when its owner ended got the orphan reason in place of its question, with no notification, and lost it at the turn's end; an agent orphaned while working got the orphan flag at its next permission request, whose notification then named no tool. Asked what should happen, 2026-11-29, the user chose: "Wait for the turn's end (Recommended)".

Fix: a busy agent (working or needs-you) keeps its own flags; the core sets the pending orphan flag when the turn ends (the flag set to done, or cleared), not at a question. Adopt now only takes back the orphan flag or the pending one: the restore of the agent's own flag from review 1's fix is gone, as a question is no longer replaced (review 1's finding 1 command, rerun below, still shows the permission after adopt).

The finding's command as a script, `bash busy.sh` in the worktree after `make build` (a stub claude driven through a fifo; a 1.5 s pause after kid2's permission request, past the notifier's 1 s wait):

```
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run" "$d/fifo"
cat >"$d/stub/claude" <<'STUB'
#!/bin/bash
sid=$(cat /proc/sys/kernel/random/uuid); tr=$PWD/.$sid.jsonl; : > "$tr"
name=$(tmux display -p -t "$TMUX_PANE" '#{window_name}'); f=$STUB_FIFOS/$name; mkfifo "$f"
hook() { printf '{"hook_event_name":"%s","session_id":"%s","transcript_path":"%s","cwd":"%s"%s}' "$1" "$sid" "$tr" "$PWD" "${2-}" | tmux-agent hook claude; }
hook SessionStart ',"source":"startup"'
while :; do
  while read -r cmd; do
    case $cmd in
      prompt) hook UserPromptSubmit ',"prompt":"deploy it"' ;;
      perm) hook PermissionRequest ',"tool_name":"Bash","tool_input":{"command":"make deploy"}' ;;
      post) hook PostToolUse ',"tool_name":"Bash","tool_input":{"command":"make deploy"}' ;;
      stop) printf '{"type":"assistant","timestamp":"%s","message":{"id":"msg_%s","stop_reason":"end_turn","content":[{"type":"text","text":"deployed"}]}}\n' "$(date -u +%Y-%m-%dT%H:%M:%S.%3NZ)" "$RANDOM" >> "$tr"; hook Stop ;;
    esac
  done < "$f"
done
STUB
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0 STUB_FIFOS=$d/fifo
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
say() { until [ -p "$d/fifo/$1" ]; do sleep 0.1; done; echo "$2" > "$d/fifo/$1"; sleep 0.5; }
endagent() { lp=$(t display -p -t "=s:$1" '#{pane_pid}'); kill $(ps -o pid= --ppid "$lp"); sleep 1; }
cd "$d"
t -f /dev/null new -d -s s -n plain 'sh'; t set-environment -g STUB_FIFOS "$d/fifo"
t new-window -d -t s: -n boss 'tmux-agent run claude'; t new-window -d -t s: -n boss2 'tmux-agent run claude'; sleep 1
TMUX_PANE=$(t display -p -t =s:boss '#{pane_id}') tmux-agent start --name kid claude >/dev/null
TMUX_PANE=$(t display -p -t =s:boss2 '#{pane_id}') tmux-agent start --name kid2 claude >/dev/null
echo "######## P1: kid waits on a permission when boss's agent ends"
say kid prompt; say kid perm; row kid
echo "-- boss's agent ended"; endagent boss; row kid
echo "-- the user answers the permission; the turn ends"; say kid post; say kid stop; row kid
echo "######## P2: kid2 works when boss2's agent ends, then asks a permission"
say kid2 prompt; row kid2
echo "-- boss2's agent ended"; endagent boss2; row kid2
echo "-- kid2 asks"; say kid2 perm; sleep 1.5; row kid2
echo "-- the user answers the permission; the turn ends"; say kid2 post; say kid2 stop; row kid2
sleep 1.5; echo "######## notify.log:"; cat "$d/notify.log"
echo "== CLEANUP"; cd /; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (ee7c230):

```
######## P1: kid waits on a permission when boss's agent ends
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": "boss"}
-- boss's agent ended
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
-- the user answers the permission; the turn ends
{"command": "claude", "rank": 1, "state": "done", "reason": "turn ended", "owner": null}
######## P2: kid2 works when boss2's agent ends, then asks a permission
{"command": "claude", "rank": 2, "state": "working", "reason": null, "owner": "boss2"}
-- boss2's agent ended
{"command": "claude", "rank": 2, "state": "working", "reason": null, "owner": null}
-- kid2 asks
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss2 ended", "owner": null}
-- the user answers the permission; the turn ends
{"command": "claude", "rank": 1, "state": "done", "reason": "turn ended", "owner": null}
######## notify.log:
--help
-a tmux kid needs you orphaned: boss ended
--help
-a tmux kid is done turn ended
--help
-a tmux kid2 needs you orphaned: boss2 ended
--help
-a tmux kid2 is done turn ended
== CLEANUP
```

After the fix:

```
######## P1: kid waits on a permission when boss's agent ends
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": "boss"}
-- boss's agent ended
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": null}
-- the user answers the permission; the turn ends
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
######## P2: kid2 works when boss2's agent ends, then asks a permission
{"command": "claude", "rank": 2, "state": "working", "reason": null, "owner": "boss2"}
-- boss2's agent ended
{"command": "claude", "rank": 2, "state": "working", "reason": null, "owner": null}
-- kid2 asks
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": null}
-- the user answers the permission; the turn ends
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss2 ended", "owner": null}
######## notify.log:
--help
-a tmux kid needs you Bash(make deploy)
--help
-a tmux kid needs you orphaned: boss ended
--help
-a tmux kid2 needs you Bash(make deploy)
--help
-a tmux kid2 needs you orphaned: boss2 ended
== CLEANUP
```

Review 1's finding 1 and review 4's finding, rerun after this fix (`bash findings.sh`, `bash midturn.sh`):

```
== FINDING 1
== child asks permission
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": "parent"}
== owner ended
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": null}
adopt exit 0
== adopted, agent still waits on permission
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": "other"}
== FINDING 2
== asker prompts kid and waits; boss's agent ends mid-turn
kid cmd=claude flag=working reason= owner=boss
kid cmd=claude flag=working reason= owner=
the job is done
prompt exit 0
kid cmd=claude flag=needs-you reason=orphaned: boss ended owner=
notify:
-a tmux kid needs you orphaned: boss ended
== CLEANUP
```

Same fault elsewhere: the orphan flag is the only flag set on a pane for another pane's sake.

Observed while rerunning the check script after this fix: one run's step 7 showed `r1b` and `r2b` with command `tmux` (not agents, so no repository groups and no rule line), as step 7 lists the tree a few milliseconds after it opens those windows, before tmux's forked child started their program; a sample of a new window's command (`sample.sh`: 40 looks, 50 ms apart, from its creation) showed `claude` from the first look. That run's step 7:

```
== STEP 7
▾ s
   ✳  loose
 ? ✳  child                        0s
  └✳  child2
      plain                          sh
      r1b                          tmux
      r2b                          tmux
== CLEANUP
```

### Review 7 finding, fixed

Review 7 of 792b1bd found: an owner agent typed as plain `claude` into a shell (no launcher) that quits leaves its started agents unflagged until the next seen, status, sweep or list. This was what the user accepted under review 3; asked again, as the review says the user's own sessions run that way, 2026-11-29, the user chose: "Watcher checks at its end (Recommended)".

Fix: `tmux-agent watch`, which follows an agent outside the launcher, looks for orphans when its agent exits, as the launcher's end does.

The finding's command as a script, `bash typed.sh` in the worktree after `make build`. It unsets `TMUX_AGENT_RUN` first: run from a shell inside an agent, the variable reached the private server's panes, and every hook of the typed `claude` counted as nested, so no watcher started (the first runs here showed that):

```
unset TMUX_AGENT_RUN TMUX_PANE
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'STUB'
#!/bin/bash
sid=$(cat /proc/sys/kernel/random/uuid)
hook() { printf '{"hook_event_name":"%s","session_id":"%s","cwd":"%s"%s}' "$1" "$sid" "$PWD" "${2-}" | tmux-agent hook claude; }
hook SessionStart ',"source":"startup"'
while IFS= read -r line; do
  [ "$line" = q ] && { hook SessionEnd ',"reason":"prompt_input_exit"'; exit 0; }
done
sleep 86400
STUB
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
raw() { t list-panes -a -F '#{window_name} cmd=#{pane_current_command} flag=#{@attention} reason=#{@attention_reason} owner=#{@agent_owner_name}' | grep -E "^(boss|kid) "; }
cd "$d"
t -f /dev/null new -d -s s -n plain 'sh'; tmux-agent tmux-init
t new-window -d -t s: -n boss sh; b=$(t display -p -t =s:boss '#{pane_id}'); sleep 0.5
t send-keys -t "$b" claude Enter; sleep 1.5
TMUX_PANE=$b tmux-agent start --name kid claude; raw
echo "== the user quits boss's claude (it sends SessionEnd and exits)"
t send-keys -t "$b" q Enter; sleep 3; raw; echo "notify.log:"; cat "$d/notify.log" 2>/dev/null
echo "== CLEANUP"; cd /; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (792b1bd):

```
%2
boss cmd=bash flag= reason= owner=
kid cmd=claude flag= reason= owner=boss
== the user quits boss's claude (it sends SessionEnd and exits)
boss cmd=sh flag= reason= owner=
kid cmd=claude flag= reason= owner=boss
notify.log:
== CLEANUP
```

After the fix:

```
%2
boss cmd=bash flag= reason= owner=
kid cmd=claude flag= reason= owner=boss
== the user quits boss's claude (it sends SessionEnd and exits)
boss cmd=sh flag= reason= owner=
kid cmd=claude flag=needs-you reason=orphaned: boss ended owner=
notify.log:
--help
-a tmux kid needs you orphaned: boss ended
== CLEANUP
```

Same fault elsewhere: the launcher's end and the watcher's end are the two places an agent's end is seen at once; both look now.

### Review 8 finding, fixed

Review 8 of 25c56dc found: an owner's window renamed, then its agent exits or the window closes before any sweep, gave an orphan reason with the old name (the decision says the new one). Asked how to fix it, 2026-11-29, the user chose: "Refresh on rename (Recommended)".

Fix: the window-renamed hook (`renamed`) writes the owner's new window name on the agents it owns; the sweep still does too (no hooks run in the check's setup); an owner pane still there gives its name at the orphan.

The finding's command as a script, `bash rename.sh` in the worktree after `make build` (the check's stub and `row`, tmux-init hooks, owners run with `--then-shell`):

```
unset TMUX_AGENT_RUN TMUX_PANE
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'EOF'
#!/bin/sh
printf '{"hook_event_name":"SessionStart","source":"startup","session_id":"%s","cwd":"%s"}' \
  "$(cat /proc/sys/kernel/random/uuid)" "$PWD" | tmux-agent hook claude
sleep 86400
EOF
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
tree() { tmux-agent pick-rows | sed 's/\x1b\[[0-9;]*m//g' | cut -f3; }
t -f /dev/null new -d -s s -n plain sh; tmux-agent tmux-init
for how in exits kill-window; do
  t new-window -d -t s: -n "own-$how" 'tmux-agent run --then-shell /bin/sh claude'; sleep 1
  p=$(t display -p -t "=s:own-$how" '#{pane_id}')
  TMUX_PANE=$p tmux-agent start --name "kid-$how" claude >/dev/null; row "kid-$how"
  t rename-window -t "$p" "boss-$how"; echo "-- owner's window: $(t display -p -t "$p" '#{window_name}')"
  if [ $how = exits ]; then
    sleep 1; lp=$(t display -p -t "$p" '#{pane_pid}'); kill $(ps -o pid= --ppid "$(ps -o pid= --ppid "$lp")") $(ps -o pid= --ppid "$lp"); sleep 2
    echo "-- owner's window still open: $(t display -p -t "$p" '#{window_name} #{pane_current_command}')"
  else
    t kill-window -t "$p"; sleep 2
  fi
  row "kid-$how"
done
echo "== CLEANUP"; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (25c56dc):

```
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-exits"}
-- owner's window: boss-exits
-- owner's window still open: boss-exits sh
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: own-exits ended", "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-kill-window"}
-- owner's window: boss-kill-window
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: own-kill-window ended", "owner": null}
== CLEANUP
```

After the fix:

```
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-exits"}
-- owner's window: boss-exits
-- owner's window still open: boss-exits sh
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-exits ended", "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-kill-window"}
-- owner's window: boss-kill-window
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: own-kill-window ended", "owner": null}
== CLEANUP
```

Decision: a window closed within moments of its rename (the script's kill-window case, which closes it at once) can still give the old name: tmux runs the rename hook in the background, and the closed pane's name can no longer be read. With 1 s between the rename and the close (`rename1.sh`, the same script with `sleep 1;` before `t kill-window`), the new name shows:

```
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-exits"}
-- owner's window: boss-exits
-- owner's window still open: boss-exits sh
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-exits ended", "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-kill-window"}
-- owner's window: boss-kill-window
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-kill-window ended", "owner": null}
== CLEANUP
```

Same fault elsewhere: the owner's name is stored in one place (`@agent_owner_name`), written by start, adopt, the sweep and now the rename hook.

### Review 9 finding, fixed

Review 9 of b4c27f1 found: an owner in a window tmux names (the launcher shows `proj-a-claude`) that quits gave `orphaned: claude ended`: the launcher's end gives the window its automatic name back before it looks for orphans, and review 8's fix read the live name then. Asked, 2026-11-29, whether to refresh the stored name only while the owner's agent runs and never read the live name at the orphan, the user chose: "Yes, fix it that way (Recommended)".

The finding's command as a script, `bash auto.sh` in the worktree after `make build`:

```
unset TMUX_AGENT_RUN TMUX_PANE
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'STUB'
#!/bin/bash
sid=$(cat /proc/sys/kernel/random/uuid)
hook() { printf '{"hook_event_name":"%s","session_id":"%s","cwd":"%s"%s}' "$1" "$sid" "$PWD" "${2-}" | tmux-agent hook claude; }
hook SessionStart ',"source":"startup"'
while IFS= read -r line; do
  [ "$line" = q ] && { hook SessionEnd ',"reason":"prompt_input_exit"'; exit 0; }
done
sleep 86400
STUB
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("window","command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
tree() { tmux-agent pick-rows | sed "s/\x1b\[[0-9;]*m//g" | cut -f3 | grep -v "^$"; }
mkdir "$d/proj-a"; cd "$d/proj-a"
t -f /dev/null new -d -s s -n plain sh; tmux-agent tmux-init
t new-window -d -t s: sh; w=$(t display -p -t s:1 '#{pane_id}'); sleep 0.5
t send-keys -t "$w" 'tmux-agent run claude' Enter; sleep 2
TMUX_PANE=$w tmux-agent start --name kid claude >/dev/null; row kid; tree
echo "== the user quits the owner's agent"
t send-keys -t "$w" q Enter; sleep 2
echo "owner window now: $(t display -p -t "$w" '#{window_name} #{pane_current_command}')"; row kid
sleep 1.5; cat "$d/notify.log"
echo "== CLEANUP"; cd /; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (b4c27f1):

```
{"window": "kid", "command": "claude", "rank": 3, "state": null, "reason": null, "owner": "proj-a-claude"}
▾ s
   ✳  proj-a-claude
  └✳  kid
      plain                          sh
== the user quits the owner's agent
owner window now: sh sh
{"window": "kid", "command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: claude ended", "owner": null}
--help
-a tmux kid needs you orphaned: claude ended
== CLEANUP
```

After the fix:

```
{"window": "kid", "command": "claude", "rank": 3, "state": null, "reason": null, "owner": "proj-a-claude"}
▾ s
   ✳  proj-a-claude
  └✳  kid
      plain                          sh
== the user quits the owner's agent
owner window now: sh sh
{"window": "kid", "command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: proj-a-claude ended", "owner": null}
--help
-a tmux kid needs you orphaned: proj-a-claude ended
== CLEANUP
```

Review 8's cases after this fix (`bash rename1.sh`):

```
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-exits"}
-- owner's window: boss-exits
-- owner's window still open: boss-exits sh
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-exits ended", "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-kill-window"}
-- owner's window: boss-kill-window
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-kill-window ended", "owner": null}
== CLEANUP
```

Same fault elsewhere: `@agent_owner_name` is written by start (the caller's window while its agent runs), adopt (the same), and `ownerNames` (the rename hook and the sweep), now only while the owner's agent runs.

### Review 10 finding, fixed

Review 10 of 7fa1076 found: an agent orphaned while it worked, then ended mid-turn (its run killed, or a typed `claude` quit), got the waiting orphan flag and a notification on the shell left behind, as its session end's clear set it off. Asked, 2026-11-29, whether the agent's session end (its SessionEnd hook, the launcher's end, the sweep's end) should drop the waiting flag first, the user chose: "Yes, fix it that way (Recommended)".

The finding's command, `(cd /tmp && bash t2.sh <worktree>)` after `make build`:

```
unset TMUX_AGENT_RUN TMUX_PANE; W=$1
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run" "$d/fifo"
cat >"$d/stub/claude" <<'STUB'
#!/bin/bash
sid=$(cat /proc/sys/kernel/random/uuid); tr=$PWD/.$sid.jsonl; : > "$tr"
name=$(tmux display -p -t "$TMUX_PANE" '#{window_name}'); f=$STUB_FIFOS/$name; mkfifo "$f"
hook() { printf '{"hook_event_name":"%s","session_id":"%s","transcript_path":"%s","cwd":"%s"%s}' "$1" "$sid" "$tr" "$PWD" "${2-}" | tmux-agent hook claude; }
trap 'hook SessionEnd ",\"reason\":\"other\""; rm -f "$f"; exit 143' TERM
hook SessionStart ',"source":"startup"'
exec 3<>"$f"
while :; do read -r -t 1 cmd <&3 || continue; case $cmd in prompt) hook UserPromptSubmit ',"prompt":"deploy it"' ;; esac; done
STUB
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0 STUB_FIFOS=$d/fifo PATH=$W/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
raw() { t list-panes -a -F '#{window_name} cmd=#{pane_current_command} flag=#{@attention} reason=#{@attention_reason} owner=#{@agent_owner_name}' | grep "^$1 "; }
say() { until [ -p "$d/fifo/$1" ]; do sleep 0.1; done; echo "$2" > "$d/fifo/$1"; sleep 0.5; }
cd "$d"; t -f /dev/null new -d -s s -n plain sh; t set-environment -g STUB_FIFOS "$d/fifo"; t set -g default-shell /bin/sh
t new-window -d -t s: -n boss 'tmux-agent run claude'; sleep 1
TMUX_PANE=$(t display -p -t =s:boss '#{pane_id}') tmux-agent start --name kid claude >/dev/null
say kid prompt; raw kid
echo "-- boss's agent ends while kid works"; lp=$(t display -p -t =s:boss '#{pane_pid}'); kill $(ps -o pid= --ppid "$lp"); sleep 1; raw kid
echo "-- kid's run is killed (SIGTERM to its launcher)"; kill -TERM "$(t display -p -t =s:kid '#{pane_pid}')"; sleep 2.5; raw kid
echo notify.log:; cat "$d/notify.log"
cd /; t kill-server; rm -rf "$d"
```

Before the fix (7fa1076):

```
kid cmd=claude flag=working reason= owner=boss
-- boss's agent ends while kid works
kid cmd=claude flag=working reason= owner=
-- kid's run is killed (SIGTERM to its launcher)
kid cmd=sh flag=needs-you reason=orphaned: boss ended owner=
notify.log:
--help
-a tmux kid needs you orphaned: boss ended
```

After the fix:

```
kid cmd=claude flag=working reason= owner=boss
-- boss's agent ends while kid works
kid cmd=claude flag=working reason= owner=
-- kid's run is killed (SIGTERM to its launcher)
kid cmd=sh flag= reason= owner=
notify.log:
cat: /tmp/tmp.NH1COuIHuJ/notify.log: No such file or directory
```

A turn that ends normally still gets the orphan flag, after this fix (`bash midturn.sh`, `bash busy.sh`):

```
== asker prompts kid and waits; boss's agent ends mid-turn
kid cmd=claude flag=working reason= owner=boss
kid cmd=claude flag=working reason= owner=
the job is done
prompt exit 0
kid cmd=claude flag=needs-you reason=orphaned: boss ended owner=
notify:
-a tmux kid needs you orphaned: boss ended
== CLEANUP
######## P1: kid waits on a permission when boss's agent ends
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": "boss"}
-- boss's agent ended
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": null}
-- the user answers the permission; the turn ends
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
######## P2: kid2 works when boss2's agent ends, then asks a permission
{"command": "claude", "rank": 2, "state": "working", "reason": null, "owner": "boss2"}
-- boss2's agent ended
{"command": "claude", "rank": 2, "state": "working", "reason": null, "owner": null}
-- kid2 asks
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "Bash(make deploy)", "owner": null}
-- the user answers the permission; the turn ends
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss2 ended", "owner": null}
######## notify.log:
--help
-a tmux kid needs you Bash(make deploy)
--help
-a tmux kid needs you orphaned: boss ended
--help
-a tmux kid2 needs you Bash(make deploy)
--help
-a tmux kid2 needs you orphaned: boss2 ended
== CLEANUP
```

Same fault elsewhere: the waiting flag goes at each end of an agent's session: the SessionEnd hook (`end`), the launcher's `finish`, and `SweepAgents`; `register` drops it for a new run.

### Review 11 finding, fixed

Review 11 of 00e7ec2 found: an owner whose agent ends between `start` opening the window and the new agent's SessionStart gave an orphan flag that the SessionStart then cleared: the agent ended idle, unflagged and unowned. On 2026-11-29 the user said: "go on fix it but make it the last bug to fix."

Fix: a new session's start keeps an orphan flag on its pane; it clears any other flag as before.

The finding's command as a script, `bash early.sh` in the worktree after `make build` (the check's stub; for the window `child` it waits 3 s before its SessionStart, as Claude Code takes seconds to start):

```
unset TMUX_AGENT_RUN TMUX_PANE
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'EOF'
#!/bin/sh
[ -e "$HOME/slow" ] && [ "$(tmux display -p -t "$TMUX_PANE" "#{window_name}")" = child ] && sleep 3
printf '{"hook_event_name":"SessionStart","source":"startup","session_id":"%s","cwd":"%s"}' \
  "$(cat /proc/sys/kernel/random/uuid)" "$PWD" | tmux-agent hook claude
sleep 86400
EOF
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
tree() { tmux-agent pick-rows | sed 's/\x1b\[[0-9;]*m//g' | cut -f3; }
t -f /dev/null new -d -s s -n plain sh; tmux-agent tmux-init
t new-window -d -t s: -n parent 'tmux-agent run --then-shell /bin/sh claude'; sleep 1
p=$(t display -p -t =s:parent '#{pane_id}')
touch "$d/slow"
( TMUX_PANE=$p tmux-agent start --name child claude; echo "start exit $?" ) &
sleep 1; echo "== owner's agent quits while child starts"; row child
lp=$(t display -p -t "$p" '#{pane_pid}'); kill $(ps -o pid= --ppid "$lp")
sleep 0.5; row child
wait; echo "== after child's session started"; row child
echo "== CLEANUP"; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (00e7ec2):

```
== owner's agent quits while child starts
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
%2
start exit 0
== after child's session started
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
== CLEANUP
```

After the fix:

```
== owner's agent quits while child starts
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
%2
start exit 0
== after child's session started
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
== CLEANUP
```

Same fault elsewhere: a session start is the one place a flag is cleared for an agent that did nothing yet; a restored session's start sets its own flag (before restart, interrupted, done), as before.

### Review 12 finding, fixed

Review 12 of b51c779 found: after a tmux restart through tmux-revive, every agent that `start` opened from another agent's pane lost its owner: the tree no longer nested it, `list` named no owner, and when the owner's agent ended the started agent got no orphan flag and no notification. On 2026-11-29 the user first said: "ok lets it be. we are done here"; asked whether it is a real bug worth a fix, then: "fix it then".

Fix: the session's record keeps its owner's session (start, adopt; an orphan clears it, which review 13 changed). A resume after a restart holds it in `@agent_owner_session` until a pane runs that session, whichever of the two resumes first, and is then owned by that pane.

The finding's command as a script, `bash restart.sh` in the worktree after `make build` (the check's stub, which resumes on `--resume ID`; a real `tmux-revive save` and `restore`):

```
unset TMUX_AGENT_RUN TMUX_PANE
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'EOF'
#!/bin/sh
sid=$(cat /proc/sys/kernel/random/uuid); src=startup
[ "$1" = --resume ] && sid=$2 src=resume
printf '{"hook_event_name":"SessionStart","source":"%s","session_id":"%s","cwd":"%s"}' "$src" "$sid" "$PWD" | tmux-agent hook claude
sleep 86400
EOF
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
printf 'set -g default-shell /bin/bash\n' > "$d/conf"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
t -f "$d/conf" new -d -s s -n plain; t new-window -d -t s: -n boss 'tmux-agent run claude'; sleep 1
TMUX_PANE=$(t display -p -t =s:boss '#{pane_id}') tmux-agent start --name kid claude >/dev/null
echo "== before restart"; row kid
t set -g @revive_ready 1; tmux-revive save; echo "save $?"; t kill-server; sleep 1
t -f "$d/conf" new -d -s tmp; tmux-revive restore; echo "restore $?"; sleep 6
t list-panes -a -F '#{session_name}:#{window_name} #{pane_current_command} owner=#{@agent_owner_name}'
echo "== after restart"; row kid
echo "== boss's agent quits"
lp=$(t display -p -t =s:boss '#{pane_pid}'); for c in $(pgrep -P "$lp"); do pkill -P "$c" -x claude; kill "$c"; done 2>/dev/null; sleep 2
t list-panes -a -F '#{session_name}:#{window_name} #{pane_current_command}'; row kid
echo "notify.log:"; cat "$d/notify.log" 2>/dev/null
echo "== CLEANUP"; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (bc15c3d):

```
== before restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
save 0
restored the snapshot of 2026-11-29 17:47:46: 3 windows, 3 panes
new sessions: s
commands typed: 2
restore 0
s:plain bash owner=
s:boss claude owner=
s:kid claude owner=
tmp:bash bash owner=
== after restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
== boss's agent quits
s:plain bash
s:boss bash
s:kid claude
tmp:bash bash
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
notify.log:
== CLEANUP
```

After the fix:

```
== before restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
save 0
restored the snapshot of 2026-11-29 17:51:22: 3 windows, 3 panes
new sessions: s
commands typed: 2
restore 0
s:plain bash owner=
s:boss claude owner=
s:kid claude owner=boss
tmp:bash bash owner=
== after restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
== boss's agent quits
s:plain bash
s:boss bash
s:kid claude
tmp:bash bash
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
notify.log:
--help
-a tmux kid needs you orphaned: boss ended
== CLEANUP
```

Decision: an owner whose session does not come back (its transcript gone, or a `/clear` gave its pane a new session before the restart) gives its agent no owner after the restart, as before this fix.

Same fault elsewhere: the owner was the one pane option of this item that a restart needs and tmux-revive does not save; the task binding already goes through the record.

### Review 13 finding, fixed

Review 13 of fb12363 found: at a reboot or logout, programs die before tmux. When the owner's launcher ended first, it orphaned the started agent during the shutdown: a needs-you notification went out, and the orphan cleared the record's owner, so after the restore the agent had no owner (3 of 5 of the reviewer's runs; the other 2 ended kid's launcher first). Asked, 2026-11-29, the user chose: "Fix it (Recommended)". The proposal had two parts: an orphan keeps the owner's session in its record, and the restore drops the orphan flag left from before the restart. The second part needs no code: tmux-revive saves no flag, and the orphan does not write the record's state, so a restored pane has none (the output below shows `state: null` after the restart). The notification during the shutdown still goes out, as the user accepted.

Fix: an orphan keeps the record's owner. An owner that ended for good is not resumed, so its agent is not owned again.

The finding's command as a script, `bash reboot.sh` in the worktree after `make build`: review 12's `restart.sh`, with the shutdown in the order that gave the fault, boss's programs first, then kid's, before `kill-server`:

```
unset TMUX_AGENT_RUN TMUX_PANE
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'EOF'
#!/bin/sh
sid=$(cat /proc/sys/kernel/random/uuid); src=startup
[ "$1" = --resume ] && sid=$2 src=resume
printf '{"hook_event_name":"SessionStart","source":"%s","session_id":"%s","cwd":"%s"}' "$src" "$sid" "$PWD" | tmux-agent hook claude
sleep 86400
EOF
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
printf 'set -g default-shell /bin/bash\n' > "$d/conf"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
t -f "$d/conf" new -d -s s -n plain; t new-window -d -t s: -n boss 'tmux-agent run claude'; sleep 1
TMUX_PANE=$(t display -p -t =s:boss '#{pane_id}') tmux-agent start --name kid claude >/dev/null
echo "== before restart"; row kid
t set -g @revive_ready 1; tmux-revive save; echo "save $?"
echo "== shutdown: boss's programs get SIGTERM first, then kid's, tmux still up"
tree_of() { echo "$1"; for c in $(pgrep -P "$1"); do tree_of "$c"; done; }
kill -TERM $(tree_of "$(t display -p -t =s:boss '#{pane_pid}')"); sleep 1
kill -TERM $(tree_of "$(t display -p -t =s:kid '#{pane_pid}')"); sleep 1
echo "kid's record owner: $(grep -ho '"owner": *"[^"]*"' "$d"/state/tmux-agent/sessions/claude/*.json | sed 's/[0-9a-f-]\{36\}/<session>/')"
echo "notify.log:"; cat "$d/notify.log" 2>/dev/null; : > "$d/notify.log"
t kill-server; sleep 1
t -f "$d/conf" new -d -s tmp; tmux-revive restore; echo "restore $?"; sleep 6
t list-panes -a -F '#{session_name}:#{window_name} #{pane_current_command} owner=#{@agent_owner_name}'
echo "== after restart"; row kid
echo "== boss's agent quits"
lp=$(t display -p -t =s:boss '#{pane_pid}'); for c in $(pgrep -P "$lp"); do pkill -P "$c" -x claude; kill "$c"; done 2>/dev/null; sleep 2
t list-panes -a -F '#{session_name}:#{window_name} #{pane_current_command}'; row kid
echo "notify.log:"; cat "$d/notify.log" 2>/dev/null
echo "== CLEANUP"; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (fb12363):

```
== before restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
save 0
== shutdown: boss's programs get SIGTERM first, then kid's, tmux still up
kid's record owner: 
notify.log:
--help
-a tmux kid needs you orphaned: boss ended
restored the snapshot of 2026-11-29 20:28:59: 3 windows, 3 panes
new sessions: s
commands typed: 2
restore 0
s:plain bash owner=
s:boss claude owner=
s:kid claude owner=
tmp:bash bash owner=
== after restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
== boss's agent quits
s:plain bash
s:boss bash
s:kid claude
tmp:bash bash
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
notify.log:
== CLEANUP
```

After the fix:

```
== before restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
save 0
== shutdown: boss's programs get SIGTERM first, then kid's, tmux still up
kid's record owner: "owner": "<session>"
notify.log:
--help
-a tmux kid needs you orphaned: boss ended
restored the snapshot of 2026-11-29 20:29:13: 3 windows, 3 panes
new sessions: s
commands typed: 2
restore 0
s:plain bash owner=
s:boss claude owner=
s:kid claude owner=boss
tmp:bash bash owner=
== after restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
== boss's agent quits
s:plain bash
s:boss bash
s:kid claude
tmp:bash bash
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
notify.log:
--help
-a tmux kid needs you orphaned: boss ended
== CLEANUP
```

Same fault elsewhere: the record's owner is now written only by start (the new session's start) and adopt.

### Review 14 finding, accepted without a fix

Review 14 of 0efc53a found: an agent whose owner ended while it was still starting (review 11's case), then adopted, then restored after a tmux restart before its next turn, shows `before restart: orphaned: boss ended` under its new owner. Adopt clears the orphan flag but not the session's saved state (`@agent_state`, `@agent_reason` and the record), which the restore brings back. On 2026-11-29 the user chose: "Accept it (Recommended)" (asked as: needs a rare race, an adopt and a restart in a row; the worst result is one stale needs-you flag to dismiss).

The reviewer's command and output, as the review reported them (the check's stub sleeps 3 s once before its SessionStart; a real `tmux-revive save` and `restore`):

```
t -f "$d/conf" new -d -s s -n plain; t new-window -d -t s: -n boss 'tmux-agent run claude'; t new-window -d -t s: -n other 'tmux-agent run claude'; sleep 1
o=$(t display -p -t =s:other '#{pane_id}'); touch "$d/stub/slow"
TMUX_PANE=$(t display -p -t =s:boss '#{pane_id}') tmux-agent start --name kid --timeout 10s claude >/dev/null & sp=$!; sleep 1
kill $(pgrep -P "$(t display -p -t =s:boss '#{pane_pid}')")   # boss's agent quits while kid's agent starts
wait $sp; sleep 1; row kid; cat "$d"/state/tmux-agent/sessions/claude/*.json
TMUX_PANE=$o tmux-agent adopt kid; echo "adopt $?"; row kid
t set -g @revive_ready 1; tmux-revive save; t kill-server; sleep 1
t -f "$d/conf" new -d -s tmp; tmux-revive restore; sleep 6
row kid; t list-panes -a -F '#{window_name} #{@agent_state} #{@agent_reason} #{@attention} #{@attention_reason}'
```

```
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
... kid's record:
  "state": "needs-you",
  "reason": "orphaned: boss ended",
  "pane": "%3",
== other adopts kid
adopt 0
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}
save 0
restored the snapshot of 2026-11-29 20:37:06: 3 windows, 3 panes
restore 0
== after restart
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "before restart: orphaned: boss ended", "owner": "other"}
kid needs-you orphaned: boss ended needs-you before restart: orphaned: boss ended
```

### Review 15 finding, fixed

Review 15 of b33eac9 found: a `claude` typed into a shell and adopted by another agent kept its owner on the pane after `/exit`; a `claude` typed there later showed as owned by it, and got `orphaned: boss ended` and a notification when that owner ended. Asked, 2026-11-29, the user chose: "Fix it (Recommended)". The question proposed the drop in the session-end hook; Claude Code also sends SessionEnd at `/clear`, after which the agent runs on, so the drop went to the watcher's end instead, which comes only when the agent process is gone, as the launcher's end does for an agent it runs.

The finding's command as a script, `bash readopt.sh` in the worktree after `make build` (this stub is a bash script, so the pane's command shows as `bash`, not `claude`; the owner options, the flag and the notification are what the finding is about):

```
unset TMUX_AGENT_RUN TMUX_PANE
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'STUB'
#!/bin/bash
sid=$(cat /proc/sys/kernel/random/uuid)
hook() { printf '{"hook_event_name":"%s","session_id":"%s","cwd":"%s"%s}' "$1" "$sid" "$PWD" "${2-}" | tmux-agent hook claude; }
hook SessionStart ',"source":"startup"'
while IFS= read -r line; do
  [ "$line" = /exit ] && { hook SessionEnd ',"reason":"prompt_input_exit"'; exit 0; }
done
sleep 86400
STUB
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
raw() { t list-panes -a -F '#{window_name} cmd=#{pane_current_command} flag=#{@attention} reason=#{@attention_reason} owner=#{@agent_owner_name}' | grep -E "^(boss|kid) "; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
cd "$d"; printf 'set -g default-shell /bin/bash\n' > conf
t -f conf new -d -s s -n boss 'tmux-agent run claude'; tmux-agent tmux-init; b=$(t display -p -t =s:boss '#{pane_id}')
t new-window -d -t s: -n typed; w=$(t display -p -t =s:typed '#{pane_id}'); sleep 1
echo "== the user's typed claude, adopted by boss"
t send-keys -t "$w" claude Enter; sleep 1.5
TMUX_PANE=$b tmux-agent adopt typed; echo "adopt $?"; row typed
echo "== the user quits it (/exit)"
t send-keys -t "$w" /exit Enter; sleep 2; row typed
echo "owner option on the shell pane: $(t display -p -t "$w" '[#{@agent_owner}] [#{@agent_owner_name}]')"
echo "== later the user types claude again in that pane"
t send-keys -t "$w" claude Enter; sleep 1.5; row typed
echo "== boss's agent quits"
kill $(pgrep -P "$(t display -p -t =s:boss '#{pane_pid}')"); sleep 2; row typed
sleep 1.5; echo "notify.log:"; cat "$d/notify.log" 2>/dev/null
echo "== CLEANUP"; cd /; t kill-server; sleep 1; rm -rf "$d"
```

Before the fix (b33eac9):

```
== the user's typed claude, adopted by boss
adopt 0
{"command": "bash", "rank": 4, "state": null, "reason": null, "owner": null}
== the user quits it (/exit)
{"command": "bash", "rank": 4, "state": null, "reason": null, "owner": null}
owner option on the shell pane: [%0] [boss]
== later the user types claude again in that pane
{"command": "bash", "rank": 4, "state": null, "reason": null, "owner": null}
== boss's agent quits
{"command": "bash", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
notify.log:
--help
-a tmux typed needs you orphaned: boss ended
== CLEANUP
```

After the fix:

```
== the user's typed claude, adopted by boss
adopt 0
{"command": "bash", "rank": 4, "state": null, "reason": null, "owner": null}
== the user quits it (/exit)
{"command": "bash", "rank": 4, "state": null, "reason": null, "owner": null}
owner option on the shell pane: [] []
== later the user types claude again in that pane
{"command": "bash", "rank": 4, "state": null, "reason": null, "owner": null}
== boss's agent quits
{"command": "bash", "rank": 4, "state": null, "reason": null, "owner": null}
notify.log:
== CLEANUP
```

Review 7's case after this fix (`bash typed.sh`), a typed owner still orphans the agent it started:

```
%2
boss cmd=bash flag= reason= owner=
kid cmd=claude flag= reason= owner=boss
== the user quits boss's claude (it sends SessionEnd and exits)
boss cmd=sh flag= reason= owner=
kid cmd=claude flag=needs-you reason=orphaned: boss ended owner=
notify.log:
--help
-a tmux kid needs you orphaned: boss ended
== CLEANUP
```

Same fault elsewhere: an agent's end drops its pane's owner at the launcher's end, the sweep's end of a session gone without a word, and now the watcher's end; a SessionEnd does not, for `/clear`.

### Review 16 finding, reproduced, accepted without a fix

Review 16 of 5d8498e found: an owner that quit for good orphans the agent it started; after a tmux restart, resuming the owner's old session by hand owns that agent again, silently, and its end gives a second `orphaned` flag and notification. Review 13's fix keeps the owner in the record after an orphan, which this case meets. On 2026-11-29 the user chose: "Accept it (Recommended)" (asked as an edge case: it needs a manual resume of a session that had ended, after a restart; the worst result is a wrong owner in the tree and one extra notification).

The finding's command as a script, `bash resume.sh` in the worktree after `make build`:

```
unset TMUX_AGENT_RUN TMUX_PANE
d=$(mktemp -d); mkdir -p "$d/stub" "$d/run"
cat >"$d/stub/claude" <<'EOF'
#!/bin/bash
sid=$(cat /proc/sys/kernel/random/uuid); src=startup
[ "$1" = --resume ] && sid=$2 src=resume
hook() { printf '{"hook_event_name":"%s","session_id":"%s","cwd":"%s"%s}' "$1" "$sid" "$PWD" "${2-}" | tmux-agent hook claude; }
hook SessionStart ",\"source\":\"$src\""
read -r _ && { hook SessionEnd ',"reason":"prompt_input_exit"'; exit 0; }
sleep 86400
EOF
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/notify.log"\n' "$d" >"$d/stub/notify-send"
chmod +x "$d/stub/claude" "$d/stub/notify-send"
printf 'set -g default-shell /bin/bash\n' > "$d/conf"
export HOME=$d XDG_STATE_HOME=$d/state XDG_RUNTIME_DIR=$d/run TMUX=$d/s,0,0
export PATH=$PWD/bin:$d/stub:/usr/bin
t() { tmux -S "$d/s" "$@"; }
row() { tmux-agent list --json | python3 -I -c 'import json,sys; [print(json.dumps({k: r.get(k) for k in ("command","rank","state","reason","owner")})) for r in json.load(sys.stdin) if r["window"]==sys.argv[1]]' "$1"; }
cd "$d"
t -f "$d/conf" new -d -s s -n plain; t new-window -d -t s: -n boss; b=$(t display -p -t =s:boss '#{pane_id}'); sleep 0.5
t send-keys -t "$b" 'tmux-agent run claude' Enter; sleep 1.5
bs=$(t display -p -t "$b" '#{@agent_session}')
echo "== kid started by boss"; TMUX_PANE=$b tmux-agent start --name kid claude >/dev/null; row kid
echo "== boss's agent quits for good"; t send-keys -t "$b" Enter; sleep 2; row kid
echo "== the user reads the orphan flag and goes on in kid"
tmux-agent flag clear --pane "$(t display -p -t =s:kid '#{pane_id}')"; row kid
t set -g @revive_ready 1; tmux-revive save >/dev/null; echo "save $?"; t kill-server; sleep 1
t -f "$d/conf" new -d -s tmp; tmux-revive restore >/dev/null; echo "restore $?"; sleep 6
echo "== after restart"; row kid; row boss
b=$(t display -p -t =s:boss '#{pane_id}')
echo "== the user resumes boss's old session by hand, for other work"
t send-keys -t "$b" "tmux-agent run claude --resume $bs" Enter; sleep 2; row kid
echo "== boss quits again"; t send-keys -t "$b" Enter; sleep 3; row kid
echo "notify.log:"; cat "$d/notify.log" 2>/dev/null
echo "== CLEANUP"; cd /; t kill-server; sleep 1; rm -rf "$d"
```

Output on 5d8498e:

```
== kid started by boss
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
== boss's agent quits for good
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
== the user reads the orphan flag and goes on in kid
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
save 0
restore 0
== after restart
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
{"command": "bash", "rank": 4, "state": null, "reason": null, "owner": null}
== the user resumes boss's old session by hand, for other work
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
== boss quits again
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
notify.log:
--help
-a tmux kid needs you orphaned: boss ended
--help
-a tmux kid needs you orphaned: boss ended
== CLEANUP
```

### wb-tester on e387bc0, 2026-11-29

#### 1. `TMUX_PANE=$p tmux-agent start --name child claude; row child` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}`.

PASS: `row child` printed exactly the expected JSON. The `%3` line before it is the pane id that `start` prints.

~~~
$ TMUX_PANE=$p tmux-agent start --name child claude; row child   (after the check's setup, run as one script with `unset TMUX_AGENT_RUN TMUX_PANE` first so the tester's own session did not leak in; `make build` printed nothing)
%3
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
~~~

#### 2. `tree` prints the `child` row right after the rows of `parent`, with `└` before its mark.

PASS: The `└✳  child` row comes right after parent's rows, with `└` before the ✳ mark.

~~~
$ tree
▾ s
  ─ r1 ───────────────────────────────
   ✳  parent

  └✳  child

  ─ r2 ───────────────────────────────
   ✳  other

  ────────────────────────────────────
      plain                          sh
~~~

#### 3. `t kill-pane -t "$p"; row child` prints `{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}`, and `cat "$d/notify.log"` prints a line that holds `child`.

FAIL: The row matched, but `cat` ran right after `row child` and found no notify.log, so no line holding `child` was printed. The Proof's first decision says the notifier waits 1 s before it looks, but the step as written sets no wait.

~~~
$ t kill-pane -t "$p"; row child; echo "-- notify"; cat "$d/notify.log"
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
-- notify
cat: /tmp/tmp.aAtuvuuQYE/notify.log: No such file or directory
~~~

#### 4. `TMUX_PANE=$o tmux-agent adopt child; echo $?; row child` prints `0`, then `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}`.

PASS: It printed exit 0, then the expected row with owner `other`.

~~~
$ TMUX_PANE=$o tmux-agent adopt child; echo $?; row child
0
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}
~~~

#### 5. `c=$(t display -p -t =s:child '#{pane_id}'); TMUX_PANE=$o tmux-agent start --name child2 claude; TMUX_PANE=$c tmux-agent adopt child2; t kill-pane -t "$o"; row child2` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}`.

PASS: `row child2` printed the expected JSON with owner `child`. `%4` is start's pane id.

~~~
$ c=$(t display -p -t =s:child '#{pane_id}'); TMUX_PANE=$o tmux-agent start --name child2 claude; TMUX_PANE=$c tmux-agent adopt child2; t kill-pane -t "$o"; row child2
%4
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}
~~~

#### 6. `TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent start --name loose claude; row loose` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}`.

PASS: `row loose` printed the expected JSON with no owner.

~~~
$ TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent start --name loose claude; row loose
%5
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
~~~

#### 7. `for r in r1 r2; do t new-window -d -t s: -n "${r}b" 'tmux-agent run claude'; tmux-agent report --pane "$(t display -p -t "=s:${r}b" '#{pane_id}')" --source demo --token "repo=$r"; done; tree` prints a line of only `─` (after its indent) between the last agent's rows and the `plain` row.

PASS: A line of only `─` after the indent sits between r2b's rows (the last agent) and the `plain` row.

~~~
$ for r in r1 r2; do t new-window -d -t s: -n "${r}b" 'tmux-agent run claude'; tmux-agent report --pane "$(t display -p -t "=s:${r}b" '#{pane_id}')" --source demo --token "repo=$r"; done; tree
▾ s
  ─ tmux-plugins ─────────────────────
   ✳  loose

 ? ✳  child                        0s

  └✳  child2

  ─ r1 ───────────────────────────────
   ✳  r1b

  ─ r2 ───────────────────────────────
   ✳  r2b

  ────────────────────────────────────
      plain                          sh
== CLEANUP
~~~

#### 8. The user, on a demo server with this branch's build: the panel's tree shows a started agent under its owner as in the mockup (`└`, mark, share, age); Tab to the by-state view shows `← <owner>` on its second line; after the owner ends, the agent shows the needs-you flag at the top; a plain window sits under an unnamed rule line.

USER: Only the user can judge how the panel looks.

#### Decision: adopt: the caller's own pane is exit 2 (as prompt); a caller's pane where no agent runs is exit 1; a target where no agent runs is exit 4 (as prompt); a target that owns the caller, through any number of owners, is exit 1 and changes nothing. The owner's window renamed: the orphan's reason names the new name. The owner's agent exits while its pane stays: the owned agent is flagged the same way. An owner in another session: list names the owner; the tree shows the agent in its own session, with no `└`. (From 'Decisions for cases no step covers'.)

~~~
$ bash decisions.sh  (the check's setup without `make build`, preceded by `unset TMUX_AGENT_RUN TMUX_PANE`, then the Proof's lines D1–D7 and CLEANUP, copied verbatim)
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D1 adopt of the caller's own pane
tmux-agent adopt: %1 is the caller's own pane
exit 2
== D2 adopt from a pane where no agent runs
tmux-agent adopt: no agent runs in the caller's pane %2
exit 1
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D3 adopt of a window where no agent runs
tmux-agent adopt: no agent in plain
exit 4
== D4 adopt of the caller's own owner
tmux-agent adopt: parent owns the caller's pane, so the caller cannot own it
exit 1
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D5 the owner's window renamed, then closed
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
== D6 the owner's agent exits, its pane stays
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}
zsh 0
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: child ended", "owner": null}
== D7 an owner in another session: the tree shows the agent in its own session
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss2"}
1:▸ s
6:   ✳  far
13:▾ s2
14:   ✳  boss2
== CLEANUP
~~~

#### Decision: Review 8: a window closed within moments of its rename can still give the old name; with 1 s between the rename and the close, the new name shows.

~~~
$ bash rename1.sh  (the Proof's rename.sh, verbatim, with `sleep 1;` before `t kill-window`)
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-exits"}
-- owner's window: boss-exits
-- owner's window still open: boss-exits sh
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-exits ended", "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-kill-window"}
-- owner's window: boss-kill-window
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-kill-window ended", "owner": null}
== CLEANUP
~~~

### Step 3 missed, new step agreed

wb-tester's run of step 3 on e387bc0 (in the proof above, at 8f92c30) missed: the row matched, but `cat "$d/notify.log"` right after `row child` found no file. My own run of the step as written, on e387bc0:

```
== STEP 3
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
-- notify
cat: /tmp/tmp.xDKnfvPPe2/notify.log: No such file or directory
```

The step as it was: `t kill-pane -t "$p"; row child` prints `{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}`, and `cat "$d/notify.log"` prints a line that holds `child`.

Cause: every notification waits 1 s and reads the flag again before it goes out (decision D1), existing behaviour the step left out. Asked, 2026-11-29, the user chose: "New step with a wait (Recommended)", the new step 3: `t kill-pane -t "$p"; row child; sleep 1.5; cat "$d/notify.log"`, with the same expected output.

The new step's run on e387bc0 (`bash check.sh`, step 3's part):

```
== STEP 3
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
--help
-a tmux child needs you orphaned: parent ended
```

### wb-tester on 0525802, 2026-11-29

#### 1. `TMUX_PANE=$p tmux-agent start --name child claude; row child` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}`.

PASS: `row child` printed exactly the expected JSON; `%3` before it is the pane id that start prints.

~~~
$ TMUX_PANE=$p tmux-agent start --name child claude; row child   (after the check's setup, all steps in one bash script with `unset TMUX_AGENT_RUN TMUX_PANE` first; `make build` printed nothing)
%3
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
~~~

#### 2. `tree` prints the `child` row right after the rows of `parent`, with `└` before its mark.

PASS: The `└✳  child` row comes right after parent's rows, with `└` before the ✳ mark.

~~~
$ tree
▾ s
  ─ r1 ───────────────────────────────
   ✳  parent

  └✳  child

  ─ r2 ───────────────────────────────
   ✳  other

  ────────────────────────────────────
      plain                          sh
~~~

#### 3. `t kill-pane -t "$p"; row child; sleep 1.5; cat "$d/notify.log"` prints `{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}`, then a line that holds `child`.

PASS: The row matches exactly, and notify.log then has the line `-a tmux child needs you orphaned: parent ended`, which holds `child`.

~~~
$ t kill-pane -t "$p"; row child; sleep 1.5; cat "$d/notify.log"
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
--help
-a tmux child needs you orphaned: parent ended
~~~

#### 4. `TMUX_PANE=$o tmux-agent adopt child; echo $?; row child` prints `0`, then `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}`.

PASS: Exit 0, then the expected row with owner `other`.

~~~
$ TMUX_PANE=$o tmux-agent adopt child; echo $?; row child
0
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}
~~~

#### 5. `c=$(t display -p -t =s:child '#{pane_id}'); TMUX_PANE=$o tmux-agent start --name child2 claude; TMUX_PANE=$c tmux-agent adopt child2; t kill-pane -t "$o"; row child2` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}`.

PASS: `row child2` printed the expected JSON with owner `child`; `%4` is start's pane id.

~~~
$ c=$(t display -p -t =s:child '#{pane_id}'); TMUX_PANE=$o tmux-agent start --name child2 claude; TMUX_PANE=$c tmux-agent adopt child2; t kill-pane -t "$o"; row child2
%4
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}
~~~

#### 6. `TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent start --name loose claude; row loose` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}`.

PASS: `row loose` printed the expected JSON with no owner.

~~~
$ TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent start --name loose claude; row loose
%5
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
~~~

#### 7. `for r in r1 r2; do t new-window -d -t s: -n "${r}b" 'tmux-agent run claude'; tmux-agent report --pane "$(t display -p -t "=s:${r}b" '#{pane_id}')" --source demo --token "repo=$r"; done; tree` prints a line of only `─` (after its indent) between the last agent's rows and the `plain` row.

PASS: A line of only `─` after the indent sits between r2b's rows (the last agent) and the `plain` row.

~~~
$ for r in r1 r2; do t new-window -d -t s: -n "${r}b" 'tmux-agent run claude'; tmux-agent report --pane "$(t display -p -t "=s:${r}b" '#{pane_id}')" --source demo --token "repo=$r"; done; tree
▾ s
  ─ tmux-plugins ─────────────────────
   ✳  loose

 ? ✳  child                        1s

  └✳  child2

  ─ r1 ───────────────────────────────
   ✳  r1b

  ─ r2 ───────────────────────────────
   ✳  r2b

  ────────────────────────────────────
      plain                          sh
== CLEANUP
~~~

#### 8. The user, on a demo server with this branch's build: the panel's tree shows a started agent under its owner as in the mockup (`└`, mark, share, age); Tab to the by-state view shows `← <owner>` on its second line; after the owner ends, the agent shows the needs-you flag at the top; a plain window sits under an unnamed rule line.

USER: Only the user can judge how the panel looks.

#### Decision: adopt: the caller's own pane is exit 2 (as prompt); a caller's pane where no agent runs is exit 1; a target where no agent runs is exit 4 (as prompt); a target that owns the caller, through any number of owners, is exit 1 and changes nothing. The owner's window renamed: the orphan's reason names the new name. The owner's agent exits while its pane stays: the owned agent is flagged the same way. An owner in another session: list names the owner; the tree shows the agent in its own session, with no `└`. (From 'Decisions for cases no step covers'.)

~~~
$ bash decisions.sh  (the check's setup without `make build`, preceded by `unset TMUX_AGENT_RUN TMUX_PANE`, then the Proof's lines D1–D7 and CLEANUP, copied verbatim)
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D1 adopt of the caller's own pane
tmux-agent adopt: %1 is the caller's own pane
exit 2
== D2 adopt from a pane where no agent runs
tmux-agent adopt: no agent runs in the caller's pane %2
exit 1
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D3 adopt of a window where no agent runs
tmux-agent adopt: no agent in plain
exit 4
== D4 adopt of the caller's own owner
tmux-agent adopt: parent owns the caller's pane, so the caller cannot own it
exit 1
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D5 the owner's window renamed, then closed
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
== D6 the owner's agent exits, its pane stays
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}
zsh 0
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: child ended", "owner": null}
== D7 an owner in another session: the tree shows the agent in its own session
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss2"}
1:▸ s
6:   ✳  far
13:▾ s2
14:   ✳  boss2
== CLEANUP
~~~

#### Decision: Review 8: a window closed within moments of its rename can still give the old name; with 1 s between the rename and the close, the new name shows.

~~~
$ bash rename1.sh  (the Proof's rename.sh, verbatim, with `sleep 1;` before `t kill-window`)
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-exits"}
-- owner's window: boss-exits
-- owner's window still open: boss-exits sh
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-exits ended", "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-kill-window"}
-- owner's window: boss-kill-window
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-kill-window ended", "owner": null}
== CLEANUP
~~~

### Test book, 2026-11-29

Line 1 (step 8), on the demo server (`demo8.sh`): the user asked, from a screenshot of the tree, "can we make children to be visually shifter (and maybe bit smaller by font)? so it will look more like a tree". A terminal has one font size for every row, so only the shift was made: an owned agent's row moves 2 columns right per level, `└` under its owner's mark and its own mark under its owner's name (`nestStep`). The test `TestStartOwnedTree`, which this item added, now looks for `└ ✳` in place of `└✳`: the new indent puts a space between them; step 2 ("with `└` before its mark") still holds. The user saw the new tree in the demo and said: "cool. you can commit and merge".

Lines 2–5 (the decisions, no BACKLOG entries): the user raised nothing.

### wb-tester on b916db1, 2026-11-29

#### 1. `TMUX_PANE=$p tmux-agent start --name child claude; row child` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}`.

FAIL: The owner is null, not "parent". The setup runs start right after it opens the parent window, with no wait. Maybe the parent's agent process had not started yet, so start found no agent there. The decisions script waits 1 s first, and its same start gave owner "parent".

~~~
$ TMUX_PANE=$p tmux-agent start --name child claude; row child   (after the check's setup, all steps in one bash script with `unset TMUX_AGENT_RUN TMUX_PANE` first; `make build` printed nothing)
%3
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
~~~

#### 2. `tree` prints the `child` row right after the rows of `parent`, with `└` before its mark.

FAIL: `child` sits under its own `tmux-plugins` rule, after `other`, not right after `parent`. It has no `└`, because step 1 gave it no owner.

~~~
$ tree
▾ s
  ─ r1 ───────────────────────────────
   ✳  parent

  ─ r2 ───────────────────────────────
   ✳  other

  ─ tmux-plugins ─────────────────────
   ✳  child

  ────────────────────────────────────
      plain                          sh
~~~

#### 3. `t kill-pane -t "$p"; row child; sleep 1.5; cat "$d/notify.log"` prints `{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}`, then a line that holds `child`.

FAIL: `child` stays at rank 3 with no flag and no orphan reason, and there is no notify.log. It had no owner after step 1, so nothing was orphaned.

~~~
$ t kill-pane -t "$p"; row child; sleep 1.5; cat "$d/notify.log"
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
cat: /tmp/tmp.BnZSQe3IzZ/notify.log: No such file or directory
~~~

#### 4. `TMUX_PANE=$o tmux-agent adopt child; echo $?; row child` prints `0`, then `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}`.

PASS: Exit 0, then exactly the expected row with owner `other`.

~~~
$ TMUX_PANE=$o tmux-agent adopt child; echo $?; row child
0
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}
~~~

#### 5. `c=$(t display -p -t =s:child '#{pane_id}'); TMUX_PANE=$o tmux-agent start --name child2 claude; TMUX_PANE=$c tmux-agent adopt child2; t kill-pane -t "$o"; row child2` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}`.

PASS: `row child2` printed exactly the expected JSON. `%4` is the pane id that start prints.

~~~
$ c=$(t display -p -t =s:child '#{pane_id}'); TMUX_PANE=$o tmux-agent start --name child2 claude; TMUX_PANE=$c tmux-agent adopt child2; t kill-pane -t "$o"; row child2
%4
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}
~~~

#### 6. `TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent start --name loose claude; row loose` prints `{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}`.

PASS: `row loose` printed exactly the expected JSON with no owner.

~~~
$ TMUX_PANE=$(t display -p -t =s:plain '#{pane_id}') tmux-agent start --name loose claude; row loose
%5
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
~~~

#### 7. `for r in r1 r2; do t new-window -d -t s: -n "${r}b" 'tmux-agent run claude'; tmux-agent report --pane "$(t display -p -t "=s:${r}b" '#{pane_id}')" --source demo --token "repo=$r"; done; tree` prints a line of only `─` (after its indent) between the last agent's rows and the `plain` row.

PASS: A line of only `─` after the indent sits between the rows of r2b, the last agent, and the `plain` row.

~~~
$ for r in r1 r2; do t new-window -d -t s: -n "${r}b" 'tmux-agent run claude'; tmux-agent report --pane "$(t display -p -t "=s:${r}b" '#{pane_id}')" --source demo --token "repo=$r"; done; tree
▾ s
  ─ tmux-plugins ─────────────────────
   ✳  loose

 ? ✳  child                        0s

   └ ✳  child2

  ─ r1 ───────────────────────────────
   ✳  r1b

  ─ r2 ───────────────────────────────
   ✳  r2b

  ────────────────────────────────────
      plain                          sh
== CLEANUP
~~~

#### 8. The user, on a demo server with this branch's build: the panel's tree shows a started agent under its owner as in the mockup (`└`, mark, share, age); Tab to the by-state view shows `← <owner>` on its second line; after the owner ends, the agent shows the needs-you flag at the top; a plain window sits under an unnamed rule line.

USER: Only the user can judge how the panel looks.

#### Decision: adopt: the caller's own pane is exit 2 (as prompt); a caller's pane where no agent runs is exit 1; a target where no agent runs is exit 4 (as prompt); a target that owns the caller, through any number of owners, is exit 1 and changes nothing. The owner's window renamed: the orphan's reason names the new name. The owner's agent exits while its pane stays: the owned agent is flagged the same way. An owner in another session: list names the owner; the tree shows the agent in its own session, with no `└`. (From 'Decisions for cases no step covers'.)

~~~
$ bash decisions.sh  (`unset TMUX_AGENT_RUN TMUX_PANE`, then the check's setup without `make build`, then the Proof's lines D1–D7 and CLEANUP, copied verbatim from the item)
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D1 adopt of the caller's own pane
tmux-agent adopt: %1 is the caller's own pane
exit 2
== D2 adopt from a pane where no agent runs
tmux-agent adopt: no agent runs in the caller's pane %2
exit 1
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D3 adopt of a window where no agent runs
tmux-agent adopt: no agent in plain
exit 4
== D4 adopt of the caller's own owner
tmux-agent adopt: parent owns the caller's pane, so the caller cannot own it
exit 1
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== D5 the owner's window renamed, then closed
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss"}
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss ended", "owner": null}
== D6 the owner's agent exits, its pane stays
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}
zsh 0
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: child ended", "owner": null}
== D7 an owner in another session: the tree shows the agent in its own session
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "boss2"}
1:▸ s
6:   ✳  far
13:▾ s2
14:   ✳  boss2
== CLEANUP
~~~

#### Decision: Review 8: a window closed within moments of its rename can still give the old name; with 1 s between the rename and the close, the new name shows.

~~~
$ bash rename1.sh  (the Proof's rename.sh, verbatim, with `sleep 1;` before `t kill-window`)
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-exits"}
-- owner's window: boss-exits
-- owner's window still open: boss-exits sh
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-exits ended", "owner": null}
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "own-kill-window"}
-- owner's window: boss-kill-window
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: boss-kill-window ended", "owner": null}
== CLEANUP
~~~

### Steps 1–3 missed on b916db1, the setup waits 1 s

wb-tester's run on b916db1 (above, at 0701b61) missed steps 1–3, and so did my own run of `check.sh`: step 1's `start` ran about 0.1 s after the setup opened `parent`, before its launcher set `@agent_run` and before its agent started, so `start` recorded no owner; steps 2 and 3 follow from step 1. A look at the pane right after the setup showed `run=[]` and only the launcher; 0.3 s later `run=[<pid>]` and the stub claude, and the same `start` gave `owner: parent`.

On 2026-11-29 the user said: "add it but no review anymore. and no wb-tester. run shit yourself and merge". The setup's line `t new-window -d -t s: -n plain 'sh'` is now `t new-window -d -t s: -n plain 'sh'; sleep 1`; the steps and their expected output are as they were.

My run of the check with the new setup on b916db1 (`bash check-wait.sh`: `check.sh` with the new setup line, after `unset TMUX_AGENT_RUN TMUX_PANE`):

```
== STEP 1
%3
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "parent"}
== STEP 2
▾ s
   ✳  parent

   └ ✳  child

   ✳  other

      plain                          sh
== STEP 3
{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}
--help
-a tmux child needs you orphaned: parent ended
== STEP 4
0
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "other"}
== STEP 5
%4
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": "child"}
== STEP 6
%5
{"command": "claude", "rank": 3, "state": null, "reason": null, "owner": null}
== STEP 7
▾ s
  ─ tmux-plugins ─────────────────────
   ✳  loose

 ? ✳  child                        0s

   └ ✳  child2

  ─ r1 ───────────────────────────────
   ✳  r1b

  ─ r2 ───────────────────────────────
   ✳  r2b

  ────────────────────────────────────
      plain                          sh
== CLEANUP
```
