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
t new-window -d -t s: -n plain 'sh'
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
3. `t kill-pane -t "$p"; row child` prints
   `{"command": "claude", "rank": 0, "state": "needs-you", "reason": "orphaned: parent ended", "owner": null}`,
   and `cat "$d/notify.log"` prints a line that holds `child`.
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
echo "== STEP 3"; t kill-pane -t "$p"; row child; cat "$d/notify.log"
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
