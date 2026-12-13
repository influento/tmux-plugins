package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// eventLogApp is an app whose events.jsonl.old and events.jsonl hold
// lines of two windows and two sessions, an hour and a half apart.
func eventLogApp(t *testing.T) (*app, func() string, time.Time) {
	t.Helper()
	a, stdout, stderr := spendApp(t)
	dir := filepath.Join(a.getenv("XDG_STATE_HOME"), "tmux-agent")
	writeHistory(t, filepath.Join(dir, "events.jsonl.old"), []string{
		`{"v":1,"at":"2026-01-05T09:00:00Z","event":"session.start","pane":"%1","window":"win-a","agent":"claude","session":"sess-a"}`,
		`{"v":1,"at":"2026-01-05T09:01:00Z","event":"flag","pane":"%2","window":"win-b","agent":"claude","session":"sess-b","to":"working"}`,
	})
	writeHistory(t, filepath.Join(dir, "events.jsonl"), []string{
		`{"v":1,"at":"2026-01-05T10:00:00Z","event":"flag","pane":"%1","window":"win-a","agent":"claude","session":"sess-a","to":"done"}`,
		`{"v":1,"at":"2026-01-05T10:01:00Z","event":"flag","pane":"%2","window":"win-b","agent":"claude","session":"sess-b","to":"done"}`,
	})
	now := time.Date(2026, 1, 5, 10, 30, 0, 0, time.UTC)
	return a, func() string {
		if stderr.Len() > 0 {
			t.Logf("stderr: %s", stderr)
		}
		s := stdout.String()
		stdout.Reset()
		return s
	}, now
}

// countWith is how many lines of out hold text.
func countWith(out, text string) int {
	n := 0
	for l := range strings.Lines(out) {
		if strings.Contains(l, text) {
			n++
		}
	}
	return n
}

// log --window prints only that window's lines, --session only that
// session's, --since only the last span's: from .old and the current file.
func TestLogFilters(t *testing.T) {
	t.Parallel()
	a, out, now := eventLogApp(t)
	if code := a.logCommand([]string{"--window", "win-a"}, now); code != 0 {
		t.Fatalf("--window: exit %d", code)
	}
	if got := out(); strings.Count(got, "\n") != 2 || countWith(got, "win-a") != 2 {
		t.Errorf("--window win-a printed:\n%s\nwant win-a's two lines alone", got)
	}
	if code := a.logCommand([]string{"--session", "sess-b"}, now); code != 0 {
		t.Fatalf("--session: exit %d", code)
	}
	if got := out(); strings.Count(got, "\n") != 2 || countWith(got, "win-b") != 2 {
		t.Errorf("--session sess-b printed:\n%s\nwant win-b's two lines alone", got)
	}
	if code := a.logCommand([]string{"--since", "1h"}, now); code != 0 {
		t.Fatalf("--since: exit %d", code)
	}
	if got := out(); strings.Count(got, "\n") != 2 || countWith(got, "done") != 2 {
		t.Errorf("--since 1h printed:\n%s\nwant the two done lines alone", got)
	}
}

// log --json prints lines that parse as JSON, each with v, at and event.
func TestLogJSON(t *testing.T) {
	t.Parallel()
	a, out, now := eventLogApp(t)
	if code := a.logCommand([]string{"--json"}, now); code != 0 {
		t.Fatalf("exit %d", code)
	}
	got := out()
	if n := strings.Count(got, "\n"); n != 4 {
		t.Errorf("printed %d lines, want 4:\n%s", n, got)
	}
	for l := range strings.Lines(got) {
		var v map[string]any
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Errorf("%q: %v", l, err)
			continue
		}
		for _, k := range []string{"v", "at", "event"} {
			if _, ok := v[k]; !ok {
				t.Errorf("%q has no %s", l, k)
			}
		}
	}
}

// A line written with no window, by a part that knew only the pane, is in
// log --window for the window of its pane's last line, with that line's
// session until the session's end.
func TestLogFillsWindow(t *testing.T) {
	t.Parallel()
	a, out, now := eventLogApp(t)
	writeHistory(t, filepath.Join(a.getenv("XDG_STATE_HOME"), "tmux-agent", "events.jsonl"), []string{
		`{"v":1,"at":"2026-01-05T10:00:00Z","event":"session.start","pane":"%1","window":"win-a","agent":"claude","session":"sess-a"}`,
		`{"v":1,"at":"2026-01-05T10:01:00Z","event":"move","pane":"%1","agent":"claude","step":"typed"}`,
		`{"v":1,"at":"2026-01-05T10:02:00Z","event":"session.end","pane":"%1","agent":"claude","reason":"killed"}`,
		`{"v":1,"at":"2026-01-05T10:03:00Z","event":"flag","pane":"%1","window":"win-a","from":"done","to":"idle"}`,
	})
	if code := a.logCommand([]string{"--window", "win-a", "--since", "1h"}, now); code != 0 {
		t.Fatalf("exit %d", code)
	}
	got := out()
	for _, want := range []string{"move", "session.end"} {
		if countWith(got, want) != 1 || countWith(got, "sess-a") != 3 {
			t.Errorf("log --window win-a printed:\n%s\nwant one %s line, and sess-a on the first three", got, want)
		}
	}
}
