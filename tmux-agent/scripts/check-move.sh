#!/usr/bin/env bash
# Runs auto-handoff's move on the real Claude Code, with bin/tmux-agent, on
# a tmux server of its own: before a release, and after an upgrade of Claude
# Code, whose hooks, transcripts, jobs and input box the move relies on. Two
# agents, a few short turns on $MOVE_MODEL (haiku), about 7 min: the last
# section waits for jobs to fire. Everything it makes goes
# at the end, but with MOVE_KEEP=1.
#
# shellcheck disable=SC2329 # wait_for, check and trap call the functions
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
model=${MOVE_MODEL:-haiku}
unset TMUX TMUX_PANE CLAUDECODE CLAUDE_CODE_SESSION_ID CLAUDE_CODE_CHILD_SESSION CLAUDE_CODE_ENTRYPOINT TMUX_AGENT_RUN TMUX_AGENT_START

dir=$(mktemp -d)
mkdir -p "$dir"/{h,rt,st,bin,src/a,src/b}
chmod 700 "$dir/rt"
cp "$repo/bin/tmux-agent" "$dir/bin/"
projects=$HOME/.claude/projects/${dir//[^a-zA-Z0-9]/-}-src
tag=mv$$

# The user's way past dotfiles' headless-guard, set by hand for this run,
# reaches the sessions in the private server.
tm() {
  env -i CLAUDE_SCRIPTED_OK="${CLAUDE_SCRIPTED_OK:-}" HOME="$HOME" USER="$USER" LANG=C.UTF-8 TERM=xterm-256color SHELL=/bin/bash XDG_RUNTIME_DIR="$dir/rt" XDG_STATE_HOME="$dir/st" PATH="$dir/bin:$PATH" tmux -S "$dir/s" -f "$dir/tmux.conf" "$@"
}

clean_up() {
  local f pid
  [[ -n ${watcher:-} ]] && kill "$watcher" 2> /dev/null
  tm list-panes -a -F '#{pane_pid}' 2> /dev/null > "$dir/pids" || true
  while read -r pid; do kill -HUP "$pid" 2> /dev/null || true; done < "$dir/pids"
  sleep 3
  tm kill-server 2> /dev/null || true
  if [[ -n ${MOVE_KEEP:-} ]]; then
    echo "kept: $dir and $projects-*"
    return
  fi
  for f in "$projects"-?/*.jsonl; do
    [[ -e $f ]] && rm -rf "$HOME/.local/state/handoff/$(basename "$f" .jsonl)"
  done
  rm -rf "$projects-a" "$projects-b" "$dir"
}
trap clean_up EXIT

cat > "$dir/tmux.conf" << CONF
set -g focus-events on
set -g @agent_handoff_lead 59m55s
set -g @agent_handoff_min_tokens 0
set -g @agent_handoff_prompt "Use no tools. Answer with only this block, filled in: a line '~~~handoff', then what this session knows in two lines, then the numbers 1 to 60 one per line, then a line '~~~'."
run-shell 'HOME="$dir/h" "$dir/bin/tmux-agent" tmux-init || true'
CONF

hook="{\"hooks\":[{\"type\":\"command\",\"command\":\"$dir/bin/tmux-agent hook claude\",\"timeout\":10}]}"
# Each Stop's input, one line after its time in ms, for jobs_report.
cat > "$dir/bin/note-stop" << 'SH'
#!/usr/bin/env bash
set -euo pipefail
printf '%s %s\n' "$(date +%s%3N)" "$(tr -d '\n')" >> "$1"
SH
chmod +x "$dir/bin/note-stop"
note="{\"hooks\":[{\"type\":\"command\",\"command\":\"$dir/bin/note-stop $dir/stops\",\"timeout\":10}]}"
events=
# A turn ends only once the gate is gone: what comes meanwhile is held.
gate="{\"hooks\":[{\"type\":\"command\",\"command\":\"while [ -e $dir/gate ]; do sleep 0.5; done\",\"timeout\":200}]}"
for ev in SessionStart SessionEnd UserPromptSubmit PreToolUse PostToolUse PermissionRequest Notification Stop SubagentStart SubagentStop; do
  groups=$hook
  [[ $ev == Stop ]] && groups+=,$gate,$note
  events+=${events:+,}"\"$ev\":[$groups]"
done
cat > "$dir/settings.json" << JSON
{"tui":"fullscreen","permissions":{"allow":["Read","Bash","SendMessage","ToolSearch","CronCreate","CronList","CronDelete","ScheduleWakeup"]},
 "statusLine":{"type":"command","command":"$dir/bin/tmux-agent statusline claude"},"hooks":{$events}}
JSON

# say AGENT TEXT: types a prompt, as the user does.
say() {
  tm send-keys -t "mv:$tag-$1" -l "$2"
  sleep 0.5
  tm send-keys -t "mv:$tag-$1" Enter
}
opt() { tm display -p -t "mv:$tag-$1" "#{$2}"; }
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
  tail -n 40 "$dir/st/tmux-agent/log" | grep handoff || true
  local n
  for n in a b; do
    echo "-- pane $n:"
    tm capture-pane -p -t "mv:$tag-$n" | grep -v '^\s*$' | tail -n 20 || true
  done
  echo "-- b's transcript, its last rows:"
  tail -n 12 "$(printf '%s-b/%s.jsonl' "$projects" "$(opt b @agent_session)")" 2> /dev/null | cut -c1-400 || true
  exit 1
}
flag_is() { [[ $(opt "$1" @attention) == "$2" ]]; }
# answered SESSION TEXT: whether the turn of the last prompt TEXT has its last
# row written; there is no transcript before the first prompt.
answered() {
  { cat "$(transcript "$1")" 2> /dev/null || true; } | jq -se --arg text "$2" '
    (map(.type == "user" and .message.content == $text) | rindex(true)) as $at
    | $at != null and any(.[$at:][]; .subtype == "turn_duration")'
}
# ask AGENT TEXT: a prompt, to the end of its turn. The flag's end comes
# before Claude Code writes the answer.
ask() {
  local session
  session=$(opt "$1" @agent_session)
  say "$1" "$2"
  wait_for "turn of $1" 20 flag_is "$1" working
  wait_for "end of the turn of $1" 120 flag_is "$1" "done"
  wait_for "answer of $1" 20 answered "$session" "$2"
}
session_is() { [[ $(opt a @agent_session) == "$1" ]]; }
session_is_not() { [[ -n $(opt a @agent_session) && $(opt a @agent_session) != "$1" ]]; }
transcript() { printf '%s-a/%s.jsonl' "$projects" "$1"; }
# answer SESSION: the last answer of its main agent.
answer() {
  jq -rs '[.[] | select(.type == "assistant" and (.isSidechain | not)) | .message.content[]? | select(.type == "text") | .text] | last' "$(transcript "$1")"
}
answer_has() { answer "$1" | grep -qi "$2"; } # a model capitalizes as it likes
# prompts SESSION: what the model saw as prompts.
prompts() { jq -r 'select(.type == "user") | .message.content | if type == "string" then . else (.[]? | .text? // empty) end' "$(transcript "$1")"; }
no_prompt() { ! prompts "$1" | grep -q "$2"; }
contexts() { jq -r 'select(.attachment.type == "hook_additional_context") | .attachment.content[]' "$(transcript "$1")"; }
context_has() { contexts "$1" | grep -q "$2"; }
step_is() { [[ $(jq -r .step "$HOME/.local/state/handoff/$1/move.json") == "$2" ]]; }
held_has() { grep -q "$2" "$HOME/.local/state/handoff/$1/held.jsonl"; }
# waits_in SESSION TEXT: a message that came while the turn's end is held;
# its hook runs after that.
waits_in() { jq -r 'select(.type == "queue-operation") | .content // empty' "$(transcript "$1")" | grep -q "$2"; }
delivered_has() { grep -q "$2" "$HOME/.local/state/handoff/$1/delivered.jsonl"; }
label_has() { opt a @labels | grep -q "$1"; }
# one_line: the text with every run of white space one space: Claude Code
# wraps a line wider than the pane, with an indent.
# watch_named: notes each live Claude Code process that a's name addresses,
# as its file in the sessions folder says, ten times a second: a run there
# lasts about a second. Of each it keeps what tells where it came from.
watch_named() {
  local f files
  mkdir -p "$dir/seen"
  while :; do
    mapfile -t files < <(grep -l "\"name\": *\"$tag-a\"" "$HOME"/.claude/sessions/*.json 2> /dev/null || true)
    for f in "${files[@]}"; do
      echo "$f" >> "$dir/named"
      [[ -e $dir/seen/${f##*/} ]] || note_process "$(basename "$f" .json)" "$f" > "$dir/seen/${f##*/}" 2>&1 || true
    done
    sleep 0.1
  done
}
# note_process PID FILE: the process's session file, and the command line
# and Claude Code and tmux variables (none that holds a secret) of it and
# of the processes above it.
note_process() {
  local pid=$1 i
  echo "== $2"
  cat "$2"
  echo
  for i in 1 2 3 4; do
    [[ -r /proc/$pid/cmdline ]] || return 0
    echo "-- pid $pid: $(tr '\0' ' ' < "/proc/$pid/cmdline")"
    tr '\0' '\n' < "/proc/$pid/environ" | grep -E '^(CLAUDE|TMUX)' | grep -viE 'token|key|secret|auth' || true
    pid=$(sed 's/.*) //' "/proc/$pid/stat" | cut -d' ' -f2)
  done
}
# one_named: one process had a's name; two make a peer's message to it fail.
one_named() {
  [[ $(sort -u "$dir/named" | wc -l) == 1 ]] && return
  sort -u "$dir/named"
  cat "$dir"/seen/*
  return 1
}
one_line() { tr -s '[:space:]' ' ' | sed 's/^ //; s/ $//'; }
# screen_shows_handoff AGENT: the session, scrolled up to its start, holds the
# first and the last line of the handoff after the header of the line the
# move shows. The fullscreen TUI (the user's) keeps the session itself, on
# the alternate screen: PageUp scrolls it, tmux's history stays empty.
max_pages=30 # the 60-line handoff takes 3
screen_shows_handoff() {
  local pane=mv:$tag-$1 body first last shown
  body=$(sed '1,/^$/d' "$HOME/.local/state/handoff/$old/handoff.md" | grep -v '^\s*$')
  first=$(head -n 1 <<< "$body" | sed 's/^[-#* ]*//' | one_line)
  last=$(tail -n 1 <<< "$body" | sed 's/^[-#* ]*//' | one_line)
  local all=
  for _ in $(seq 1 "$max_pages"); do
    all=$(tm capture-pane -p -J -t "$pane")$'\n'$all
    grep -q 'Claude Code v' <<< "$all" && break
    tm send-keys -t "$pane" PPage
    sleep 0.5
  done
  tm send-keys -t "$pane" C-End
  shown=$(sed -n '/tmux-agent auto-handoff/,$p' <<< "$all" | one_line)
  [[ $shown == *"$first"* && $shown == *"$last"* ]] && return
  printf 'first: %s\nlast: %s\nshown: %s\n' "$first" "$last" "${shown:0:3000}"
  return 1
}
job_count() { jq -r '.new_jobs | length' "$HOME/.local/state/handoff/$old/move.json"; }
# in_session AGENT: whether it runs; answers its question on a new folder.
in_session() {
  tm capture-pane -p -t "mv:$tag-$1" > "$dir/screen"
  if grep -q 'trust this folder' "$dir/screen"; then
    if grep -q '❯.*Yes' "$dir/screen"; then
      tm send-keys -t "mv:$tag-$1" Enter
    else
      tm send-keys -t "mv:$tag-$1" Down
    fi
    sleep 1
  fi
  [[ -n $(opt "$1" @agent_session) ]]
}

