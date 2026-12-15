package contract

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/selftest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

func TestMain(m *testing.M) { selftest.Main(m) }

const (
	sessionA = "11111111-2222-4333-8444-555555555555"
	sessionB = "66666666-7777-4888-9999-aaaaaaaaaaaa"
)

// agents are the agents every launcher test runs: Claude Code, and an
// agent the registry does not know, with only a name and a command.
var agents = []string{"claude", "fakeagent"}

// stub stands in for an agent's program. It records how it was started in
// $STUB_DIR/$STUB_TAG.* (tag "agent" by default), sends each line of
// $STUB_HOOK to tmux-agent hook claude and the file $STUB_STATUS to
// tmux-agent statusline claude ($STUB_STATUS_FIRST before the hooks),
// writes its pid as the sign that it
// is ready, and then does what $STUB_MODE says:
//
//	exit    exit with $STUB_CODE (0 by default)
//	wait    wait for $STUB_DIR/release, and die from Ctrl-C; with
//	        $STUB_TRAP set, record Ctrl-C and Ctrl-\ instead
//	raw     read keys in raw mode, as a TUI does: Ctrl-Z stops the stub
//	        alone, and q ends it. (bash's read -n turns the terminal's
//	        signals back on, so head reads the keys.)
//	die     kill itself with $STUB_SIG (TERM by default)
//	nested  run $STUB_INNER as a tool call would, with $STUB_INNER_HOOK as
//	        its hooks, then wait
//	spawn   start $STUB_INNER in the background as a script would, in
//	        mode wait with tag inner, send $STUB_LATE_HOOK once it is
//	        ready, then wait; $STUB_DIR/inner.release ends it alone
//	chat    start session $STUB_SESSION with the transcript
//	        $STUB_DIR/$tag.transcript, turn on bracketed paste, and take
//	        each pasted prompt that Enter sends: save prompt N in
//	        $STUB_DIR/$tag.promptN, then answer "answer N" in the transcript
//	        and end the turn; for "ask" ask for a permission instead; for
//	        "bye" end; for "mute" end the turn with no answer; for "late"
//	        end the turn, then write the answer once $STUB_DIR/$tag.answerN
//	        exists; for "background" end the turn on a placeholder while a
//	        background shell runs, then, once $tag.wakeN exists, take the
//	        shell's notice ($tag.wokeN) and answer (see the case); for
//	        "question" answer with a question in prose. A prompt that starts with "gate" waits for
//	        $STUB_DIR/$tag.submitN before it is submitted, one that starts
//	        with "hold" for $STUB_DIR/$tag.answerN before its answer;
//	        $STUB_DIR/$tag.submittedN tells that its submit hook ran. Text
//	        typed before a paste joins it, and the submit hook carries the
//	        prompt; a prompt that starts with "/" is a command of the input
//	        box: no turn, only $STUB_DIR/$tag.commandN.
//	        The output of its start hook is in $tag.start ($tag.started
//	        once it is whole), of prompt N's hook in $tag.replyN. It draws
//	        an empty input box at its start and after each prompt; what is
//	        typed shows below it.
//	named   start session $STUB_SESSION, keep Claude Code's file for the
//	        process (sessions/<pid>.json in $HOME/.claude) with the name
//	        --name gave, idle, and draw an input box under that name.
//	        A session's transcript is in the folder of its project, which is
//	        the stub's folder, or $STUB_CWD, which the hooks then name.
//	        $STUB_PROJECT is another folder's name. "worktree DIR" is a turn
//	        that goes to DIR, as EnterWorktree does: the transcript moves to
//	        that folder's project. The session's jobs, as a
//	        Stop lists them, are in jobs.<session>. Its scratchpad is
//	        $STUB_PAD, else the long layout below $STUB_DIR/tmp.
//
//	        A line typed in joins what the box holds and is sent; Ctrl-C
//	        empties the box. Each goes to $tag.lines.
//	        "/rename NAME" renames
//	        the session, appended to $STUB_DIR/$tag.renames (its time in
//	        ms in $tag.renamed_at); "draft TEXT"
//	        draws TEXT in the box as a draft, "clear" an empty box again,
//	        "placeholder" an empty box with Claude Code's faint placeholder;
//	        "comes TEXT" is a message that comes by itself, not typed in.
//	        "/clear" starts session $STUB_SESSION2.
//	        "/resume ID" goes to session ID, when it has a transcript;
//	        its jobs are those of its last session_cron_carry row, if it
//	        has one. With
//	        sw.late its text is a prompt that comes first, with
//	        sw.ignore it does nothing, with sw.nohook no hook runs, with
//	        sw.nostart only SessionEnd's, with sw.nojobs the jobs do not
//	        come, with sw.hold it waits, busy, until that file goes. The
//	        session it went to is in sw.done once its box is drawn.
//	        "/compact" writes a compact boundary, then runs SessionStart
//	        compact, unless compact.none; each is a line of $tag.compacts.
//	        "/rewind" draws Claude Code's rewind in place of the box: the
//	        prompts taken, then "(current)" under the cursor ❯; the arrows
//	        move it, Enter on a prompt shows the ways (Restore conversation,
//	        Never mind), and Restore conversation drops that prompt and the
//	        later ones, appends it to $tag.rewound and puts it in the box. Esc,
//	        Never mind or Enter on (current) close it; with rewind.none it
//	        draws nothing.
//	        Any other line is a prompt: its hook, and a turn whose one model
//	        call, at $STUB_CALL_AT (now; the file call_at wins, once), wrote $STUB_TOKENS (200000; the file
//	        tokens wins) to the
//	        cache for $STUB_TTL (1h, or 5m), after turn.hold and turnN.hold (of prompt N) go; "turn-draft" leaves a draft, "turn-late" has no
//	        call yet. It leaves the status $STUB_IDLE (idle). With the file
//	        runs, the turn starts a run of its own (tag inner, mode wait)
//	        before its end, which runs on until inner.release. With the
//	        file beside, a Stop runs another hook beside its own until that
//	        file goes, and the status is idle only after it. With the file
//	        tasks, a Stop lists a background shell that runs. $tag.stopped
//	        tells that the hook of a Stop is over. "tool COMMAND" is a turn
//	        whose tool call runs COMMAND below the agent before turn.hold
//	        is waited on: its output in $tag.tool.out and .err, its exit
//	        code in $tag.tool.rc. "! COMMAND" is
//	        a shell command the model answers later: no prompt hook, a Stop. A prompt its hook blocks
//	        leaves no turn, and comes back into the box if it was typed in.
//	        What the hook tells the model goes into the transcript as
//	        Claude Code puts it there, but with tell.drop.
//	        "/handoff auto" runs the handoff turn, and "steps" a turn of
//	        that prompt, with the steps in
//	        $tag.turn, one a line: "ask" asks for a permission, "tool NAME"
//	        calls a tool, "comes TEXT" is a message that joins the turn, "types TEXT" the user's,
//	        "esc" cuts the turn short, "limit" ends it on the 5-hour limit's line, "tokens N" writes the file tokens, "shell" ends it with a background
//	        shell, "wait FILE" waits until FILE goes, "stop [PROMPT ID]" is a Stop that says $tag.answer, or
//	        $tag.answer2 the second time; with "hooks" for the id, other
//	        hooks of it run until that file goes. Without the file it is one stop.
//	        With draw.late the handoff turn draws its box only once the next
//	        line is typed in.
//
// Started with -p --setting-sources= it is the run that prepares a session
// for a handoff: its settings' hooks run, and it writes the session's
// transcript: what the start hook gave, and a model's answer unless the
// prompt hook blocks the prompt. With prep.hold it waits until that file
// goes, with prep.fail it fails once it wrote, with prep.cut it keeps only
// the start of the context, with prep.none it writes nothing. prep.over
// tells that it wrote all.
//
// It waits on a FIFO, not with sleep, so the terminal's signals reach no
// child of its own.
const stub = `#!/usr/bin/env bash
set -uo pipefail
d=${STUB_DIR:?}
tag=${STUB_TAG:-agent}
now() { date -u +%Y-%m-%dT%H:%M:%S.%3NZ; }
json_str() {
  local s=$1
  s=${s//\\/\\\\}
  s=${s//\"/\\\"}
  s=${s//$'\n'/\\n}
  s=${s//$'\t'/\\t}
  s=${s//$'\r'/\\r}
  s=${s//$'\e'/\\u001b}
  printf '"%s"' "$s"
}
# row SESSION TYPE FIELDS: a transcript's row.
row() {
  printf '{"type":"%s","uuid":"r%s%s","timestamp":"%s","isSidechain":false,"userType":"external","entrypoint":"%s","cwd":"%s","sessionId":"%s","version":"2.1.332",%s}\n' \
    "$2" "$RANDOM" "$RANDOM" "$(now)" "${entry:-cli}" "$PWD" "$1" "$3"
}
# told JSON: the additionalContext of a hook's output, a JSON string; none
# for one it has not.
told() {
  [[ $1 == *'"additionalContext":'* ]] || return 1
  local text=${1#*\"additionalContext\":}
  printf '%s' "${text%\}\}*}"
}
context_row() { row "$1" attachment "\"attachment\":{\"type\":\"hook_additional_context\",\"content\":[$2],\"hookName\":\"$3\"}"; }
project=$HOME/.claude/projects/$(sed 's/[^a-zA-Z0-9]/-/g' <<< "${STUB_PROJECT:-${STUB_CWD:-$PWD}}")
if [[ ${1-} == -p && ${2-} == --setting-sources= ]]; then
  env > "$d/prep.env"
  pwd > "$d/prep.cwd"
  printf '%s\0' "$@" > "$d/prep.args"
  echo run >> "$d/prep.runs"
  while [[ -e $d/prep.hold ]]; do sleep 0.02; done
  [[ -e $d/prep.none ]] && exit 0
  while [[ $# -gt 1 ]]; do
    case $1 in
      --settings) settings=$2 ;;
      --session-id) id=$2 ;;
    esac
    shift
  done
  # run EVENT: the output of the settings' hook for it.
  run() {
    local c=${settings#*\"$1\"}
    c=${c#*\"command\":\"}
    bash -c "${c%%\"*}"
  }
  entry=sdk-cli t=$project/$id.jsonl
  mkdir -p "$project"
  text=$(told "$(run SessionStart)")
  [[ -e $d/prep.cut ]] && text='"cut"'
  context_row "$id" "$text" SessionStart:startup >> "$t"
  if [[ $(run UserPromptSubmit) == *'"decision":"block"'* ]]; then
    row "$id" system '"subtype":"informational","content":"blocked by hook"' >> "$t"
  else
    row "$id" assistant '"message":{"id":"m","stop_reason":"end_turn","content":[{"type":"text","text":"hi"}]}' >> "$t"
  fi
  : > "$d/prep.over"
  [[ -e $d/prep.fail ]] && { echo "no such thing"; exit 1; }
  exit 0
fi
printf '%s\n' "${TMUX_AGENT_RUN-}" > "$d/$tag.run"
printf '%s\n' "$PPID" > "$d/$tag.ppid"
printf '%s\0' "$@" > "$d/$tag.args"
if [[ -n ${STUB_STATUS_FIRST:-} ]]; then
  tmux-agent statusline claude < "$STUB_STATUS_FIRST"
fi
if [[ -n ${STUB_HOOK:-} ]]; then
  while IFS= read -r line; do
    tmux-agent hook claude <<< "$line"
  done < "$STUB_HOOK"
fi
if [[ -n ${STUB_STATUS:-} ]]; then
  tmux-agent statusline claude < "$STUB_STATUS"
fi
mkfifo "$d/$tag.fifo"
exec {nap}<> "$d/$tag.fifo"
wait_release() {
  until [[ -e $d/release || -e $d/$tag.release ]]; do read -r -t 0.02 -u "$nap" _ || true; done
}
# The traps come before the pid, the sign of ready: a Ctrl-C that arrives
# while bash waits for mv, and mv exits normally, bash otherwise ignores.
if [[ ${STUB_MODE:-exit} == wait ]]; then
  if [[ -n ${STUB_TRAP:-} ]]; then
    trap 'echo INT > "$d/$tag.INT"' INT
    trap 'echo QUIT > "$d/$tag.QUIT"' QUIT
  else
    trap 'trap - INT; kill -INT "$$"' INT
  fi
fi
printf '%s\n' "$$" > "$d/$tag.pid.tmp"
mv "$d/$tag.pid.tmp" "$d/$tag.pid"
case ${STUB_MODE:-exit} in
  wait) wait_release ;;
  raw)
    saved=$(stty -g)
    stty raw -echo
    echo raw > "$d/$tag.raw"
    while c=$(head -c1) && [[ -n $c ]]; do
      case $c in
        $'\x1a')
          stty "$saved"
          kill -TSTP "$$"
          stty raw -echo
          echo cont > "$d/$tag.cont"
          ;;
        q) break ;;
      esac
    done
    stty "$saved"
    ;;
  die) kill -"${STUB_SIG:-TERM}" "$$" ;;
  nested)
    STUB_TAG=inner STUB_MODE=exit STUB_HOOK=${STUB_INNER_HOOK:-} $STUB_INNER
    echo "$?" > "$d/inner.rc"
    wait_release
    ;;
  spawn)
    STUB_TAG=inner STUB_MODE=wait STUB_HOOK= $STUB_INNER &
    until [[ -e $d/inner.pid ]]; do read -r -t 0.02 -u "$nap" _ || true; done
    while IFS= read -r line; do
      tmux-agent hook claude <<< "$line"
    done < "$STUB_LATE_HOOK"
    echo sent > "$d/late.sent"
    wait_release
    ;;
  chat)
    cd "$d" # the folder its hooks name
    t=$d/$tag.transcript
    : > "$t"
    hook() {
      tmux-agent hook claude <<< "{\"hook_event_name\":\"$1\",\"session_id\":\"$STUB_SESSION\",\"transcript_path\":\"$t\",\"cwd\":\"$d\"${2-}}"
    }
    wait_file() {
      until [[ -e $1 ]]; do read -r -t 0.02 -u "$nap" _ || true; done
    }
    answer() {
      printf '{"type":"assistant","timestamp":"%s","message":{"id":"msg_%s","stop_reason":"end_turn","content":[{"type":"text","text":"answer %s"}]}}\n' \
        "$(date -u +%Y-%m-%dT%H:%M:%S.%3NZ)" "$1" "$1" >> "$t"
    }
    hook SessionStart ',"source":"startup"' > "$d/$tag.start"
    : > "$d/$tag.started"
    printf '\e[?2004h'
    box() { printf '%s\n❯\n%s\n' ────── ──────; }
    box
    n=0 text=
    while IFS= read -r line; do
      text+=${text:+$'\n'}$line
      [[ $text == *$'\e[201~' ]] || continue
      # What was typed before the paste joins it, as in an input box.
      text=${text//$'\e[200~'/}
      text=${text//$'\e[201~'/}
      n=$((n + 1))
      box
      printf '%s' "$text" > "$d/$tag.prompt$n"
      p=$text text=
      if [[ $p == /* ]]; then
        : > "$d/$tag.command$n" # a command of the input box: no turn
        continue
      fi
      if [[ $p == gate* ]]; then
        wait_file "$d/$tag.submit$n"
      fi
      hook UserPromptSubmit ",\"prompt\":$(json_str "$p")" > "$d/$tag.reply$n"
      : > "$d/$tag.submitted$n"
      case $p in
        ask) hook PermissionRequest ',"tool_name":"Bash","tool_input":{"command":"ls"}' ;;
        bye) break ;;
        mute) hook Stop ;;
        asks\ *)
          answer "$n"
          hook Stop ",\"last_assistant_message\":$(json_str "Written."$'\n\n'"## 🔴 Needs you"$'\n\n'"- **${p#asks }**")"
          ;;
        late)
          hook Stop
          wait_file "$d/$tag.answer$n"
          answer "$n"
          ;;
        background|background\ *)
          # A placeholder while a background shell runs; the shell's end
          # wakes the agent, whose next turn answers. "background asks"
          # ends the placeholder with a Needs you section; "background
          # slow" answers the woken turn once $tag.answerN exists.
          said=placeholder
          [[ $p == "background asks" ]] && said="placeholder"$'\n\n'"## 🔴 Needs you"$'\n\n'"- **Approve** the rules"
          printf '{"type":"assistant","timestamp":"%s","message":{"id":"msg_p%s","stop_reason":"end_turn","content":[{"type":"text","text":%s}]}}\n' \
            "$(date -u +%Y-%m-%dT%H:%M:%S.%3NZ)" "$n" "$(json_str "$said")" >> "$t"
          hook Stop ",\"last_assistant_message\":$(json_str "$said"),\"background_tasks\":[{\"id\":\"b1\",\"type\":\"shell\",\"status\":\"running\",\"command\":\"make gate\"}]"
          : > "$d/$tag.placeholder$n"
          wait_file "$d/$tag.wake$n"
          hook UserPromptSubmit ',"prompt":"<task-notification>b1 completed</task-notification>"' > /dev/null
          : > "$d/$tag.woke$n"
          [[ $p == "background slow" ]] && wait_file "$d/$tag.answer$n"
          answer "$n"
          hook Stop
          ;;
        question)
          # An answer that ends on a question in prose.
          said="I looked at it. Shall I go on?"
          printf '{"type":"assistant","timestamp":"%s","message":{"id":"msg_%s","stop_reason":"end_turn","content":[{"type":"text","text":%s}]}}\n' \
            "$(date -u +%Y-%m-%dT%H:%M:%S.%3NZ)" "$n" "$(json_str "$said")" >> "$t"
          hook Stop ",\"last_assistant_message\":$(json_str "$said")"
          : > "$d/$tag.ended$n"
          ;;
        serve)
          # A background shell that runs on: every later turn end lists it.
          shells=',"background_tasks":[{"id":"b1","type":"shell","status":"running","command":"npm run dev"}]'
          answer "$n"
          hook Stop "$shells"
          : > "$d/$tag.ended$n"
          ;;
        *)
          if [[ $p == hold* ]]; then
            wait_file "$d/$tag.answer$n"
          fi
          answer "$n"
          hook Stop "${shells-}"
          : > "$d/$tag.ended$n"
          ;;
      esac
    done
    ;;
  named)
    session=$STUB_SESSION
    mkdir -p "$project"
    cwd=${STUB_CWD:-$PWD}
    goto() {
      session=$1 t=$project/$1.jsonl
    }
    goto "$STUB_SESSION"
    [[ -e $t ]] || : > "$t"
    # As Claude Code at a process's start: the scratchpad it gives the session.
    pad=${STUB_PAD:-$d/tmp/claude-1000/-work-proj-a/$STUB_SESSION/scratchpad}
    printf '{"type":"attachment","attachment":{"type":"environment","snapshot":"{\\"scratchpadDirectory\\":\\"%s\\"}"}}\n' "$pad" >> "$t"
    ln -sf "$t" "$d/$tag.transcript"
    # hk EVENT FIELDS; with $via, through a shell, as Claude Code runs a
    # hook: the hooks of one event are that shell's siblings.
    hk() {
      local ev="{\"hook_event_name\":\"$1\",\"session_id\":\"$session\",\"transcript_path\":\"$t\",\"cwd\":\"$cwd\"${2-}}"
      if [[ -n ${via-} ]]; then
        bash -c 'tmux-agent hook claude || true' <<< "$ev"
      else
        tmux-agent hook claude <<< "$ev"
      fi
    }
    hk SessionStart ",\"source\":\"${STUB_SOURCE:-startup}\""
    name=
    args=("$@")
    for ((i = 0; i < ${#args[@]}; i++)); do
      [[ ${args[i]} == --name ]] && name=${args[i + 1]}
    done
    sessions=$HOME/.claude/sessions
    mkdir -p "$sessions"
    status() {
      printf '{"pid":%s,"sessionId":"%s","status":"%s","statusUpdatedAt":%s,"name":"%s"}' "$$" "$session" "${1:-idle}" "$(date +%s%3N)" "$name" > "$sessions/$$.json.tmp"
      mv "$sessions/$$.json.tmp" "$sessions/$$.json"
    }
    in=
    box() {
      in=$1
      printf '\e[2J\e[H%s\n%s\n%s\n%s\n' "──────── $name ─" "❯ $1" "──────────" "  -- INSERT --"
    }
    trap 'echo clear >> "$d/$tag.cleared"; box ""' INT
    nprompt=0
    # prompt TEXT [JOINED]: the hook of a prompt, which takes it or not.
    prompt() {
      local out text
      [[ -n ${2-} ]] || { nprompt=$((nprompt + 1)); id=p$nprompt; }
      # No subshell: the hook would count as a nested agent's.
      hk UserPromptSubmit ",\"prompt_id\":\"$id\",\"prompt\":$(json_str "$1")" > "$d/$tag.reply"
      out=$(cat "$d/$tag.reply")
      if [[ $out == *'"decision":"block"'* ]]; then
        row "$session" system '"subtype":"informational","content":"blocked by hook"' >> "$t"
        return 1
      fi
      if [[ -n ${2-} ]]; then
        row "$session" attachment "\"attachment\":{\"type\":\"queued_command\",\"prompt\":$(json_str "$1")}" >> "$t"
      else
        row "$session" user "\"promptId\":\"$id\",\"message\":{\"role\":\"user\",\"content\":$(json_str "$1")}" >> "$t"
        taken+=("$1")
      fi
      if text=$(told "$out") && [[ ! -e $d/tell.drop ]]; then
        context_row "$session" "$text" UserPromptSubmit >> "$t"
      fi
    }
    # call TEXT: a model call that answers.
    call() {
      [[ -e $d/tokens ]] && STUB_TOKENS=$(< "$d/tokens")
      local STUB_CALL_AT=${STUB_CALL_AT-}
      if [[ -e $d/call_at ]]; then
        STUB_CALL_AT=$(< "$d/call_at")
        rm -f "$d/call_at"
      fi
      printf '{"type":"assistant","uuid":"a%s","sessionId":"%s","entrypoint":"cli","timestamp":"%s","message":{"model":"claude-opus-5-5","id":"msg_%s","stop_reason":"end_turn","usage":{"input_tokens":%s,"cache_creation_input_tokens":10,"cache_read_input_tokens":0,"output_tokens":1,"cache_creation":{"ephemeral_%s_input_tokens":10}},"content":[{"type":"text","text":%s}]}}\n' \
        "$RANDOM" "$session" "${STUB_CALL_AT:-$(now)}" "$RANDOM" "${STUB_TOKENS:-200000}" "${STUB_TTL:-1h}" "$(json_str "$1")" >> "$t"
    }
    # stop TEXT [PROMPT ID]: the end of a turn.
    stop() {
      local jobs=[] beside= tasks=[]
      [[ -s $d/jobs.$session ]] && jobs=$(cat "$d/jobs.$session")
      [[ -e $d/tasks ]] && tasks='[{"id":"b1","type":"shell","status":"running","command":"make gate"}]'
      if [[ -e $d/beside ]]; then
        bash -c 'while [[ -e $1 ]]; do sleep 0.02; done' beside "$d/beside" &
        beside=$!
      fi
      via=$beside hk Stop ",\"prompt_id\":\"${2:-$id}\",\"last_assistant_message\":$(json_str "$1"),\"session_crons\":$jobs,\"background_tasks\":$tasks"
      : > "$d/$tag.stopped"
      [[ -z $beside ]] || wait "$beside"
    }
    # turn TEXT TYPED: a prompt and its turn.
    turn() {
      status busy
      if prompt "$1"; then
        local said="done: $1"
        [[ -e $d/$tag.said ]] && said=$(cat "$d/$tag.said")
        if [[ $1 == "tool "* ]]; then
          bash -c "${1#tool }" > "$d/$tag.tool.out" 2> "$d/$tag.tool.err"
          echo "$?" > "$d/$tag.tool.rc"
        fi
        while [[ -e $d/turn.hold || -e $d/turn$nprompt.hold ]]; do read -r -t 0.02 -u "$nap" _ || true; done
        [[ $1 == turn-late ]] || call "$said"
        if [[ $1 == "worktree "* ]]; then
          cwd=${1#* }
          project=$HOME/.claude/projects/$(sed 's/[^a-zA-Z0-9]/-/g' <<< "$cwd")
          mkdir -p "$project"
          mv "$t" "$project/"
          t=$project/$session.jsonl
          ln -sf "$t" "$d/$tag.transcript"
        fi
        if [[ -e $d/runs ]]; then
          STUB_TAG=inner STUB_MODE=wait claude &
          until [[ -e $d/inner.pid ]]; do read -r -t 0.02 -u "$nap" _ || true; done
          read -r -t 0.05 -u "$nap" _ || true # no hook of the Stop: it started before
        fi
        stop "$said"
        if [[ $1 == turn-draft ]]; then box "a draft"; else box ""; fi
        status "${STUB_IDLE:-idle}"
      else
        status
        if [[ -n ${2-} ]]; then box "$1"; else box "$in"; fi
      fi
    }
    handoff_turn() {
      local step rest answers=0 left= out text
      status busy
      prompt "${1:-/handoff auto}" || { status; box ""; return; }
      [[ -e $d/$tag.turn ]] || echo stop > "$d/$tag.turn"
      while read -r step rest; do
        case $step in
          ask) hk PermissionRequest ',"tool_name":"Bash","tool_input":{"command":"ls"}'; status waiting; box ""; return ;;
          tool)
            hk PreToolUse ",\"tool_name\":\"$rest\",\"tool_input\":{}"
            out=$(hk PostToolUse ",\"tool_name\":\"$rest\",\"tool_input\":{}")
            if text=$(told "$out"); then context_row "$session" "$text" PostToolUse >> "$t"; fi
            ;;
          comes) prompt "$rest" joined || true ;;
          types) prompt "$rest" joined || { left=$rest; box "$left"; } ;;
          limit)
            row "$session" assistant '"message":{"model":"<synthetic>","id":"l","stop_reason":"stop_sequence","usage":{"input_tokens":0,"output_tokens":0},"content":[{"type":"text","text":"You have hit your 5-hour limit"}]},"error":"rate_limit","isApiErrorMessage":true' >> "$t"
            status; box ""; return
            ;;
          esc) row "$session" user '"message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}' >> "$t"; status; box ""; return ;;
          tokens) printf '%s' "$rest" > "$d/tokens" ;;
          wait) while [[ -e $d/$rest ]]; do read -r -t 0.02 -u "$nap" _ || true; done ;;
          stop | shell)
            answers=$((answers + 1))
            local said=
            if [[ $answers -gt 1 ]]; then said=$(cat "$d/$tag.answer2"); elif [[ -e $d/$tag.answer ]]; then said=$(cat "$d/$tag.answer"); fi
            call "$said"
            # As Claude Code does, idle only once its turn-end hooks ran.
            stop "$said" "${rest%hooks}"
            while [[ $rest == hooks && -e $d/hooks ]]; do read -r -t 0.02 -u "$nap" _ || true; done
            status idle
            [[ $step == shell ]] && status shell
            ;;
        esac
      done < "$d/$tag.turn"
      if [[ -e $d/draw.late ]]; then
        until read -r -t 0; do read -r -t 0.02 -u "$nap" _ || true; done
      fi
      box "$left"
    }
    resume() {
      local to=$1
      local tt=$project/$to.jsonl
      if [[ -e $d/sw.ignore || ! -e $tt ]]; then box ""; return; fi
      if [[ -e $d/sw.hold ]]; then
        status busy
        while [[ -e $d/sw.hold ]]; do read -r -t 0.02 -u "$nap" _ || true; done
      fi
      if [[ -e $d/sw.late ]]; then turn "$(cat "$d/sw.late")"; fi
      [[ -e $d/sw.nohook ]] || hk SessionEnd ',"reason":"resume"'
      goto "$to"
      local carry
      if carry=$(grep '"session_cron_carry"' "$t" | tail -n 1) && [[ ! -e $d/sw.nojobs ]]; then
        carry=${carry#*\"tasks\":}
        carry=${carry%%,\"ended\":*}
        printf '%s' "${carry//\"cron\":/\"schedule\":}" > "$d/jobs.$session"
      fi
      status
      [[ -e $d/sw.nohook || -e $d/sw.nostart ]] || hk SessionStart ',"source":"resume"'
      row "$session" assistant '"message":{"model":"<synthetic>","id":"s","stop_reason":"stop_sequence","content":[{"type":"text","text":"No response requested."}]}' >> "$t"
      box ""
      printf '%s' "$to" > "$d/sw.done"
    }
    taken=()
    # rewind: Claude Code's rewind, its keys read one by one.
    rewind() {
      [[ -e $d/rewind.none ]] && { box "$in"; return; }
      local saved c sel stage=pick picked=-1
      local -a items=("${taken[@]}" "(current)")
      sel=$((${#items[@]} - 1))
      draw() {
        printf '\e[2J\e[H%s\n%s\n\n' " Rewind" " Restore the conversation to the point before…"
        local i
        if [[ $stage == ways ]]; then
          printf '  %s\n\n' "${taken[picked]}"
          items=("Restore conversation" "Never mind")
        fi
        for i in "${!items[@]}"; do
          if [[ $i == "$sel" ]]; then printf '❯ %s\n' "${items[i]}"; else printf '  %s\n' "${items[i]}"; fi
        done
      }
      saved=$(stty -g)
      stty -icanon -echo
      draw
      while IFS= read -rsn1 c; do
        if [[ $c == $'\e' ]]; then
          if ! read -rsn2 -t 0.1 c; then break; fi # Esc alone
          case $c in
            '[A') ((sel > 0)) && sel=$((sel - 1)) ;;
            '[B') ((sel < ${#items[@]} - 1)) && sel=$((sel + 1)) ;;
          esac
          draw
          continue
        fi
        [[ -z $c ]] || continue
        if [[ $stage == pick ]]; then
          ((sel == ${#items[@]} - 1)) && break
          picked=$sel stage=ways sel=0
          draw
          continue
        fi
        if ((sel == 0)); then
          printf '%s\n' "${taken[picked]}" >> "$d/$tag.rewound"
          in=${taken[picked]}
          taken=("${taken[@]:0:picked}")
          stty "$saved"
          box "$in"
          return
        fi
        break
      done
      stty "$saved"
      box "$in"
    }
    status
    box ""
    : > "$d/$tag.drawn"
    while IFS= read -r line || [[ $? -gt 128 ]]; do
      [[ -n $line ]] || continue
      line=$in$line
      printf '%s\n' "$line" >> "$d/$tag.lines"
      case $line in
        "/handoff auto") handoff_turn ;;
        steps) handoff_turn steps ;;
        /clear)
          hk SessionEnd ',"reason":"clear"'
          goto "$STUB_SESSION2"
          : > "$t"
          status
          hk SessionStart ',"source":"clear"'
          box ""
          ;;
        "/resume "*) resume "${line#/resume }" ;;
        /compact)
          echo compact >> "$d/$tag.compacts"
          if [[ ! -e $d/compact.none ]]; then
            row "$session" system '"subtype":"compact_boundary","content":"Conversation compacted","compactMetadata":{"trigger":"manual","preTokens":200000,"postTokens":20000}' >> "$t"
            hk SessionStart ',"source":"compact"'
          fi
          box ""
          ;;
        /rewind) rewind ;;
        "/rename "*)
          name=${line#/rename }
          printf '%s\n' "$name" >> "$d/$tag.renames"
          date +%s%3N > "$d/$tag.renamed_at"
          status
          box ""
          ;;
        "comes "*) turn "${line#comes }" ;;
        *"draft "*) box "${line##*draft }" ;;
        *placeholder)
          in=
          printf '\e[2J\e[H%s\n%s\n%s\n%s\n' "──────── $name ─" $'❯ \e[2mTry "fix typecheck errors"\e[0m' "──────────" "  -- INSERT --"
          ;;
        *clear) box "" ;;
        "! "*)
          status busy
          row "$session" user "\"promptId\":\"b1\",\"message\":{\"role\":\"user\",\"content\":$(json_str "<bash-input>${line#! }</bash-input>")}" >> "$t"
          row "$session" user '"promptId":"b1","message":{"role":"user","content":"<bash-stdout>ok</bash-stdout><bash-stderr></bash-stderr>"}' >> "$t"
          stop "done" b1
          box ""
          status
          ;;
        *) turn "$line" typed ;;
      esac
      printf '%s' "$line" > "$d/$tag.drawn"
    done
    ;;
esac
exit "${STUB_CODE:-0}"
`

