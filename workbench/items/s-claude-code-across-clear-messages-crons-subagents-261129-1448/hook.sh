#!/usr/bin/env bash
set -euo pipefail
T=$(dirname "$0")
in=$(cat)
printf '%s' "$in" | python3 -I -c '
import json,sys,time,os
d=json.load(sys.stdin)
keep={k:d.get(k) for k in ("hook_event_name","session_id","source","agent_id","agent_type","tool_name","prompt","background_tasks","stop_hook_active") if k in d}
if "tool_input" in d: keep["tool_input"]=json.dumps(d["tool_input"])[:200]
if "prompt" in keep: keep["prompt"]=str(keep["prompt"])[:300]
keep["pane"]=os.environ.get("TMUX_PANE")
keep["t"]=time.strftime("%H:%M:%S")
print(json.dumps(keep))' >>"$T/hooks.log"
ev=$(printf '%s' "$in" | python3 -I -c 'import json,sys; d=json.load(sys.stdin); print(d.get("hook_event_name",""), d.get("source",""))')
if [ "$ev" = "SessionStart clear" ] && [ ! -e "$T/noctx" ]; then
  n=$(( $(cat "$T/clears" 2>/dev/null || echo 0) + 1 )); echo "$n" >"$T/clears"
  python3 -I -c 'import json,sys; print(json.dumps({"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"Handoff note from the previous session: the code word is KESTREL-"+sys.argv[1]+". Mention the code word in your first reply."}}))' "$n"
fi
exit 0
