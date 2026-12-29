package handoff

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// usageAgent has the transcript of sessionA, with one call.
type usageAgent struct {
	spec.Generic
	call spec.Call
}

func (usageAgent) Transcripts(func(string) string) ([]spec.SessionFiles, error) {
	return []spec.SessionFiles{{Session: sessionA, Transcript: sessionA + ".jsonl"}}, nil
}

func (u usageAgent) ReadUsage(string, int64, []string) (spec.UsageRead, error) {
	return spec.UsageRead{Calls: []spec.Call{u.call}}, nil
}

func (usageAgent) Title(string) (string, bool) { return "fix the build", false }

func TestMoveDataIgnoresEmptyNewSession(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}

	writeMoveRecord := func(session string, m move) {
		t.Helper()
		dir := handoffDir(getenv, session)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, moveFile), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	typed := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	answered := typed.Add(5 * time.Second)
	// A stray move.json directly under the handoff root must not be read when a
	// handoff log entry has an empty New session.
	writeMoveRecord("", move{
		Version: moveVersion,
		Old:     "",
		Typed:   typed.UnixMilli(),
	})
	writeMoveRecord(sessionA, move{
		Version:  moveVersion,
		Old:      sessionA,
		Typed:    typed.UnixMilli(),
		Answered: answered.UnixMilli(),
	})

	st := &store.Store{Dir: t.TempDir()}
	if err := st.AddHandoff(store.Handoff{
		At:    typed,
		What:  store.HandoffStopped,
		Agent: usageAgent{}.Name(),
		Pane:  "%1",
		Old:   sessionA,
		New:   "",
	}); err != nil {
		t.Fatal(err)
	}

	a := usageAgent{call: spec.Call{At: typed.Add(time.Second), Model: "m1", Tokens: spec.Tokens{Output: 42}}}
	e := &Env{Store: st, Getenv: getenv}

	got, err := e.MoveData(a)
	if err != nil {
		t.Fatalf("MoveData error = %v", err)
	}
	if _, ok := got.Turns[""]; ok {
		t.Errorf("MoveData populated Turns[\"\"] = %+v; want absent", got.Turns[""])
	}
	wantTurn := got.Turns[sessionA]
	if !wantTurn.Typed.Equal(typed) || !wantTurn.Answered.Equal(answered) {
		t.Errorf("MoveData Turns[%q] = %+v; want Typed=%v Answered=%v", sessionA, wantTurn, typed, answered)
	}
	if len(got.Calls[sessionA]) != 1 || got.Calls[sessionA][0].Tokens.Output != 42 {
		t.Errorf("MoveData Calls[%q] = %+v; want 1 call with 42 output tokens", sessionA, got.Calls[sessionA])
	}
}