for n in a b; do
  cmd="env PATH=$dir/bin:\$PATH TMUX_AGENT_DEBUG=1 $dir/bin/tmux-agent run --then-shell /bin/bash claude --setting-sources project,local --strict-mcp-config --settings $dir/settings.json --permission-mode acceptEdits --model $model"
  if [[ $n == a ]]; then
    tm new-session -d -s mv -n "$tag-a" -x 150 -y 44 -c "$dir/src/a" "$cmd"
  else
    tm new-window -d -t mv: -n "$tag-b" -c "$dir/src/b" "$cmd"
  fi
done
for n in a b; do wait_for "session of $n" 60 in_session "$n"; done
sleep 2
claude --version

echo "== a move, with a peer's message, the user's own and a job"
ask a "Remember: the owner is KIWI. Then call CronCreate once: cron '0 9 1 1 *', prompt 'yearly check', recurring. Reply ok."
old=$(opt a @agent_session)
tm set -p -t "mv:$tag-a" @agent_handoff move
say a "Reply ok, no tools." # arms the pane
wait_for "move" 60 step_is "$old" typed
watch_named &
watcher=$!
touch "$dir/gate"
say b "Load SendMessage with ToolSearch, then send the session named $tag-a exactly: 'The limit is 250.' Nothing else."
say a "The colour is teal."
wait_for "the user's prompt held" 25 held_has "$old" teal
wait_for "the peer's message" 60 waits_in "$old" 'limit is 250'
rm "$dir/gate"
wait_for "new session" 120 session_is_not "$old"
new=$(opt a @agent_session)
kill "$watcher"
watcher=
check "one agent under the pane's name during the move" one_named
wait_for "delivery" 60 delivered_has "$new" 'limit is 250'
tm set -p -t "mv:$tag-a" @agent_handoff off
wait_for "end of the first turn" 120 flag_is a "done"
check "the old session saw no held prompt" no_prompt "$old" teal
check "the new session holds the handoff" context_has "$new" 'Handoff from the previous session'
check "screen shows the handoff" screen_shows_handoff a
check "it got the user's prompt" context_has "$new" 'colour is teal'
check "its job came" test "$(job_count)" = 1
ask a "One line, no tools: the owner, the limit, the colour?"
for word in KIWI 250 teal; do check "it knows $word" answer_has "$new" "$word"; done

