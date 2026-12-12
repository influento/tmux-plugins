#!/usr/bin/env bash
# Runs a prompt held behind the user's draft on the real Claude Code, with
# bin/tmux-agent, on a tmux server of its own: after an upgrade of Claude
# Code, whose input box the hold reads. One agent, four short turns on
# $HELD_MODEL (haiku), with the user's own settings (vim mode or not).
# Everything it makes goes at the end, but with HELD_KEEP=1.
#
# shellcheck disable=SC2329 # wait_for, check and trap call the functions
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
model=${HELD_MODEL:-haiku}
unset TMUX TMUX_PANE CLAUDECODE CLAUDE_CODE_SESSION_ID CLAUDE_CODE_CHILD_SESSION CLAUDE_CODE_ENTRYPOINT TMUX_AGENT_RUN TMUX_AGENT_START

dir=$(mktemp -d)
mkdir -p "$dir"/{rt,st,bin,src}
chmod 700 "$dir/rt"
cp "$repo/bin/tmux-agent" "$dir/bin/"
project=$HOME/.claude/projects/${dir//[^a-zA-Z0-9]/-}-src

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
  if [[ -n ${HELD_KEEP:-} ]]; then
    echo "kept: $dir and $project"
    return
  fi
  rm -rf "$project" "$dir"
}
trap clean_up EXIT

cat > "$dir/tmux.conf" << CONF
set -g focus-events on
run-shell '"$dir/bin/tmux-agent" tmux-init || true'
CONF

hook="{\"hooks\":[{\"type\":\"command\",\"command\":\"$dir/bin/tmux-agent hook claude\",\"timeout\":10}]}"
events=
for ev in SessionStart SessionEnd UserPromptSubmit PreToolUse PostToolUse PermissionRequest Notification Stop SubagentStart SubagentStop; do
  events+=${events:+,}"\"$ev\":[$hook]"
done
cat > "$dir/settings.json" << JSON
{"tui":"fullscreen","statusLine":{"type":"command","command":"$dir/bin/tmux-agent statusline claude"},"hooks":{$events}}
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
  grep prompt "$dir/st/tmux-agent/log" | tail -n 10 || true
  tm capture-pane -p -t "$a" | grep -v '^\s*$' | tail -n 20 || true
  exit 1
}
# prompt ARGS...: tmux-agent send from the sender's pane.
prompt() {
  env -i PATH="$dir/bin:$PATH" HOME="$HOME" XDG_RUNTIME_DIR="$dir/rt" XDG_STATE_HOME="$dir/st" \
    TMUX="$dir/s,$(tm display -p '#{pid}'),0" TMUX_PANE="$b" "$dir/bin/tmux-agent" send "$@"
}
insert_mode() { tm capture-pane -p -t "$a" | grep -q -- '-- INSERT --'; }
# draft TEXT: the user types TEXT into the input box (in vim mode, in
# insert mode), and pauses.
draft() {
  if [[ -n $vim ]] && ! insert_mode; then
    tm send-keys -t "$a" i
    sleep 0.3
  fi
  tm send-keys -t "$a" -l "$1"
  sleep 2.5
}
says_held() { prompt ph-a "$1" 2>&1 | grep -q held; }
# box_has TEXT: the input box's first line holds TEXT (Claude Code draws a
# no-break space after the ❯).
box_has() { tm capture-pane -p -t "$a" | grep -q "^❯.$1"; }
held_flag() { [[ $(opt @attention) == needs-you && $(opt @attention_reason) == *"waits behind your draft" ]]; }
none_held() { [[ -z $(opt @agent_prompt_held) ]]; }
flag_is() { [[ $(opt @attention) == "$1" ]]; }
# answers: the main agent's answers, in order.
answers() {
  jq -r 'select(.type == "assistant" and (.isSidechain | not)) | .message.content[]? | select(.type == "text") | .text' \
    "$project/$(opt @agent_session).jsonl" 2> /dev/null | tr '\n' ' '
}
answers_are() { [[ $(answers) == "$1 " ]]; }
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

cmd="env PATH=$dir/bin:\$PATH TMUX_AGENT_DEBUG=1 $dir/bin/tmux-agent run --then-shell /bin/bash claude --setting-sources project,local --strict-mcp-config --settings $dir/settings.json --model $model"
tm new-session -d -s ph -n ph-a -x 150 -y 40 -c "$dir/src" "$cmd"
tm new-window -d -t ph: -n ph-b -c "$dir/src"
a=$(tm display -p -t ph:ph-a '#{pane_id}')
b=$(tm display -p -t ph:ph-b '#{pane_id}')
wait_for "session" 60 in_session
sleep 2
claude --version
vim=
insert_mode && vim=1

echo "== a draft, then cleared"
draft "half a sentence"
check "prompt says held" says_held "Reply with exactly: PONG-1, no tools"
check "the draft stands" box_has "half a sentence"
check "needs-you with the reason" held_flag
sleep 6 # past the held prompt's first look
check "the draft still stands" box_has "half a sentence"
check "nothing typed meanwhile" test "$(answers)" = ""
tm send-keys -t "$a" C-c
wait_for "delivery after the clear" 25 none_held
wait_for "its turn's end" 60 flag_is "done"
wait_for "its answer" 20 answers_are "PONG-1"

echo "== a draft${vim:+ left in normal mode}, then sent"
draft "Reply with exactly: DRAFT-2, no tools"
if [[ -n $vim ]]; then
  tm send-keys -t "$a" Escape
  sleep 0.5
fi
prompt ph-a "Reply with exactly: PONG-2, no tools"
check "needs-you with the reason" held_flag
tm send-keys -t "$a" Enter
wait_for "delivery after the draft's turn" 60 none_held
wait_for "its turn's end" 60 flag_is "done"
wait_for "both answers, the draft's first" 20 answers_are "PONG-1 DRAFT-2 PONG-2"

echo "== prompt --wait, the draft cleared"
draft "some draft"
prompt --wait --timeout 60s ph-a "Reply with exactly: PONG-3, no tools" > "$dir/wait.out" 2>&1 &
waiter=$!
sleep 1
tm send-keys -t "$a" C-c
code=0
wait "$waiter" || code=$?
check "prompt --wait exits 0 with the answer" test "$code $(cat "$dir/wait.out")" = "0 PONG-3"

grep prompt "$dir/st/tmux-agent/log" | cut -c1-200
exit "$failed"
