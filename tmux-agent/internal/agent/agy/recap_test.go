package agy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

// agy's recap leaves out a warm ping and its answer, a command with no
// words, and the answers that only call tools.
func TestRecap(t *testing.T) {
	t.Parallel()
	step := 0
	row := func(hour int, source, kind, content, more string) string {
		step++
		return fmt.Sprintf(`{"step_index":%d,"source":%q,"type":%q,"status":"DONE","created_at":"2026-12-01T%02d:00:00Z","content":%q%s}`,
			step, source, kind, hour, content, more)
	}
	user := func(hour int, text string) string {
		return row(hour, "USER_EXPLICIT", "USER_INPUT", "<USER_REQUEST>\n"+text+"\n</USER_REQUEST>", "")
	}
	rows := []string{
		user(9, "/compact"),
		user(10, "paint the fence"),
		row(11, "MODEL", "PLANNER_RESPONSE", "looking", `,"tool_calls":[{"name":"run_command"}]`),
		row(12, "MODEL", "PLANNER_RESPONSE", "painted", ""),
		user(13, adapter.WarmPrompt),
		row(14, "MODEL", "PLANNER_RESPONSE", "ok", ""),
	}
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Agy{}.Recap(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC); got.First != "paint the fence" || got.Last != got.First || got.Answer != "painted" || !got.At.Equal(want) {
		t.Errorf("Recap = %+v; want paint the fence, painted, at %v", got, want)
	}
}