echo "== undo"
env -i PATH="$dir/bin:$PATH" HOME="$HOME" XDG_RUNTIME_DIR="$dir/rt" XDG_STATE_HOME="$dir/st" TMUX="$dir/s,1,0" tmux-agent handoff undo "$(opt a pane_id)"
wait_for "old session" 30 session_is "$old"
sleep 2
ask a "Call CronList. Reply with how many jobs there are, as 'jobs: N', and the owner."
check "the old session has one job" answer_has "$old" 'jobs: 1'
check "it knows the owner" answer_has "$old" KIWI

echo "== a move that stops"
tm set -g @agent_handoff_timeout 30s
tm set -p -t "mv:$tag-a" @agent_handoff move
say a "Reply ok, no tools."
wait_for "move" 60 step_is "$old" typed
touch "$dir/gate"
say b "Load SendMessage with ToolSearch, then send the session named $tag-a exactly: 'The shape is round.' Nothing else."
say a "The size is nine."
wait_for "the user's prompt held" 25 held_has "$old" 'size is nine'
wait_for "the peer's message" 60 waits_in "$old" 'shape is round'
wait_for "stop" 60 label_has 'not done in 30s'
tm set -p -t "mv:$tag-a" @agent_handoff off
rm "$dir/gate"
wait_for "delivery to the old session" 60 delivered_has "$old" 'size is nine'
sleep 5 # the two messages can be a turn each
wait_for "end of its turn" 120 flag_is a "done"
check "the pane is in its old session" session_is "$old"
ask a "One line, no tools: the shape and the size?"
check "it knows the peer's message" answer_has "$old" round
check "it knows the user's prompt" answer_has "$old" 'nine\|9'

