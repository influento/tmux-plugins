#!/usr/bin/env bash
# Runs a warm ping beside a background shell on the real Claude Code, with
# bin/tmux-agent, on a tmux server of its own: after an upgrade of Claude
# Code, whose rewind must leave the shell and its notification alone. One
# agent on $WARM_MODEL (haiku), about 3 min, with the user's own settings.
# Everything it makes goes at the end, but with WARM_KEEP=1.
#
# shellcheck disable=SC2329 # wait_for, check and trap call the functions
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
model=${WARM_MODEL:-haiku}
unset TMUX TMUX_PANE CLAUDECODE CLAUDE_CODE_SESSION_ID CLAUDE_CODE_CHILD_SESSION CLAUDE_CODE_ENTRYPOINT TMUX_AGENT_RUN TMUX_AGENT_START

dir=$(mktemp -d)
mkdir -p "$dir"/{rt,st,bin,src}
chmod 700 "$dir/rt"
cp "$repo/bin/tmux-agent" "$dir/bin/"
project=$HOME/.claude/projects/${dir//[^a-zA-Z0-9]/-}-src
# The job's word, which the agent answers with once the job ends.
word=finished

# The user's way past dotfiles' headless-guard, set by hand for this run,
# reaches the sessions in the private server.
tm() {
  env -i CLAUDE_SCRIPTED_OK="${CLAUDE_SCRIPTED_OK:-}" HOME="$HOME" USER="$USER" LANG=C.UTF-8 TERM=xterm-256color SHELL=/bin/bash XDG_RUNTIME_DIR="$dir/rt" XDG_STATE_HOME="$dir/st" PATH="$dir/bin:$PATH" tmux -S "$dir/s" -f "$dir/tmux.conf" "$@"
}

clean_up() {
  local pid
  tm list-panes -a -F '#{pane_pid}' 2> /dev/null > "$dir/pids" || true
  while read -r pid; do kill -HUP "$pid" 2> /dev/null || true; done < "$dir/pids"
  sleep 3
  tm kill-server 2> /dev/null || true
  if [[ -n ${WARM_KEEP:-} ]]; then
    echo "kept: $dir and $project"
    return
  fi
  rm -rf "$project" "$dir"
}
trap clean_up EXIT

# The ping fires 5 s after the turn's last call: its cache lasts an hour.
cat > "$dir/tmux.conf" << CONF
set -g focus-events on
set -g @agent_handoff on
set -g @agent_handoff_lead 59m55s
set -g @agent_warm_min_tokens 0
run-shell '"$dir/bin/tmux-agent" tmux-init || true'
CONF

hook="{\"hooks\":[{\"type\":\"command\",\"command\":\"$dir/bin/tmux-agent hook claude\",\"timeout\":10}]}"
events=
for ev in SessionStart SessionEnd UserPromptSubmit PreToolUse PostToolUse PermissionRequest Notification Stop SubagentStart SubagentStop; do
  events+=${events:+,}"\"$ev\":[$hook]"
done
cat > "$dir/settings.json" << JSON
{"tui":"fullscreen","permissions":{"allow":["Bash"]},
 "statusLine":{"type":"command","command":"$dir/bin/tmux-agent statusline claude"},"hooks":{$events}}
JSON

opt() { tm display -p -t "$a" "#{$1}"; }
check() {
  if "${@:2}"; then
    echo "ok: $1"
  else
    echo "FAILED: $1"
    failed=1
  fi
}
failed=0
# wait_for WHAT SECONDS COMMAND...: waits until the command succeeds.
wait_for() {
  local i
  for ((i = 0; i < $2 * 4; i++)); do
    "${@:3}" > /dev/null 2>&1 && return
    sleep 0.25
  done
  echo "FAILED: no $1 in $2 s"
  grep -E 'keep|handoff' "$dir/st/tmux-agent/log" | tail -n 10 || true
  tm capture-pane -p -t "$a" | grep -v '^\s*$' | tail -n 20 || true
  exit 1
}
in_session() {
  tm capture-pane -p -t "$a" > "$dir/screen"
  if grep -q 'trust this folder' "$dir/screen"; then
    if grep -q '❯.*Yes' "$dir/screen"; then
      tm send-keys -t "$a" Enter
    else
      tm send-keys -t "$a" Down
    fi
    sleep 1
  fi
  [[ -n $(opt @agent_session) ]]
}
held_by_job() { [[ $(opt @agent_held) == tasks && $(opt @attention) == "done" ]]; }
logged() { grep -q "$1" "$dir/st/tmux-agent/log"; }
# last_answer: the text of the main agent's last answer.
last_answer() {
  jq -r 'select(.type == "assistant" and (.isSidechain | not)) | .message.content[]? | select(.type == "text") | .text' \
    "$project/$(opt @agent_session).jsonl" 2> /dev/null | tail -n 1
}
woken() { [[ $(last_answer) == *"$word"* && -z $(opt @agent_held) && $(opt @attention) == "done" ]]; }

cmd="env PATH=$dir/bin:\$PATH TMUX_AGENT_DEBUG=1 $dir/bin/tmux-agent run --then-shell /bin/bash claude --setting-sources project,local --strict-mcp-config --settings $dir/settings.json --model $model"
tm new-session -d -s wj -n wj-a -x 150 -y 40 -c "$dir/src" "$cmd"
a=$(tm display -p -t wj:wj-a '#{pane_id}')
wait_for "session" 60 in_session
sleep 2
claude --version

tm send-keys -t "$a" -l "Run this command with the Bash tool in the background (run_in_background true): sleep 120; echo $word. Then reply with only: started. When it completes, reply with only what it printed."
sleep 0.5
tm send-keys -t "$a" Enter
wait_for "turn held by its job" 60 held_by_job
echo "ok: the turn ended, held by its job"
wait_for "ping typed" 30 logged "keep $a: typed"
wait_for "ping taken back" 60 logged "keep $a: warmed session"
echo "ok: the ping went in and was taken back"
check "the turn is still held by its job" held_by_job
check "no skip" bash -c "! grep -q 'skipped' '$dir/st/tmux-agent/log'"
wait_for "the job's notification and its answer" 200 woken
echo "ok: the job's end woke the agent, which answered $word"

grep -E 'keep|handoff' "$dir/st/tmux-agent/log" | cut -c1-200
exit "$failed"
