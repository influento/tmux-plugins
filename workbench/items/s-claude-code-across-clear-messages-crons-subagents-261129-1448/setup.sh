#!/usr/bin/env bash
# Recreates the probe: a throwaway tmux server (socket name clrprobe) whose
# windows run Claude Code on Haiku with only the probe settings (no user
# settings, so no tmux-agent hooks), crossSessionInbound accept, and
# hook.sh on every event. hook.sh logs each event to $T/hooks.log and, on
# SessionStart clear, prints additionalContext with the code word
# KESTREL-<n> (none while $T/noctx exists).
# Usage: setup.sh WINDOW... (one Claude session per window, named probe-WINDOW)
# Then: $T/ty WINDOW TEXT types a line; reqs.py TRANSCRIPT shows what each
# API request carried. Accept each folder's trust dialog with Down, Enter.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
T=$(mktemp -d)
cp "$here/hook.sh" "$here/reqs.py" "$T/"
python3 -I - "$T" <<'PY'
import json, sys
t = sys.argv[1]
h = [{"hooks": [{"type": "command", "command": t + "/hook.sh", "timeout": 10}]}]
events = ["SessionStart", "SessionEnd", "UserPromptSubmit", "Stop", "SubagentStart",
          "SubagentStop", "PreToolUse", "Notification"]
tools = ["Bash", "Read", "Write", "Edit", "Agent", "CronCreate", "CronDelete", "CronList",
         "ScheduleWakeup", "SendMessage", "ListAgents", "Monitor", "Glob", "Grep"]
json.dump({"model": "haiku", "crossSessionInbound": "accept",
           "permissions": {"allow": tools},
           "hooks": {e: h for e in events}}, open(t + "/probe.json", "w"), indent=1)
PY
cat >"$T/ty" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
tmux -L clrprobe send-keys -t "probe:$1" -l "$2"
sleep 0.4
tmux -L clrprobe send-keys -t "probe:$1" Enter
SH
chmod +x "$T/ty"

claude=$(command -v claude)
start_cmd() {
  printf '%q --setting-sources project,local --settings %q --model haiku --name %q; bash' \
    "$claude" "$T/probe.json" "probe-$1"
}

first=1
for w in "$@"; do
  mkdir -p "$T/$w"
  if [ "$first" = 1 ]; then
    # A clean environment: the caller's CLAUDE_* and TMUX variables would
    # make each probe a child of the caller's session.
    env -i HOME="$HOME" USER="$USER" LANG="${LANG:-C.UTF-8}" TERM=xterm-256color \
      SHELL=/bin/bash XDG_RUNTIME_DIR="$XDG_RUNTIME_DIR" PATH="$PATH" \
      tmux -L clrprobe -f /dev/null new-session -d -s probe -n "$w" -x 200 -y 50 \
      -c "$T/$w" "$(start_cmd "$w")"
    first=0
  else
    tmux -L clrprobe new-window -d -t probe -n "$w" -c "$T/$w" "$(start_cmd "$w")"
  fi
done
echo "$T"