# handoffs FILTER: what the handoff log's lines but the skips say.
handoffs() { jq -c 'select(.what != "skipped")' "$dir/st/tmux-agent/handoffs.jsonl" | jq -rs "$1"; }
handoff_log_is_whole() {
  [[ $(handoffs 'map(.what) | join(" ")') == "moved prompt turn undone stopped" ]] &&
    [[ $(handoffs '.[0:4] | map(.old + " " + .new) | unique | join(" ")') == "$old $new" ]] &&
    [[ $(handoffs 'map(.trigger) | unique | join(" ")') == idle ]] &&
    [[ $(handoffs '.[1].from') == tmux-agent ]] &&
    [[ $(handoffs '.[0].context_before > 0 and .[2].context_after > 0') == true ]] &&
    [[ $(handoffs '.[4].why') == "not done in 30s" ]]
}
check "the handoff log has the move, its first prompt, the undo and the stop" handoff_log_is_whole

echo "== a moved session resumed before its first prompt"
# A restart (an upgrade, tmux-revive) ends the agent and resumes its
# session. b has no job: a job's carry row follows the move's line, and keeps
# it on the rows a resume shows.
tm set -gu @agent_handoff_timeout
old=$(opt b @agent_session)
tm set -p -t "mv:$tag-b" @agent_handoff move
say b "Reply ok, no tools."
# moved_to: the pane is in the session the move's line names. In the
# switch the pane has no session for a moment, and the line can come later.
moved_to() {
  local session
  session=$(opt b @agent_session)
  [[ -n $session && $(jq -r --arg old "$old" 'select(.what == "moved" and .old == $old) | .new' "$dir/st/tmux-agent/handoffs.jsonl") == "$session" ]]
}
wait_for "b's move" 120 moved_to
tm set -p -t "mv:$tag-b" @agent_handoff off
new=$(opt b @agent_session)
sleep 2 # the switch's own rows
say b "/exit"
shell_prompt() { [[ $(opt b pane_current_command) == bash ]]; }
wait_for "the agent's end" 30 shell_prompt
tm send-keys -t "mv:$tag-b" -l "${cmd/--model/--resume $new --model}"
tm send-keys -t "mv:$tag-b" Enter
resumed() { [[ $(opt b @agent_session) == "$new" ]]; }
wait_for "the resumed session" 60 resumed
sleep 3 # its first screen
check "a resumed session shows the handoff" screen_shows_handoff b

