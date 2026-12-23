# tmux-plugins

Custom tmux plugins, and jobgate, written in Go, released together as static
binaries through GitHub Releases. Linux amd64 and arm64. No dependencies beyond tmux
(and fzf for the agent pickers).

## Plugins

### tmux-warp

A [flash.nvim](https://github.com/folke/flash.nvim)-style jump tool for tmux.
Captures the visible pane content, lets you search for text, highlights
matches with rainbow-colored labels, and jumps the cursor to the selected
match in tmux copy mode.

**Features:** distance-based label assignment, auto-jump on single match,
rainbow labels (Catppuccin Mocha).

### tmux-agent

Shows what each agent pane needs: flags on windows and borders, counts in the
status bar, a side panel (`prefix f`) with two views on Tab (each session's
agent windows, then its other windows dimmed, or the agents by state, each
with its labels: the branch, and what tools report through `tmux-agent
report`) and a jump key, desktop notifications, and a popup (`prefix u`)
that finds an old session of any agent by its words and resumes it. Agents start
through one launcher; Claude Code is the first integration.
`tmux-agent --help` lists the subcommands.

Tools start agents in windows of their own and close them through
tmux-agent, not tmux: `tmux-agent start --name NAME --cwd DIR -- claude
ARGS` opens the window in the background and returns once the agent's
session started (exit 3 when a window NAME is open), and `tmux-agent close
NAME` closes it. Their `--json` output carries a `version` field.
A tool that runs several agents for one unit of work binds them to a task:
`start --task ID --source S --title T` (each window), `task end ID --source
S [--close]`, `task list [--json]`. The panel shows a task's windows as one
row, with the role that matters now; agents group by repository.

One agent drives another as the user would: `tmux-agent send --wait
NAME "TEXT"` types the prompt into the agent in window NAME (or
`SESSION:WINDOW`, or a pane id), presses Enter and prints the answer, the
text of the turn's last message, once the turn ends. Without TEXT it reads
stdin. A text to an agent that works or waits on you, or whose input box
holds your draft, waits until the agent idles at an empty box; a draft's
wait shows needs-you. `--start` starts an agent under NAME when none has
it. Each agent is told the other agents' names as they change.
`tmux-agent read [--last N] NAME` prints the last answers. Both work over ssh on
another machine's agents.

`tmux-agent schedule add --at "tomorrow 10:00" --to NAME "TEXT"` gives the
agent in window NAME a prompt at a set time: typed as `send` types it,
or, when the agent was closed meanwhile, into its resumed session. With
`--start claude --repo REPO` (or `--cwd DIR`) in place of `--to`, a new agent
starts for it in a window of its own. `--every 1d` (`30m`, `2h`, `2w`,
`weekdays`) repeats it from that time on, until `rm ID`. Agents schedule both the same way, for
themselves too. What came
due while the machine was off goes in after the next login. `schedule list`,
`rm ID` and `run ID` do the rest, and the panel lists the open ones with the time left. Closing an agent keeps its
schedules, and a notification says so. It needs
a systemd user session.

The panel shows how full each agent's context is: the tokens of its last
call over the point where Claude Code compacts. For each session's exact
context window, make tmux-agent Claude Code's status line command, in
Claude Code's `settings.json`:

```json
"statusLine": { "type": "command", "command": "tmux-agent statusline claude" }
```

It prints nothing; Claude Code keeps an empty row for it. It also logs how
much of your 5-hour and 7-day limits is used, at each change, to
`usage.jsonl` in `~/.local/state/tmux-agent`. `tmux-agent tokens mark TEXT`
notes there (`marks.jsonl`) when you began to work in another way. Without
the status line tmux-agent takes the window from Claude Code's model catalog, which is too
long for a model whose 1M window is an opt-in.

The panel is a tmux pane at the left edge, full height, 40 columns, that
follows its client to every window and session; the same key closes it.
`tmux-agent tmux-init` sets its hooks. These keys move the panel and switch
in one step, so tmux draws once; with no panel open they do what tmux's
own keys do. It also binds the wheel over the status line, where that still
does what tmux's own binding does: with the panel open, a fast turn goes
straight to the window it ends on. With the focus in the panel, `|` and `-` split the main pane
you had last, in its folder:

```tmux
bind f run-shell -b "tmux-agent popup #{client_name}"
bind u run-shell -b "tmux-agent resume --popup '#{client_name}'"
bind n if -F '#{@sidebar_open}' "run-shell \"tmux-agent sidebar step '#{client_name}' +\"" 'next-window'
bind p if -F '#{@sidebar_open}' "run-shell \"tmux-agent sidebar step '#{client_name}' -\"" 'previous-window'
bind 1 if -F '#{@sidebar_open}' "run-shell \"tmux-agent sidebar step '#{client_name}' 1\"" 'select-window -t :=1'
# ... the same for 2 to 9
bind | if -F '#{&&:#{@sidebar_client},#{P:#{?#{==:#{pane_id},#{@sidebar_last}},1,}}}' "run-shell -C \"select-pane -t #{@sidebar_last} ; split-window -h -c '##{pane_current_path}'\"" 'split-window -h -c "#{pane_current_path}"'
bind - if -F '#{&&:#{@sidebar_client},#{P:#{?#{==:#{pane_id},#{@sidebar_last}},1,}}}' "run-shell -C \"select-pane -t #{@sidebar_last} ; split-window -v -c '##{pane_current_path}'\"" 'split-window -v -c "#{pane_current_path}"'
bind Space if -F '#{@sidebar_open}' "run-shell \"tmux-agent sidebar layout '#{client_name}' next\"" 'next-layout'
bind M-1 if -F '#{@sidebar_open}' "run-shell \"tmux-agent sidebar layout '#{client_name}' even-horizontal\"" 'select-layout even-horizontal'
# ... M-2 even-vertical, M-3 main-horizontal, M-4 main-vertical, M-5 tiled
# optional: your theme's palette, Catppuccin Mocha where unset: red, peach,
# yellow, green, teal, blue, mauve, pink, lavender, text, subtext0, overlay0
# to overlay2, surface0, base
set -g @color_red '#f38ba8'
# optional: no label line above the panes of a split window
set -g @attention_borders off
```

### tmux-revive

Saves all of tmux on every change and restores it after a restart: sessions,
windows, layouts, names, folders, programs (nvim, less, man, ssh, ...),
scrollback, and each pane's `@revive_cmd`, which tmux-agent sets to resume an
agent's conversation. Whatever closes tmux from outside (a reboot, logout,
`kill-server`, a crash) comes back in full; what you close inside tmux stays
closed. Scrollback is captured every `@revive_scrollback_interval` (300 s),
and with systemd 257 or later also as a reboot, poweroff or logout starts, so
nothing printed before it is lost. `tmux-revive --help` lists the subcommands.

