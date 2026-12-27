package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Claude Code's file for a process says when it went idle, also with a
// background shell running; busy, a
// dialog, another session or no file say nothing.
func TestIdleSince(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string { return map[string]string{"HOME": home}[k] }
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const session = "11111111-1111-1111-1111-111111111111"
	at := time.UnixMilli(1794698366044)
	tests := []struct {
		name, body string
		ok         bool
	}{
		{"idle", `{"pid":42,"sessionId":"` + session + `","status":"idle","statusUpdatedAt":1794698366044}`, true},
		{"idle with a background shell", `{"pid":42,"sessionId":"` + session + `","status":"shell","statusUpdatedAt":1794698366044}`, true},
		{"busy", `{"pid":42,"sessionId":"` + session + `","status":"busy","statusUpdatedAt":1794698366044}`, false},
		{"waiting", `{"pid":42,"sessionId":"` + session + `","status":"waiting","waitingFor":"dialog open","statusUpdatedAt":1794698366044}`, false},
		{"another session", `{"pid":42,"sessionId":"22222222-2222-2222-2222-222222222222","status":"idle","statusUpdatedAt":1794698366044}`, false},
		{"no time", `{"pid":42,"sessionId":"` + session + `","status":"idle"}`, false},
		{"half written", `{"pid":42,"sessionId":"` + session, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "42.json"), []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, ok := Claude{}.IdleSince(t.Context(), 42, session, getenv)
			if ok != tt.ok || (ok && !got.Equal(at)) {
				t.Errorf("IdleSince = %v, %v; want ok %v at %v", got, ok, tt.ok, at)
			}
		})
	}
	if _, ok := (Claude{}).IdleSince(t.Context(), 43, session, getenv); ok {
		t.Error("IdleSince of a process with no file: ok")
	}
	if got, want := (Claude{}).StatusFile(42, getenv), filepath.Join(dir, "42.json"); got != want {
		t.Errorf("StatusFile = %q, want %q", got, want)
	}
}

// A session's SendMessage addresses are the name in its process's file and
// the socket it names; another session, or no file, give none.
func TestPeerAddresses(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string { return map[string]string{"HOME": home}[k] }
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const session = "11111111-1111-1111-1111-111111111111"
	tests := []struct {
		name, body string
		to         []string
	}{
		{
			"named", `{"pid":42,"sessionId":"` + session + `","name":"proj-a-1f","messagingSocketPath":"/run/s/42.sock","status":"busy"}`,
			[]string{"proj-a-1f", "uds:/run/s/42.sock"},
		},
		{"another session", `{"pid":42,"sessionId":"22222222-2222-2222-2222-222222222222","name":"proj-a-1f"}`, nil},
		{"no name", `{"pid":42,"sessionId":"` + session + `","status":"idle"}`, nil},
		{"half written", `{"pid":42,"sessionId":"` + session, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "42.json"), []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := (Claude{}).PeerAddresses(42, session, getenv); !slices.Equal(got, tt.to) {
				t.Errorf("PeerAddresses = %q, want %q", got, tt.to)
			}
		})
	}
	if got := (Claude{}).PeerAddresses(43, session, getenv); got != nil {
		t.Errorf("PeerAddresses of a process with no file = %q", got)
	}
}

// Claude Code's process stays busy while subagents run after a turn's end;
// the transcript's last turn_duration row says that the turn is over.
func TestAwaitsSubagents(t *testing.T) {
	const (
		answer  = `{"type":"assistant","timestamp":"2026-01-02T10:00:00Z","message":{"stop_reason":"end_turn"}}`
		waiting = `{"type":"system","subtype":"turn_duration","pendingBackgroundAgentCount":2,"timestamp":"2026-01-02T10:00:01Z"}`
		none    = `{"type":"system","subtype":"turn_duration","timestamp":"2026-01-02T10:00:01Z"}`
		report  = `{"type":"user","timestamp":"2026-01-02T10:00:02Z","message":{"content":"<task-notification>"}}`
		beside  = `{"type":"assistant","isSidechain":true,"timestamp":"2026-01-02T10:00:02Z","message":{}}`
		command = `{"type":"user","timestamp":"2026-01-02T10:00:02Z","message":{"content":"<command-name>/model</command-name>"}}`
		other   = `{"type":"last-prompt"}`
	)
	for _, c := range []struct {
		name string
		rows []string
		want bool
	}{
		{"the turn ended", []string{answer, waiting}, true},
		{"rows of no turn after it", []string{answer, waiting, other, beside, command}, true},
		{"no subagent runs", []string{answer, none}, false},
		{"its end is not written yet", []string{waiting, report, answer}, false},
		{"a report started a turn", []string{answer, waiting, report}, false},
		{"empty", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			transcript := filepath.Join(t.TempDir(), "t.jsonl")
			if err := os.WriteFile(transcript, []byte(strings.Join(c.rows, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			at, ok := Claude{}.AwaitsSubagents(transcript)
			if ok != c.want || ok && !at.Equal(time.Date(2026, 1, 2, 10, 0, 1, 0, time.UTC)) {
				t.Errorf("AwaitsSubagents = %v, %v; want %v at the row's time", at, ok, c.want)
			}
		})
	}
}