// config gives every pane a plain interactive bash, with job control.
const config = tmuxtest.DefaultConfig + `set -g default-command "exec bash --norc --noprofile"
`

// env is one private server with one pane, its shell at a prompt.
type env struct {
	*tmuxtest.Server
	pane string
	dir  string // the stub's records, the shell's exit codes, the release file
}

func sandbox(t *testing.T) (*tmuxtest.Sandbox, string) {
	t.Helper()
	tmuxtest.Require(t, "tmux", "bash", "stty", "mkfifo")
	sb := tmuxtest.NewSandbox(t)
	selftest.Install(t, sb)
	for _, name := range agents {
		sb.Stub(t, name, stub)
	}
	dir := filepath.Join(sb.Dir, "stub")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sb.Setenv("STUB_DIR", dir)
	sb.Setenv("PS1", "$ ")
	sb.Setenv("HISTFILE", "/dev/null")
	return sb, dir
}

func newEnv(t *testing.T) *env {
	t.Helper()
	sb, dir := sandbox(t)
	s := tmuxtest.StartIn(t, sb, tmuxtest.Options{Config: config, Session: "proj-a"})
	e := &env{Server: s, pane: s.Display(t, "proj-a:0.0", "#{pane_id}"), dir: dir}
	s.WaitForContent(t, e.pane, "$")
	t.Cleanup(func() {
		if t.Failed() {
			e.dump(t)
		}
	})
	return e
}