```tmux
# last lines of tmux.conf: tmux-revive's hooks, at index [20]
run-shell 'command -v tmux-revive >/dev/null && tmux-revive tmux-init || true'
bind C-r run-shell 'tmux-revive restore'
bind X confirm-before "run-shell 'tmux-revive forget-session \"#S\"; tmux kill-session -t \"=#S\"'"
```

The terminal runs `tmux-revive attach` instead of `tmux new-session -A`: it
restores once per server, before any shell starts, then attaches. When the
tmux server does not answer, it exits 3 with the reason instead, so the
terminal's script can start a plain shell. After the server died under a
client, `tmux-revive attach --reattach` in the same terminal restores and
lands on the session that terminal had. `tmux-revive stop` stops tmux on
purpose: it saves and captures first, and the windows that were open close
instead of restoring; the next terminal you open restores as always. In zsh,
`eval "$(tmux-revive shell-init zsh)"` saves the folder on each `cd`.

### jobgate

Lets the agents on one machine share it. Run each heavy job (a gate, a
build, a test suite) as `jobgate run -- CMD`: it starts at once at nice 19,
beside the others, and waits only while the machine is full (then the
shortest job goes first) or a precise measurement runs. Run that
measurement as `jobgate run --exclusive -- CMD`: no new job starts, the
running ones end first, and the others go on when it ends or after `--max`
(20m). No job waits more than `--wait-max` (30m), and a job whose holder
died waits for nothing. `jobgate status` shows who runs and who waits and
why, `jobgate stats` each job's wait and run times. In a tmux pane the wait
shows as the pane's label in tmux-agent's panel.

## Installation

Each release carries every binary for both architectures, `tmux-warp.sh`,
and `SHA256SUMS`. Pin a version and check the files against it:

```bash
version=v0.2.0 arch=amd64
base=https://github.com/influento/tmux-plugins/releases/download/$version
cd "$(mktemp -d)"
curl -fsSLO "$base/SHA256SUMS"
curl -fsSLO "$base/tmux-warp-linux-$arch"
curl -fsSLO "$base/tmux-warp.sh"
sha256sum --check --ignore-missing SHA256SUMS
install -m 0755 "tmux-warp-linux-$arch" ~/.local/bin/tmux-warp
install -m 0755 tmux-warp.sh ~/.local/bin/tmux-warp.sh
```

Then bind it in your `tmux.conf`:

```tmux
bind s run-shell '~/.local/bin/tmux-warp.sh'
```

The binding works in the foreground and with `run-shell -b`.

## Building from source

```bash
make build        # bin/tmux-warp, bin/tmux-agent, bin/tmux-revive, bin/jobgate
make test         # go vet, gofmt check, unit and tmux integration tests
make dev          # link the builds into ~/.local/bin (make undev reverses it)
```

The integration tests start private tmux servers in a sandbox; they need
`tmux` and `script` (util-linux) and skip without them.

## License

MIT
