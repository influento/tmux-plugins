package cli

const usage = `usage:
  tmux-agent run [--then-shell SHELL] AGENT [ARGS...]
                                       start an agent through the launcher; then become
                                       SHELL, as a login shell
  tmux-agent start [--name NAME] [--cwd DIR | --repo NAME] [--session NAME] [--focus]
                   [--no-owner] [--timeout 30s] [--json] [--] AGENT [ARGS...]
                                       open a window (in the caller's session, in the
                                       background unless --focus) that runs the agent
                                       through the launcher, then a login shell; return
                                       once the agent's session started. Prints the
                                       pane, or with --json the pane, window, session
                                       and the agent's session. Run from an agent's
                                       pane, that pane owns the new agent (not with
                                       --no-owner): when its agent ends, the new one is
                                       flagged orphaned. --repo opens it in the git
                                       repository NAME in a group folder of the tmux
                                       option @agent_repo_root (ROOT/GROUP/NAME).
                                       Exit 3: a window NAME is open already; exit 4:
                                       --repo found no repository, or two
                   [--task ID --source S [--title T]]
                                       bind the window to a task, opened if new (a
                                       window NAME open already joins it too)
  tmux-agent send [--wait] [--timeout D] [--json] [--raw] [--start [--repo R]] TARGET [TEXT]
                                       type TEXT (else stdin) into the agent in TARGET (a
                                       pane, a window name, or SESSION:WINDOW), press
                                       Enter and wait for the agent to take it as its
                                       prompt; --wait prints its answer, the text of the
                                       turn's last message, once the turn ends. Text the
                                       input box takes as a command (/, !) needs --raw.
                                       An agent that works or waits on the user, or a
                                       draft in its input box, holds the text: it goes
                                       in once the agent idles at an empty box; without
                                       --wait send returns at once. --start starts the
                                       caller's own agent under the name TARGET when no
                                       agent has it, with no owner, in the caller's
                                       project folder or in repository R (as start's).
                                       Exit 3: the agent waits on the user (--wait); 4: no
                                       agent runs in TARGET; 5: the turn ended without an
                                       answer; 6: the agent took no prompt, or other
                                       text, or the held text was dropped; 130: interrupted
  tmux-agent clear [--timeout 10s] [--json] [TARGET]
                                       clear the conversation of the agent in TARGET (as
                                       send names it; the caller's by default) using its
                                       own built-in clear command, and wait until a fresh
                                       session is ready. Exit 3: the agent works, waits on
                                       the user, has a draft or is changing session; 4: no
                                       agent runs in TARGET; 6: the session did not clear
                                       in time; 130: interrupted
  tmux-agent adopt TARGET              make the caller's pane, where an agent runs, the
                                       owner of the agent in TARGET (as send names
                                       it), and clear its orphaned flag. Exit 4: no
                                       agent runs in TARGET
  tmux-agent read [--last N] [--json] TARGET
                                       the agent's last N answers (1), oldest first
  tmux-agent task end ID --source S [--close] [--json]
                                       forget a task; with --close, close its windows,
                                       the caller's own last (as close). Exit 4: no
                                       such task
  tmux-agent task list [--json]        the open tasks, their windows and roles
  tmux-agent jobs [--json] [TARGET]    active jobs across all agents (or one TARGET):
                                       native shells, monitors, timers, crons, and
                                       tmux-agent jobs
  tmux-agent job run [--target TARGET] [--name NAME] [--json] -- CMD [ARGS...]
                                       run CMD in the background owned by tmux-agent;
                                       survives a move and sends its exit and output to
                                       TARGET (the caller's pane by default)
  tmux-agent job watch [--target TARGET] [--name NAME] [--json] -- CMD [ARGS...]
                                       run a watcher whose stdout lines go to TARGET
  tmux-agent job give [--json] ID TARGET
                                       give a running tmux-agent job to another running
                                       agent (as send names it). Exit 4: no such job or
                                       no agent runs in TARGET
  tmux-agent job cancel [--json] ID    stop a running tmux-agent job. Exit 4: no such job
  tmux-agent schedule add --at TIME [--every E] [--to TARGET] [--json] [TEXT]
                                       give TEXT (else stdin) to the agent in TARGET (the
                                       caller's own by default) at TIME: HH:MM, tomorrow
                                       HH:MM, YYYY-MM-DD HH:MM, +30m, +24h or +3d. A
                                       closed agent's session is resumed for it. Use it
                                       for what must outlive your session; for a short
                                       wait within it, your own timer. --every repeats
                                       it from TIME on until rm: 30m, 2h, 1d, 2w or
                                       weekdays
                   --start AGENT [--name NAME] [--cwd DIR | --repo NAME]
                                       instead of --to: a new agent gets TEXT, in a
                                       window of its own, in your folder by default. It
                                       knows only TEXT
  tmux-agent schedule list [--json]    the open schedules
  tmux-agent schedule rm|run ID        remove a schedule, or give its prompt now
  tmux-agent procs [--all] [--json] [TARGET]
                                       non-agent processes running in agent boxes (live and
                                       detached); in a live box only those that left the
                                       agent's tree 60 s ago or more, with --all also the
                                       agent's own (tool calls, shells) and newer ones
  tmux-agent box kill [--json] BOX     stop every process in BOX (agent-<pid>.scope)
  tmux-agent box give [--json] SRC TARGET
                                       move non-agent processes from SRC (box or agent) into
                                       TARGET's box and tell TARGET what it now owns
  tmux-agent close [--json] NAME...    close every window with one of the names, in
                                       any session, the caller's own last; prints each.
                                       Run by its pane's agent, the caller's own window
                                       closes at the end of the agent's turn ("closing":
                                       "turn-end"); a turn that ends asking the user
                                       keeps it until the user saw it
  tmux-agent revive AGENT SESSION      resume a session through the launcher, as a
                                       restore types it; nothing when it is gone
  tmux-agent hook AGENT                handle one hook event (JSON on stdin)
  tmux-agent statusline AGENT          as the agent's status line command: take the
                                       context window and the usage limits from its input
                                       (JSON on stdin); prints nothing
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
  tmux-agent borders WINDOW            label lines on for a split window, off for one
                                       pane or a window with the panel
  tmux-agent renamed WINDOW [PANE]     give the window's agents its new name (the
                                       window-renamed and pane-focus-out hooks); with
                                       PANE, the pane the user left: its armed handoff
                                       looks again
  tmux-agent handoff undo [PANE]       take the pane (as send names it; the caller's
                                       by default) back to the session its last
                                       handoff left
  tmux-agent compact [--timeout 5m] [PANE]
                                       compact the context of the agent in the pane (as
                                       send names it; the caller's by default) its own
                                       way, and wait for the end; an agent with no way of
                                       its own moves to a new session. Exit 3: the agent
                                       works, waits on the user, has a draft or is
                                       changing session; 4: no agent runs in PANE; 6:
                                       the compaction did not end in time; 130:
                                       interrupted
  tmux-agent log [--window W] [--session ID] [--since 7d|Nh|YYYY-MM-DD|TIME|all] [--tail N] [--json] [--follow]
                                       what tmux-agent saw and did around the agents,
                                       oldest first: flags, sessions' starts and ends
                                       (with the transcript), sends, starts, closes,
                                       owners, tasks, moves, compactions, warm pings,
                                       renames and labels. No prompt or answer text.
                                       --session takes the start of an id. A line with
                                       no window takes its pane's last, and one with no
                                       session the pane's session; --json prints the
                                       lines as written, each with v, at and event.
                                       --since TIME takes RFC 3339, to the nanosecond.
                                       --tail N: the last N lines (0: none). --follow
                                       then prints each line as it is written, until
                                       SIGINT or SIGTERM (exit 0)
  tmux-agent shell-init SHELL [NAME...]  shell functions that start agents through run
  tmux-agent tmux-init                 set tmux-agent's hooks, at index [10], and the
                                       wheel over the status line, if not yours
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
  tmux-agent tokens spenders [--since ...] [--path FOLDER] [--top N] [--json]
                                       the sessions that cost most, with their subagents
                                       and runs, and why: dollars at list price (not what
                                       a subscription pays; ? for a model without one),
                                       calls, the main agent's context, the hit rate,
                                       the shares of reads, writes, output, subagents and
                                       runs, and the idle returns
  tmux-agent tokens idle [--since ...] [--by day|session] [--top N] [--json]
                                       the calls that came back to a session after over
                                       an hour and wrote its context to the cache again
  tmux-agent tokens moves [--since ...] [--top N] [--json]
                                       each move and skip of auto-handoff: the minutes
                                       from the old session's last call to the pane's
                                       next prompt, and what the move cost against no
                                       move (the handoff turn and the new session's
                                       first write, against the old context read, or
                                       written again after its hour)
  tmux-agent tokens mark [TEXT [--at TIME]] [--json]
                                       note that from now, or from TIME (YYYY-MM-DD
                                       [HH:MM] or RFC 3339), you do TEXT; without TEXT,
                                       list the marks
  tmux-agent tokens scan               only that read; tmux-init runs it
  tmux-agent dashboard [--period 24h|7d|30d] [--agent all|NAME] [--json]
                                       where the agents' spend goes at list price, and
                                       when each plan runs out: runway, spend by day and
                                       repository, models, cache, context size, subagents
                                       and keep-warm, the sessions that cost most; each
                                       block ends with what its numbers call for. Keys:
                                       1 7 3 the period, a the agent, j k scroll, q quit;
                                       or click a period or an agent in the header. It
                                       shows the tallies at once, and reads what the
                                       transcripts gained then and each minute
  tmux-agent resume [--popup CLIENT] [--pane PANE] [--json]
                                       every agent's sessions of the last 7 days that do
                                       not run now, to search and resume: enter in a new
                                       window, ctrl-o in the pane when it is at a shell
                                       prompt. Starts on the repository of PANE (the
                                       caller's); tab shows all. With --popup, in a popup
                                       on CLIENT
  tmux-agent watch AGENT PANE PID     keep the pane's flags, title, labels and context
                                       share live while process PID runs; the hooks
                                       and tmux-init start it for agents without one
  tmux-agent subagents fill AGENT SESSION TRANSCRIPT ID...
                                       the same for a few subagents of one session,
                                       waiting for their files; the hooks run it
  tmux-agent limits AGENT [PID]        log how much of AGENT's limits is used, for an
                                       agent that tells it only when asked (agy); at
                                       most once in 5 min, once process PID exited.
                                       The hooks run it
  tmux-agent --version
`