// dump logs what a failed test left: each pane's screen and the processes
// in it, the stub's records, and tmux-agent's log.
func (e *env) dump(t *testing.T) {
	panes, _ := e.Tmux("list-panes", "-a", "-F", "#{pane_id} #{window_name} #{pane_pid}")
	for line := range strings.Lines(panes) {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		screen, _ := e.Tmux("capture-pane", "-p", "-t", f[0])
		t.Logf("pane %s (%s):\n%s", f[0], f[1], strings.TrimRight(screen, "\n")) // not the empty rows below its text
		out, _ := exec.Command("ps", "-o", "pid,ppid,pgid,tpgid,stat,etime,args", "--ppid", f[2], "-g", f[2]).CombinedOutput()
		t.Logf("processes:\n%s", out)
	}
	if ents, err := os.ReadDir(e.dir); err == nil {
		var names []string
		for _, ent := range ents {
			if info, err := ent.Info(); err == nil {
				names = append(names, fmt.Sprintf("%s %d %s", info.ModTime().Format("15:04:05.000"), info.Size(), ent.Name()))
			}
		}
		t.Logf("stub records:\n%s", strings.Join(names, "\n"))
	}
	for _, name := range []string{"log", "events.jsonl"} {
		if b, err := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", name)); err == nil {
			t.Logf("tmux-agent %s:\n%s", name, b)
		}
	}
}