echo "== jobs that fire after a move"
# Both come about 5 min ahead: a one-shot due within 2 min makes the move
# wait for it. Claude Code fires a one-shot at :00 or :30 up to 90 s early.
at=+5
(($(date -d "$at min" +%-M) % 30 == 0)) && at=+6
cron=$(date -d "$at min" '+%-M %-H %-d %-m *')
ask a "Call CronCreate once: cron '$cron', prompt 'Reply FIG-FIRED, no tools.', recurring false. Reply ok."
say a "/loop Reply PLUM-TICK and nothing else, no tools. Then call ScheduleWakeup with delaySeconds 240 to come back."
wait_for "turn of the loop" 20 flag_is a working
wait_for "end of the turn of the loop" 120 flag_is a "done"
old=$(opt a @agent_session)
tm set -p -t "mv:$tag-a" @agent_handoff move
say a "Reply ok, no tools."
wait_for "a's move" 120 session_is_not "$old"
tm set -p -t "mv:$tag-a" @agent_handoff off
new=$(opt a @agent_session)
# fires SESSION: how many times each job's prompt came: a fired cron's row
# is its prompt, a wakeup's the /loop command again.
fires() {
  jq -rs '[.[] | select(.type == "user") | .message.content | strings]
    | "\(map(select(. == "Reply FIG-FIRED, no tools.")) | length) \(map(select(startswith("<command-message>loop") and contains("PLUM-TICK"))) | length)"' "$(transcript "$1")"
}
cron_fired() { [[ $(fires "$new") == "1 "* ]]; }
wakeup_fired() { [[ $(fires "$new") == *" 1" ]]; }
both_fired() { [[ $(fires "$new") == "1 1" ]]; }
for _ in $(seq 1 84); do
  both_fired && break
  sleep 5
done
# The first turn end in the new session looks whether the jobs came.
jobs_looked() { [[ $(jq -r .jobs_after "$HOME/.local/state/handoff/$old/move.json") == true ]]; }
wait_for "the jobs' look" 60 jobs_looked
sleep 2 # its alarm comes after the look
check "the moved cron fired in the new session" cron_fired
check "the moved wakeup fired in the new session" wakeup_fired
check "the old session got no fire" test "$(fires "$old")" = "0 1" # its own /loop
# jobs_report: what the move took along, each Stop's jobs, and the carry
# rows of the new session.
jobs_report() {
  local record=$HOME/.local/state/handoff/$old/move.json ms line
  echo "-- the move's jobs, listed at $(date -d "@$(jq -r '.answered / 1000 | floor' "$record")" +%T):"
  jq -c '{jobs: [.jobs[]? | "\(.id) \(.schedule) recurring \(.recurring)"], new_jobs: [.new_jobs[]? | "\(.id) \(.schedule) recurring \(.recurring)"], jobs_after}' "$record"
  echo "-- each Stop: time, session, jobs (old ${old:0:8}, new ${new:0:8}):"
  while read -r ms line; do
    printf '%s %s\n' "$(date -d "@${ms:0:10}" +%T)" "$(jq -c '[.session_id[0:8], [.session_crons[]? | "\(.id) \(.schedule) recurring \(.recurring)"]]' <<< "$line")"
  done < "$dir/stops"
  echo "-- carry rows of the new session:"
  jq -c 'select(.attachment.type? == "session_cron_carry") | [.timestamp, [.attachment.tasks[]? | "\(.id) \(.cron) recurring \(.recurring)"], .attachment.ended]' "$(transcript "$new")"
}
no_alarm() {
  [[ $(opt a @attention) != needs-you ]] && ! label_has 'did not move' && return
  jobs_report
  return 1
}
check "no alarm once the jobs fired" no_alarm

grep handoff "$dir/st/tmux-agent/log" | cut -c1-200
exit "$failed"
