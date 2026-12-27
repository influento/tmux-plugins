package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

const agySession = "bbbbbbbb-1111-4222-8333-444444444444"

// An agy transcript names no folder: an agy session counts in the folder its
// record holds, and takes its title from its first prompt, which agy wraps.
func TestTokensAgySession(t *testing.T) {
	t.Parallel()
	for _, old := range []bool{false, true} {
		name := "new"
		if old {
			name = "tally_before_fix"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, stdout, stderr := tokensApp(t)
			transcript := filepath.Join(a.getenv("HOME"), ".gemini", "antigravity-cli", "brain", agySession, ".system_generated", "logs", "transcript.jsonl")
			if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
				t.Fatal(err)
			}
			lines := []string{
				`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-01-05T10:00:00Z","content":"<USER_REQUEST>\nfix the gate\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-01-05T12:00:00+02:00.\n</ADDITIONAL_METADATA>"}`,
				`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-05T10:00:01Z","model":"gemini-4-neon-medium","input_tokens":700,"cache_read_tokens":0,"output_tokens":70}`,
			}
			if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := a.env.Store.Update("agy", agySession, func(s *store.Session) {
				s.Transcript, s.Cwd = transcript, "/work/proj-a"
			}); err != nil {
				t.Fatal(err)
			}
			if old { // as a pass before the fix wrote it: read to the end, no folder, no title
				fi, err := os.Stat(transcript)
				if err != nil {
					t.Fatal(err)
				}
				u := store.Usage{Agent: "agy", Session: agySession, Transcript: transcript, Offset: fi.Size(), Recent: []string{"1"}, Version: store.UsageCalls}
				if err := a.env.Store.SaveUsage(u); err != nil {
					t.Fatal(err)
				}
			}
			if code := a.tokenReport([]string{"--by", "session", "--since", "all", "--path", "/work/proj-a", "--json"}, tokensNow); code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			var r struct {
				Rows []struct {
					Key     string `json:"key"`
					Agent   string `json:"agent"`
					Session string `json:"session"`
				} `json:"rows"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
				t.Fatalf("%v: %s", err, stdout)
			}
			want := "bbbbbbbb proj-a · fix the gate"
			for _, row := range r.Rows {
				if row.Agent == "agy" && row.Session == agySession {
					if row.Key != want {
						t.Errorf("agy row = %q, want %q", row.Key, want)
					}
					return
				}
			}
			t.Errorf("no agy row in %s", stdout)
		})
	}
}