// each runs fn for every agent, each in its own server.
func each(t *testing.T, name string, fn func(t *testing.T, e *env, agent string)) {
	t.Helper()
	for _, a := range agents {
		t.Run(strings.TrimSpace(name+" "+a), func(t *testing.T) {
			t.Parallel()
			fn(t, newEnv(t), a)
		})
	}
}

// typeLine types a command line into the pane's shell.
func (e *env) typeLine(t *testing.T, line string) {
	t.Helper()
	e.MustTmux(t, "send-keys", "-t", e.pane, "-l", line)
	e.MustTmux(t, "send-keys", "-t", e.pane, "Enter")
}

// sayTo types line into the stub tagged tag in pane, and waits until the
// stub drew its box after that line: $tag.drawn holds the line it took
// last, which a draft in the box comes before. A box drawn after another
// line (one the watcher typed) does not count.
func (e *env) sayTo(t *testing.T, pane, tag, line string) {
	t.Helper()
	drawn := filepath.Join(e.dir, tag+".drawn")
	if err := os.Remove(drawn); err != nil {
		t.Fatal(err)
	}
	e.MustTmux(t, "send-keys", "-t", pane, "-l", line)
	e.MustTmux(t, "send-keys", "-t", pane, "Enter")
	tmuxtest.WaitFor(t, 10*time.Second, tag+"'s box after "+line, func() bool {
		b, err := os.ReadFile(drawn)
		return err == nil && strings.HasSuffix(string(b), line)
	})
}

