package claude

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// recapRow is a transcript line with the fields every line of a session
// has; m holds its own.
func recapRow(t *testing.T, kind, at, content string, m map[string]any) string {
	t.Helper()
	row := map[string]any{
		"type": kind, "cwd": "/work/proj-a", "gitBranch": "topic", "entrypoint": "cli", "timestamp": at,
		"message": map[string]any{"role": kind, "id": at, "stop_reason": "end_turn", "content": content},
	}
	maps.Copy(row, m)
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeRecap(t *testing.T, rows ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRecap(t *testing.T) {
	t.Parallel()
	const (
		at1 = "2026-12-01T10:00:00Z"
		at2 = "2026-12-01T11:00:00Z"
		at3 = "2026-12-01T12:00:00Z"
		at4 = "2026-12-01T13:00:00Z"
	)
	user := func(at, text string) string { return recapRow(t, "user", at, text, nil) }
	answer := func(at, text string) string { return recapRow(t, "assistant", at, text, nil) }
	command := func(at, name, args string) string {
		return user(at, "<command-message>x</command-message>\n<command-name>"+name+"</command-name>\n<command-args>"+args+"</command-args>")
	}
	at := func(s string) time.Time {
		d, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	base := spec.Recap{Dir: "/work/proj-a", Branch: "topic"}
	with := func(first, last, answer, when string) spec.Recap {
		r := base
		r.First, r.Last, r.Answer, r.At = first, last, answer, at(when)
		return r
	}
	for name, c := range map[string]struct {
		rows []string
		want spec.Recap
	}{
		"prompts and answer": {
			[]string{user(at1, "fix it"), answer(at2, "done"), user(at3, "more"), answer(at4, "done too")},
			with("fix it", "more", "done too", at4),
		},
		"a prompt with no answer yet": {
			[]string{user(at1, "fix it"), answer(at2, "done"), user(at3, "more")},
			with("fix it", "more", "", at3),
		},
		"a warm ping at the end": {
			[]string{user(at1, "fix it"), answer(at2, "done"), user(at3, adapter.WarmPrompt), answer(at4, "ok")},
			with("fix it", "fix it", "done", at2),
		},
		"what Claude Code writes as the user": {
			[]string{
				recapRow(t, "user", at1, "Caveat: local", map[string]any{"isMeta": true}),
				user(at1, "<local-command-stdout></local-command-stdout>"),
				user(at2, "fix it"), answer(at3, "done"),
				recapRow(t, "user", at4, "a shell ended", map[string]any{"rowSource": "harness"}),
			},
			with("fix it", "fix it", "done", at3),
		},
		"commands": {
			[]string{command(at1, "/clear", ""), command(at2, "/goal", "all tests pass"), answer(at3, "done"), command(at4, "/compact", "")},
			with("/goal all tests pass", "/goal all tests pass", "done", at3),
		},
		"a paste in a prompt": {
			[]string{user(at1, `look: <pasted_content id="1a">the log</pasted_content id="1a">`)},
			with("look: the log", "look: the log", "", at1),
		},
		"a subagent's lines": {
			[]string{user(at1, "fix it"), answer(at2, "done"), recapRow(t, "assistant", at3, "its own", map[string]any{"isSidechain": true})},
			with("fix it", "fix it", "done", at2),
		},
		"no prompt": {[]string{command(at1, "/clear", "")}, base},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := Claude{}.Recap(writeRecap(t, c.rows...))
			if err != nil {
				t.Fatal(err)
			}
			if c.want.First == "" {
				got.Branch = c.want.Branch // unread without a prompt
			}
			if got != c.want {
				t.Errorf("Recap =\n%+v\nwant\n%+v", got, c.want)
			}
		})
	}
}

// A session a one-shot run started counts as one until a user goes on
// with it.
func TestRecapOneShot(t *testing.T) {
	t.Parallel()
	shot := recapRow(t, "user", "2026-12-01T10:00:00Z", "fix it", map[string]any{"entrypoint": headless})
	for _, c := range []struct {
		rows []string
		want bool
	}{
		{[]string{shot}, true},
		{[]string{shot, recapRow(t, "user", "2026-12-01T11:00:00Z", "go on", nil)}, false},
	} {
		got, err := Claude{}.Recap(writeRecap(t, c.rows...))
		if err != nil || got.OneShot != c.want {
			t.Errorf("%d lines: OneShot %v, %v; want %v", len(c.rows), got.OneShot, err, c.want)
		}
	}
}
