package contract

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// agyUsage is what the stand-in agy prints for `agy usage --json`: the
// Gemini models' group, and the Claude and GPT models' one.
const agyUsage = `{"conversation_id":"","status":"SUCCESS","response":"","command":{"name":"usage","data":{"groups":[` +
	`{"name":"Gemini Models","buckets":[` +
	`{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.07,"reset_time":"2026-12-15T13:50:44Z"},` +
	`{"id":"gemini-5h","window":"5h","remaining_fraction":0.64,"reset_time":"2026-12-14T22:53:53Z"}]},` +
	`{"name":"Claude and GPT models","buckets":[` +
	`{"id":"3p-weekly","window":"weekly","remaining_fraction":0.75,"reset_time":"2026-12-18T09:00:00Z"},` +
	`{"id":"3p-5h","window":"5h","remaining_fraction":1}]}]}}}`

// stubAgy puts a stand-in agy on PATH: `agy usage` notes its call in
// agy-calls and does what the file agy-mode says: print the usage, fail,
// or hang.
func stubAgy(t *testing.T, e *env, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.Home, "agy-mode"), []byte(mode), 0o600); err != nil {
		t.Fatal(err)
	}
	e.Stub(t, "agy", fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
[[ "${1:-}" == usage ]] || exit 0
echo "$*" >> %[1]q/agy-calls
case "$(cat %[1]q/agy-mode)" in
  fail) echo "no server" >&2; exit 1 ;;
  hang) exec sleep 60 ;;
esac
printf '%%s\n' %[2]q
`, e.Home, agyUsage))
}

func agyCalls(e *env) int {
	b, _ := os.ReadFile(filepath.Join(e.Home, "agy-calls")) // none before the first
	return strings.Count(string(b), "\n")
}

// agyTurnEnd sends agy's hooks of a session's start and a turn's end from
// pane, and returns how long the turn end's hook took.
func agyTurnEnd(t *testing.T, e *env, pane, session string) time.Duration {
	t.Helper()
	hook := func(event, extra string) time.Duration {
		begin := time.Now()
		in := fmt.Sprintf(`{"hookEventName":%q,"conversationId":%q,"cwd":%q%s}`, event, session, e.Home, extra)
		if _, stderr, code := e.tmuxAgentIn(t, pane, in, "hook", "agy"); code != 0 || stderr != "" {
			t.Errorf("hook %s: exit %d, %q", event, code, stderr)
		}
		return time.Since(begin)
	}
	hook("SessionStart", "")
	return hook("Stop", `,"terminationReason":"STOP","fullyIdle":true`)
}

// agyLines are the usage log's agy lines, as agent group five seven.
func agyLines(t *testing.T, e *env) []string {
	t.Helper()
	type line struct {
		usageLine
		Group string `json:"group"`
	}
	var out []string
	for _, l := range jsonLines[line](t, e, "usage.jsonl") {
		out = append(out, l.Agent+" "+l.Group+" "+strings.TrimPrefix(l.usageLine.String(), l.Agent+" "+l.Session+" "))
	}
	return out
}

// An agy turn's end logs a reading of each group of agy's limits, as agy
// usage gives them; a second within 5 min, from any pane, asks agy no more.
func TestAgyLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	stubAgy(t, e, "ok")
	agyTurnEnd(t, e, e.pane, sessionA)
	tmuxtest.WaitFor(t, 10*time.Second, "two agy readings", func() bool { return len(agyLines(t, e)) == 2 })
	want := []string{
		fmt.Sprintf("agy gemini 36@%d 93@%d", time.Date(2026, 12, 14, 22, 53, 53, 0, time.UTC).Unix(), time.Date(2026, 12, 15, 13, 50, 44, 0, time.UTC).Unix()),
		fmt.Sprintf("agy 3p 0@%d 25@%d", time.Time{}.Unix(), time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC).Unix()),
	}
	if got := agyLines(t, e); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("agy readings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	other := e.MustTmux(t, "new-window", "-d", "-t", "proj-a:", "-P", "-F", "#{pane_id}")
	agyTurnEnd(t, e, e.pane, sessionA)
	agyTurnEnd(t, e, other, sessionB)
	if _, stderr, code := e.tmuxAgent(t, "limits", "agy"); code != 0 {
		t.Errorf("limits agy: exit %d, %q", code, stderr)
	}
	if n := agyCalls(e); n != 1 {
		t.Errorf("agy usage ran %d times; want 1", n)
	}
	if n := len(agyLines(t, e)); n != 2 {
		t.Errorf("%d agy readings; want 2", n)
	}
}

// An agy usage that fails, or hangs, logs no reading, and the turn end's
// hook takes no longer for it.
func TestAgyLimitsFail(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"fail", "hang"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			stubAgy(t, e, mode)
			if took := agyTurnEnd(t, e, e.pane, sessionA); took > 2*time.Second {
				t.Errorf("the turn end's hook took %v", took)
			}
			tmuxtest.WaitFor(t, 10*time.Second, "agy usage to run", func() bool { return agyCalls(e) == 1 })
			if mode == "fail" {
				e.waitLog(t, "limits agy: agy usage")
			}
			if got := agyLines(t, e); got != nil {
				t.Errorf("agy readings %q; want none", got)
			}
		})
	}
}