// launch types line into the shell; the shell saves its exit code as rc.
func (e *env) launch(t *testing.T, rc, line string) {
	t.Helper()
	e.typeLine(t, line+`; echo $? > "$STUB_DIR/`+rc+`"`)
}

func (e *env) keys(t *testing.T, keys ...string) {
	t.Helper()
	e.MustTmux(t, append([]string{"send-keys", "-t", e.pane}, keys...)...)
}

// waitFile waits for a file the stub or the shell writes whole, ending in
// a newline, and returns it without that.
func waitFile(t *testing.T, dir, name string) string {
	t.Helper()
	var b []byte
	tmuxtest.WaitFor(t, 10*time.Second, name, func() bool {
		var err error
		b, err = os.ReadFile(filepath.Join(dir, name))
		return err == nil && len(b) > 0 && b[len(b)-1] == '\n'
	})
	return strings.TrimSuffix(string(b), "\n")
}

func (e *env) file(t *testing.T, name string) string {
	t.Helper()
	return waitFile(t, e.dir, name)
}

func (e *env) number(t *testing.T, name string) int {
	t.Helper()
	n, err := strconv.Atoi(e.file(t, name))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return n
}

// args returns the arguments the stub with tag was started with.
func (e *env) args(t *testing.T, tag string) []string {
	t.Helper()
	e.file(t, tag+".pid")
	b, err := os.ReadFile(filepath.Join(e.dir, tag+".args"))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

func (e *env) release(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e *env) opt(t *testing.T, name string) string {
	t.Helper()
	return e.MustTmux(t, "show-options", "-pqv", "-t", e.pane, name)
}

// run is the launcher's pid, as the pane records it.
func (e *env) run(t *testing.T) int {
	t.Helper()
	n, err := strconv.Atoi(e.opt(t, "@agent_run"))
	if err != nil {
		t.Fatalf("@agent_run: %v", err)
	}
	return n
}

// wantFlag checks the pane's flag, and that it is marked failed exactly
// when its reason says so.
func (e *env) wantFlag(t *testing.T, state, reason string) {
	t.Helper()
	gotState, gotReason := e.opt(t, "@attention"), e.opt(t, "@attention_reason")
	if gotState != state || gotReason != reason {
		t.Errorf("flag = %q %q, want %q %q", gotState, gotReason, state, reason)
	}
	wantMark := ""
	if strings.HasPrefix(reason, "failed: ") {
		wantMark = "1"
	}
	if got := e.opt(t, "@attention_failed"); got != wantMark {
		t.Errorf("@attention_failed = %q, want %q", got, wantMark)
	}
}

func (e *env) wantOpt(t *testing.T, name, want string) {
	t.Helper()
	if got := e.opt(t, name); got != want {
		t.Errorf("%s = %q, want %q", name, got, want)
	}
}

func (e *env) record(t *testing.T, id string) store.Session {
	t.Helper()
	st := &store.Store{Dir: filepath.Join(e.StateHome, "tmux-agent")}
	r, ok, err := st.Load("claude", id)
	if err != nil || !ok {
		t.Fatalf("record %s: ok=%v, %v", id, ok, err)
	}
	return r
}

type notification struct{ title, body string }

func (e *env) notifications() []notification {
	var ns []notification
	for _, c := range e.Calls("notify-send") {
		if slices.Contains(c.Args, "--help") || len(c.Args) < 2 {
			continue
		}
		ns = append(ns, notification{c.Args[len(c.Args)-2], c.Args[len(c.Args)-1]})
	}
	return ns
}

// wantNotification waits for the one notification there must be, then past
// the notifier's settle second, so a second one would show.
func (e *env) wantNotification(t *testing.T, want notification) {
	t.Helper()
	tmuxtest.WaitFor(t, 5*time.Second, "a notification", func() bool { return len(e.notifications()) > 0 })
	time.Sleep(2500 * time.Millisecond)
	if ns := e.notifications(); len(ns) != 1 || ns[0] != want {
		t.Errorf("notifications = %+v, want only %+v", ns, want)
	}
}

// hooks writes hook events, one JSON object per line, for the stub to send.
func (e *env) hooks(t *testing.T, name string, events ...map[string]any) string {
	t.Helper()
	var b strings.Builder
	for _, ev := range events {
		j, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(j)
		b.WriteByte('\n')
	}
	path := filepath.Join(e.dir, name)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func hookEvent(name, session string, fields ...any) map[string]any {
	ev := map[string]any{"hook_event_name": name, "session_id": session}
	for i := 0; i+1 < len(fields); i += 2 {
		ev[fields[i].(string)] = fields[i+1]
	}
	return ev
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// procState reads a process's state (R, S, T and so on) and parent.
func procState(t *testing.T, pid int) (state byte, ppid int) {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		t.Fatalf("process %d: %v", pid, err)
	}
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	ppid, err = strconv.Atoi(f[1])
	if err != nil {
		t.Fatal(err)
	}
	return f[0][0], ppid
}

// waitState waits up to 5 s for the process to be in state want, and
// returns the state it was in last.
func waitState(t *testing.T, pid int, want byte) byte {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		state, _ := procState(t, pid)
		if state == want || time.Now().After(deadline) {
			return state
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The pane runs shell, launcher, agent: the launcher waits on the same
// terminal under the agent's name, and the agent gets the run's pid, and,
// when it takes one, its window's name.
func TestRunProcessTree(t *testing.T) {
	t.Parallel()
	each(t, "", func(t *testing.T, e *env, agent string) {
		e.launch(t, "rc", "STUB_MODE=wait tmux-agent run "+agent+" --model x 'two words'")
		got := e.args(t, "agent")
		want := []string{"--model", "x", "two words"}
		if agent == "claude" {
			// The window is tmux's to name: the agent takes its repo's.
			out, err := e.Cmd(t, "git", "-C", e.Display(t, e.pane, "#{pane_current_path}"),
				"rev-parse", "--path-format=absolute", "--git-common-dir").Output()
			if err != nil {
				t.Fatal(err)
			}
			repo := filepath.Base(filepath.Dir(strings.TrimSpace(string(out))))
			want = append(want, "--name", repo+"-claude")
		}
		if !slices.Equal(got, want) {
			t.Errorf("agent args = %q, want %q", got, want)
		}
		run := e.run(t)
		if got := e.file(t, "agent.run"); got != strconv.Itoa(run) {
			t.Errorf("TMUX_AGENT_RUN = %q, want the launcher's pid %d", got, run)
		}
		if _, ppid := procState(t, e.number(t, "agent.pid")); ppid != run {
			t.Errorf("the agent's parent is %d, want the launcher %d", ppid, run)
		}
		if _, ppid := procState(t, run); strconv.Itoa(ppid) != e.Display(t, e.pane, "#{pane_pid}") {
			t.Errorf("the launcher's parent is %d, want the pane's shell", ppid)
		}
		e.wantOpt(t, "@agent", agent)
		if got := e.Display(t, e.pane, "#{pane_current_command}"); got != agent {
			t.Errorf("pane_current_command = %q, want %q", got, agent)
		}
		e.release(t)
		if rc := e.number(t, "rc"); rc != 0 {
			t.Errorf("exit code = %d, want 0", rc)
		}
		e.wantOpt(t, "@agent_run", "")
		e.wantOpt(t, "@agent", "")
		e.wantFlag(t, "", "")
	})
}

// The agent's exit code is the launcher's, and an interactive run that
// fails is flagged.
func TestRunExitCode(t *testing.T) {
	t.Parallel()
	each(t, "", func(t *testing.T, e *env, agent string) {
		e.launch(t, "rc", "STUB_CODE=3 tmux-agent run "+agent)
		if rc := e.number(t, "rc"); rc != 3 {
			t.Errorf("exit code = %d, want 3", rc)
		}
		e.wantFlag(t, "done", "failed: exit 3")
	})
}

// An agent that dies from a signal takes the launcher with it, so the shell
// sees 128+n.
func TestRunSignalDeath(t *testing.T) {
	t.Parallel()
	each(t, "", func(t *testing.T, e *env, agent string) {
		e.launch(t, "rc", "STUB_MODE=die tmux-agent run "+agent+" && echo ran > \"$STUB_DIR/next\"")
		if rc := e.number(t, "rc"); rc != 128+int(syscall.SIGTERM) {
			t.Errorf("exit code = %d, want %d", rc, 128+int(syscall.SIGTERM))
		}
		if _, err := os.Stat(filepath.Join(e.dir, "next")); err == nil {
			t.Error("&& ran the next command after the agent was killed")
		}
		e.wantFlag(t, "done", "failed: terminated")
	})
}

// Outside tmux the launcher runs the agent in its place.
func TestRunOutsideTmux(t *testing.T) {
	t.Parallel()
	for _, agent := range agents {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			sb, dir := sandbox(t)
			cmd := sb.Cmd(t, "tmux-agent", "run", agent, "a1")
			cmd.Env = append(cmd.Env, "STUB_CODE=3")
			err := cmd.Run()
			if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 3 {
				t.Fatalf("run = %v, want exit 3", err)
			}
			if got := waitFile(t, dir, "agent.run"); got != "" {
				t.Errorf("TMUX_AGENT_RUN = %q outside tmux, want unset", got)
			}
			if ppid := waitFile(t, dir, "agent.ppid"); ppid != strconv.Itoa(os.Getpid()) {
				t.Errorf("the agent's parent is %s, want this test: the launcher runs it in its place", ppid)
			}
		})
	}
}

// The launcher outlives Ctrl-C and Ctrl-\, which reach the agent from the
// terminal.
func TestRunCtrlCTrapped(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, key, sig string }{
		{"Ctrl-C", "C-c", "INT"},
		{`Ctrl-\`, `C-\`, "QUIT"},
	} {
		each(t, c.name, func(t *testing.T, e *env, agent string) {
			e.launch(t, "rc", "STUB_TRAP=1 STUB_MODE=wait tmux-agent run "+agent)
			e.file(t, "agent.pid")
			e.keys(t, c.key)
			e.file(t, "agent."+c.sig)
			e.release(t)
			if rc := e.number(t, "rc"); rc != 0 {
				t.Errorf("exit code = %d, want 0: the agent's", rc)
			}
			e.wantFlag(t, "", "")
		})
	}
}

// An agent that dies from Ctrl-C takes the launcher with it by the same
// signal, so the shell drops the rest of the command line, as it would
// without the launcher.
func TestRunCtrlCKills(t *testing.T) {
	t.Parallel()
	each(t, "", func(t *testing.T, e *env, agent string) {
		e.launch(t, "rc", "STUB_MODE=wait tmux-agent run "+agent)
		e.file(t, "agent.pid")
		e.keys(t, "C-c")
		tmuxtest.WaitFor(t, 10*time.Second, "the run to end", func() bool { return e.opt(t, "@agent_run") == "" })
		e.typeLine(t, `echo $? > "$STUB_DIR/after"`)
		if rc := e.number(t, "after"); rc != 130 {
			t.Errorf("$? = %d, want 130", rc)
		}
		if _, err := os.Stat(filepath.Join(e.dir, "rc")); err == nil {
			t.Error("the shell went on with the command line: the launcher exited instead of dying from SIGINT")
		}
		e.wantFlag(t, "done", "failed: interrupt")
	})
}

// Ctrl-Z stops the agent and the launcher, the shell gets the terminal, and
// fg resumes both. A TUI reads Ctrl-Z as a key and stops only itself; in
// cooked mode the terminal stops the whole job.
func TestRunCtrlZ(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, mode, ready string }{
		{"raw", "raw", "agent.raw"},
		{"cooked", "wait", "agent.pid"},
	} {
		each(t, c.name, func(t *testing.T, e *env, agent string) {
			e.launch(t, "rc1", "STUB_MODE="+c.mode+" tmux-agent run "+agent)
			e.file(t, c.ready)
			pid, run := e.number(t, "agent.pid"), e.run(t)
			e.keys(t, "C-z")
			if rc := e.number(t, "rc1"); rc != 128+int(syscall.SIGTSTP) {
				t.Fatalf("the shell's $? = %d, want %d: the job stopped", rc, 128+int(syscall.SIGTSTP))
			}
			// The terminal stops the launcher and the agent together, but
			// the shell reports the job stopped as soon as the launcher is:
			// the agent may still be on its way.
			for _, p := range []struct {
				name string
				pid  int
			}{{"agent", pid}, {"launcher", run}} {
				if state := waitState(t, p.pid, 'T'); state != 'T' {
					t.Errorf("the %s is in state %c, want stopped", p.name, state)
				}
			}
			e.wantOpt(t, "@agent_run", strconv.Itoa(run))

			e.typeLine(t, `fg; echo $? > "$STUB_DIR/rc2"`)
			if c.mode == "raw" {
				e.file(t, "agent.cont")
				e.keys(t, "-l", "q")
			} else {
				e.release(t)
			}
			if rc := e.number(t, "rc2"); rc != 0 {
				t.Errorf("fg = %d, want 0: both resumed and the agent ended", rc)
			}
			e.wantFlag(t, "", "")
		})
	}
}

// A Ctrl-Z that stops the launcher while it holds tmux-agent's lock stops
// it only once it let the lock go: a stopped holder kept it until fg, and
// every tmux-agent call on the server, other agents' hooks too, waited out
// its wait for it. A tmux stub holds the launcher's tmux calls while it
// holds the lock, so the stop comes inside that time.
func TestRunCtrlZHoldsNoLock(t *testing.T) {
	t.Parallel()
	tmuxtest.Require(t, "flock")
	e := newEnv(t)
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(e.RuntimeDir, "tmux-agent", "lock")
	gate := filepath.Join(e.dir, "tmux.gate")
	e.Stub(t, "tmux", fmt.Sprintf("#!/usr/bin/env bash\n"+
		"while [ -e %[1]q ] && [ -e %[2]q ] && ! flock -n %[2]q true; do sleep 0.05; done\n"+
		"exec %[3]q \"$@\"\n", gate, lock, real))
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(gate) })
	e.launch(t, "rc1", "STUB_MODE=wait tmux-agent run claude")
	var holder int
	tmuxtest.WaitFor(t, 10*time.Second, "the launcher in its time under the lock", func() bool {
		holder = tmuxtest.LockHolder(t, lock)
		argv, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", holder))
		return holder != 0 && strings.HasPrefix(string(argv), "claude\x00run\x00") // the launcher, as its agent's name
	})
	pgid, err := syscall.Getpgid(holder)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(-pgid, syscall.SIGTSTP); err != nil { // the terminal's Ctrl-Z
		t.Fatal(err)
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	if state := waitState(t, holder, 'T'); state != 'T' {
		t.Fatalf("the launcher is in state %c, want stopped", state)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the lock free while the launcher is stopped", func() bool {
		unlock, ok, err := lockfile.TryLock(lock)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			unlock()
		}
		return ok
	})
	if state, _ := procState(t, holder); state != 'T' {
		t.Errorf("the launcher is in state %c after the lock went, want still stopped", state)
	}
}

// The launcher killed with SIGTERM or SIGHUP (a closing terminal, a
// shutdown) passes the signal on and keeps the session for a resume; an
// agent that ends by itself lets it go.
func TestRunEnd(t *testing.T) {
	t.Parallel()
	resume := "tmux-agent revive claude " + sessionA
	for _, c := range []struct {
		name string
		sig  syscall.Signal
	}{{"SIGTERM", syscall.SIGTERM}, {"SIGHUP", syscall.SIGHUP}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			hooks := e.hooks(t, "start.jsonl", hookEvent("SessionStart", sessionA, "source", "startup", "cwd", e.Home))
			e.launch(t, "rc", "STUB_MODE=wait STUB_HOOK="+shellQuote(hooks)+" tmux-agent run claude")
			e.file(t, "agent.pid")
			e.wantOpt(t, "@revive_cmd", resume)
			if err := syscall.Kill(e.run(t), c.sig); err != nil {
				t.Fatal(err)
			}
			if rc := e.number(t, "rc"); rc != 128+int(c.sig) {
				t.Errorf("exit code = %d, want %d", rc, 128+int(c.sig))
			}
			e.wantOpt(t, "@revive_cmd", resume)
			e.wantOpt(t, "@agent_session", sessionA)
			e.wantOpt(t, "@agent_run", "")
			if r := e.record(t, sessionA); r.End != "killed" {
				t.Errorf("record end = %q, want killed", r.End)
			}
		})
	}
	t.Run("exit", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		hooks := e.hooks(t, "start.jsonl", hookEvent("SessionStart", sessionA, "source", "startup", "cwd", e.Home))
		e.launch(t, "rc", "STUB_HOOK="+shellQuote(hooks)+" tmux-agent run claude")
		if rc := e.number(t, "rc"); rc != 0 {
			t.Errorf("exit code = %d, want 0", rc)
		}
		for _, o := range []string{"@revive_cmd", "@agent_session", "@agent", "@agent_run"} {
			e.wantOpt(t, o, "")
		}
		if r := e.record(t, sessionA); r.End != "exited" {
			t.Errorf("record end = %q, want exited", r.End)
		}
	})
}

// A one-shot run is one turn: working from launch, done or failed at exit,
// with one notification that says which. Its own hooks only name the session, and it leaves
// no resume command.
func TestRunOneShot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, code, reason string
		note               notification
	}{
		{"finished", "0", "finished", notification{"w-a is done", "finished"}},
		{"failed", "2", "failed: exit 2", notification{"w-a failed", "exit 2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.MustTmux(t, "rename-window", "-t", e.pane, "w-a")
			hooks := e.hooks(t, "turn.jsonl",
				hookEvent("SessionStart", sessionA, "source", "startup", "cwd", e.Home),
				hookEvent("UserPromptSubmit", sessionA, "prompt", "say hi"),
				hookEvent("Stop", sessionA),
			)
			e.launch(t, "rc", "STUB_CODE="+c.code+" STUB_MODE=wait STUB_HOOK="+shellQuote(hooks)+" tmux-agent run claude -p 'say hi'")
			e.file(t, "agent.pid")
			e.wantFlag(t, "working", "")
			e.wantOpt(t, "@agent_session", sessionA)
			e.wantOpt(t, "@revive_cmd", "")
			e.release(t)
			if rc := e.number(t, "rc"); strconv.Itoa(rc) != c.code {
				t.Errorf("exit code = %d, want %s", rc, c.code)
			}
			e.wantFlag(t, "done", c.reason)
			e.wantNotification(t, c.note)
			e.wantOpt(t, "@revive_cmd", "")
		})
	}
}

// A claude started inside the agent's tool call inherits the pane and the
// run; its hooks leave both alone, whether it bypasses the launcher or goes
// through it.
func TestRunNestedAgent(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, inner string }{
		{"direct", "claude -p inner"},
		{"launcher", "tmux-agent run claude -p inner"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			outer := e.hooks(t, "outer.jsonl", hookEvent("SessionStart", sessionA, "source", "startup", "cwd", e.Home))
			inner := e.hooks(t, "inner.jsonl",
				hookEvent("SessionStart", sessionB, "source", "startup", "cwd", e.Home),
				hookEvent("UserPromptSubmit", sessionB, "prompt", "inner"),
				hookEvent("Stop", sessionB),
				hookEvent("SessionEnd", sessionB, "reason", "other"),
			)
			e.launch(t, "rc", fmt.Sprintf("STUB_MODE=nested STUB_HOOK=%s STUB_INNER_HOOK=%s STUB_INNER=%s tmux-agent run claude",
				shellQuote(outer), shellQuote(inner), shellQuote(c.inner)))
			e.file(t, "inner.rc")
			run := e.run(t)
			if got := e.file(t, "inner.run"); got != strconv.Itoa(run) {
				t.Fatalf("the inner agent's TMUX_AGENT_RUN = %q, want the outer run %d", got, run)
			}
			if got, want := e.file(t, "inner.ppid"), e.file(t, "agent.pid"); got != want {
				t.Errorf("the inner agent's parent is %s, want the outer agent %s", got, want)
			}
			e.wantOpt(t, "@agent_session", sessionA)
			e.wantOpt(t, "@revive_cmd", "tmux-agent revive claude "+sessionA)
			e.wantFlag(t, "", "")
			e.release(t)
			if rc := e.number(t, "rc"); rc != 0 {
				t.Errorf("exit code = %d, want 0", rc)
			}
		})
	}
}

// A turn that ends while agents the agent started run below it (a script
// of claude -p runs, as a background shell) leaves the pane working, with
// the runs on the pane; when the last one ends, the turn is done.
func TestRunNestedRunsHoldTheTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	start := e.hooks(t, "start.jsonl",
		hookEvent("SessionStart", sessionA, "source", "startup", "cwd", e.Home),
		hookEvent("UserPromptSubmit", sessionA, "prompt", "run the tests"))
	stop := e.hooks(t, "stop.jsonl", hookEvent("Stop", sessionA))
	e.launch(t, "rc", fmt.Sprintf("STUB_MODE=spawn STUB_HOOK=%s STUB_LATE_HOOK=%s STUB_INNER=%s tmux-agent run claude",
		shellQuote(start), shellQuote(stop), shellQuote("claude -p inner")))
	e.file(t, "late.sent")
	e.wantFlag(t, "working", "")
	e.wantOpt(t, "@agent_nested", "claude")

	if err := os.WriteFile(filepath.Join(e.dir, "inner.release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the turn to end with the run", func() bool {
		if out, err := e.Command(t, e.pane, "tmux-agent", "status").CombinedOutput(); err != nil {
			t.Fatalf("tmux-agent status: %v: %s", err, out)
		}
		return e.opt(t, "@attention") == "done"
	})
	e.wantFlag(t, "done", "turn ended")
	e.wantOpt(t, "@agent_nested", "")
	e.release(t)
	e.number(t, "rc")
}

// --resume names the session the run resumes, so its start brings back what
// the session was waiting on before the restart.
func TestRunResume(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	st := &store.Store{Dir: filepath.Join(e.StateHome, "tmux-agent")}
	if err := st.Save(store.Session{
		Agent: "claude", ID: sessionA, Cwd: e.Home, State: "needs-you", Reason: "Bash(make)",
		Title: "write the docs", Updated: time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	hooks := e.hooks(t, "resume.jsonl", hookEvent("SessionStart", sessionA, "source", "resume", "cwd", e.Home))
	e.launch(t, "rc", "STUB_MODE=wait STUB_HOOK="+shellQuote(hooks)+" tmux-agent run claude --resume "+sessionA)
	e.file(t, "agent.pid")
	e.wantFlag(t, "needs-you", "before restart: Bash(make)")
	if got := e.Display(t, e.pane, "#{window_name}"); got != "write the docs" {
		t.Errorf("window = %q, want the recorded title", got)
	}
	e.wantOpt(t, "@agent_resume", "")
	e.release(t)
	e.number(t, "rc")
}

// holdLockUntilGivenUp takes tmux-agent's lock, runs act, and lets the
// lock go once a process ("": any) logged that it waited for it in vain.
func (e *env) holdLockUntilGivenUp(t *testing.T, pid string, act func()) {
	t.Helper()
	unlock, err := lockfile.Lock(t.Context(), filepath.Join(e.RuntimeDir, "tmux-agent", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	act()
	given := regexp.MustCompile(`(?m)^\S+ ` + cmp.Or(pid, `\d+`) + ` going on without the lock`)
	log := filepath.Join(e.StateHome, "tmux-agent", "log")
	tmuxtest.WaitFor(t, 10*time.Second, "a wait for the lock in vain", func() bool {
		b, _ := os.ReadFile(log)
		return given.Match(b)
	})
}

// A launcher that starts while the lock stays taken past its wait for it
// still records its run: the record has its time after the wait.
func TestRunRegistersWhileLockBusy(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pane := e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-n", "agent-a", "-P", "-F", "#{pane_id}")
	e.WaitForContent(t, pane, "$")
	e.holdLockUntilGivenUp(t, "", func() {
		e.MustTmux(t, "send-keys", "-t", pane, "-l", "STUB_MODE=chat STUB_TAG=agent-a STUB_SESSION="+sessionA+" tmux-agent run claude")
		e.MustTmux(t, "send-keys", "-t", pane, "Enter")
	})
	tmuxtest.WaitFor(t, 10*time.Second, "the run's record", func() bool {
		return e.paneOpt(t, pane, "@agent_run") != "" && e.paneOpt(t, pane, "@agent_session") == sessionA
	})
}
