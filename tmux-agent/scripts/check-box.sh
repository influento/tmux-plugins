#!/usr/bin/env bash
# check-box.sh: on the real machine, with the user's systemd, the launcher
# puts its agent in a box of its own (agents.slice/agent-PID.scope), a
# process the agent starts is in the same box, and `tmux-agent list --json`
# names it. Run after `make build`. It runs a stub agent on a private tmux
# server, with its own state and runtime folders, for a few seconds.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
bin=$root/bin
d=$(mktemp -d)
sock=$d/tmux.sock
real_runtime=${XDG_RUNTIME_DIR:?needs the user session}

trap 'tmux -S "$sock" kill-server 2>/dev/null || true; rm -rf "$d"' EXIT

mkdir -p "$d/bin" "$d/state" "$d/runtime"
chmod 700 "$d/runtime"
cat >"$d/bin/fakeagent" <<EOF
#!/usr/bin/env bash
echo \$\$ >"$d/agent.pid"
sleep 300 &
echo \$! >"$d/child.pid"
wait
EOF
chmod +x "$d/bin/fakeagent"

# busctl --user finds the user's bus through this address; the launcher's
# own folders are the temporary ones.
tmux -S "$sock" -f /dev/null new-session -d -x 80 -y 24 \
  "env PATH='$bin:$d/bin:$PATH' XDG_STATE_HOME='$d/state' XDG_RUNTIME_DIR='$d/runtime' \
    DBUS_SESSION_BUS_ADDRESS='unix:path=$real_runtime/bus' tmux-agent run fakeagent"

for _ in $(seq 100); do
  [[ -s $d/child.pid ]] && break
  sleep 0.05
done
[[ -s $d/child.pid ]] || { echo "FAIL: the stub agent did not start"; exit 1; }

run=$(tmux -S "$sock" display-message -p '#{@agent_run}')
box=$(tmux -S "$sock" display-message -p '#{@agent_box}')
want="agent-$run.scope"
fail=0
check() { # name, got, want
  if [[ $2 == "$3" ]]; then
    echo "ok: $1: $2"
  else
    echo "FAIL: $1: $2, want $3"
    fail=1
  fi
}
box_of() { sed -n 's#^0::.*/agents\.slice/\(agent-[0-9]*\.scope\)$#\1#p' "/proc/$1/cgroup"; }

check "the pane's box" "$box" "$want"
check "the agent's box" "$(box_of "$(cat "$d/agent.pid")")" "$want"
check "the box of a process the agent started" "$(box_of "$(cat "$d/child.pid")")" "$want"
listed=$(TMUX="$sock,0,0" XDG_STATE_HOME="$d/state" XDG_RUNTIME_DIR="$d/runtime" \
  "$bin/tmux-agent" list --json | python3 -c 'import json,sys; print(" ".join(r.get("box","") for r in json.load(sys.stdin)))')
check "list --json" "$listed" "$want"

# A sample (jobgate run --exclusive) from outside the box caps it at 5% of
# a core while it runs, and gives it its cpu.max back at its end. Its own
# jobs folder keeps the machine's other jobs out of it.
max="/sys/fs/cgroup$(sed -n 's/^0:://p' "/proc/$(cat "$d/agent.pid")/cgroup")/cpu.max"
before=$(cat "$max")
during=$(XDG_RUNTIME_DIR="$d/runtime" XDG_STATE_HOME="$d/state" "$bin/jobgate" run --exclusive -- cat "$max")
check "the box's cpu.max during a sample" "$during" "5000 100000"
check "the box's cpu.max after it" "$(cat "$max")" "$before"

# The login shell a run leaves behind (start's --then-shell) is the user's,
# not the agent's: it leaves the box.
printf '#!/usr/bin/env bash\nexit 0\n' >"$d/bin/quickagent"
chmod +x "$d/bin/quickagent"
tmux -S "$sock" new-window -d -n after \
  "env PATH='$bin:$d/bin:$PATH' XDG_STATE_HOME='$d/state' XDG_RUNTIME_DIR='$d/runtime' \
    DBUS_SESSION_BUS_ADDRESS='unix:path=$real_runtime/bus' tmux-agent run --then-shell /bin/sh quickagent"
for _ in $(seq 100); do
  [[ $(tmux -S "$sock" display-message -p -t after '#{pane_current_command}') == sh ]] && break
  sleep 0.05
done
shell=$(tmux -S "$sock" display-message -p -t after '#{pane_pid}')
check "the box of the shell after the run" "$(box_of "$shell")" ""

# A launcher whose cgroup lives on (here its parent shell keeps tmux's
# scope) goes back to it, not to a scope of its own.
tmux -S "$sock" new-window -d -n back \
  "env PATH='$bin:$d/bin:$PATH' XDG_STATE_HOME='$d/state' XDG_RUNTIME_DIR='$d/runtime' \
    DBUS_SESSION_BUS_ADDRESS='unix:path=$real_runtime/bus' \
    bash -c 'tmux-agent run --then-shell /bin/sh quickagent; sleep 30'"
parent=$(tmux -S "$sock" display-message -p -t back '#{pane_pid}')
child=""
for _ in $(seq 100); do
  child=$(pgrep -P "$parent" -x sh || true)
  [[ -n $child ]] && break
  sleep 0.05
done
cg_of() { sed -n 's/^0:://p' "/proc/$1/cgroup"; }
check "the cgroup of the shell after a run with a live origin" "$(cg_of "$child")" "$(cg_of "$parent")"
if ((fail)); then
  echo "--- the launcher's log:"
  cat "$d/state/tmux-agent/log" 2>/dev/null || echo "(none)"
fi
exit "$fail"
