package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUpdateMergesAndKeepsMode(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	const id = "11111111-2222-4333-8444-555555555555"
	if err := s.Update("agent-a", id, func(r *Session) { r.State, r.Cwd = "working", "/src/proj-a" }); err != nil {
		t.Fatal(err)
	}
	if err := s.Update("agent-a", id, func(r *Session) { r.Title = "fix the tests" }); err != nil {
		t.Fatal(err)
	}
	r, ok, err := s.Load("agent-a", id)
	if err != nil || !ok {
		t.Fatalf("Load: ok=%v err=%v", ok, err)
	}
	if r.State != "working" || r.Cwd != "/src/proj-a" || r.Title != "fix the tests" || r.Agent != "agent-a" || r.ID != id || r.Updated == 0 {
		t.Errorf("record = %+v", r)
	}
	for _, p := range []string{filepath.Join(s.Dir, "sessions"), filepath.Join(s.Dir, "sessions", "agent-a")} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v (%v), want 0700", p, fi.Mode().Perm(), err)
		}
	}
	fi, err := os.Stat(filepath.Join(s.Dir, "sessions", "agent-a", id+".json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("record mode %v (%v), want 0600", fi.Mode().Perm(), err)
	}
}

func TestLoadMissing(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	if _, ok, err := s.Load("agent-a", "none"); ok || err != nil {
		t.Errorf("Load of a missing record: ok=%v err=%v", ok, err)
	}
}

// A session id from a hook payload names a file: anything that could leave
// the folder is refused.
func TestNamesAreChecked(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	for _, bad := range []string{"", "..", "../x", "a/b", ".hidden", "a b"} {
		if err := s.Update("agent-a", bad, func(*Session) {}); err == nil {
			t.Errorf("Update(%q) succeeded", bad)
		}
		if err := s.Update(bad, "id", func(*Session) {}); err == nil {
			t.Errorf("Update with agent %q succeeded", bad)
		}
	}
}

// A damaged record is replaced, not a reason to stop recording.
func TestUpdateReplacesDamagedRecord(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
	}{
		{"syntax", "{not json"},
		{"empty", ""},
		{"array", "[]"},
		{"string", `"bare"`},
		{"field_type", `{"started":"bad"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &Store{Dir: t.TempDir()}
			p := filepath.Join(s.Dir, "sessions", "agent-a", "id.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := s.Update("agent-a", "id", func(r *Session) { r.State = "done" }); err != nil {
				t.Fatal(err)
			}
			if r, _, err := s.Load("agent-a", "id"); err != nil || r.State != "done" {
				t.Errorf("record = %+v (%v)", r, err)
			}
		})
	}
	t.Run("io_error", func(t *testing.T) {
		t.Parallel()
		s := &Store{Dir: t.TempDir()}
		p := filepath.Join(s.Dir, "sessions", "agent-a", "id.json")
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := s.Update("agent-a", "id", func(r *Session) { r.State = "done" }); err == nil {
			t.Error("Update succeeded when record path is a directory")
		}
	})
}

func TestUpdateSubagentReplacesDamagedRecord(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
	}{
		{"syntax", "{not json"},
		{"empty", ""},
		{"array", "[]"},
		{"string", `"bare"`},
		{"field_type", `{"started":"bad"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &Store{Dir: t.TempDir()}
			p := filepath.Join(s.Dir, "sessions", "agent-a", "s1", "subagents", "a1.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := s.UpdateSubagent("agent-a", "s1", "a1", func(r *Subagent) { r.Type = "Explore" }); err != nil {
				t.Fatal(err)
			}
			if r, ok, err := s.LoadSubagent("agent-a", "s1", "a1"); err != nil || !ok || r.Type != "Explore" {
				t.Errorf("record = %+v, %v (%v)", r, ok, err)
			}
		})
	}
	t.Run("io_error", func(t *testing.T) {
		t.Parallel()
		s := &Store{Dir: t.TempDir()}
		p := filepath.Join(s.Dir, "sessions", "agent-a", "s1", "subagents", "a1.json")
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateSubagent("agent-a", "s1", "a1", func(r *Subagent) { r.Type = "Explore" }); err == nil {
			t.Error("UpdateSubagent succeeded when record path is a directory")
		}
	})
}

func TestDirs(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := StateDir(env(map[string]string{"XDG_STATE_HOME": "/st", "HOME": "/h"})); got != "/st/tmux-agent" {
		t.Errorf("StateDir = %q", got)
	}
	if got := StateDir(env(map[string]string{"XDG_STATE_HOME": "rel", "HOME": "/h"})); got != "/h/.local/state/tmux-agent" {
		t.Errorf("StateDir with a relative XDG_STATE_HOME = %q", got)
	}
	if got := RuntimeDir(env(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1"})); got != "/run/user/1/tmux-agent" {
		t.Errorf("RuntimeDir = %q", got)
	}
}

// A subagent's record lives next to its session's, merges like it, and is
// listed per session and per agent.
func TestSubagentRecords(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	const id = "11111111-2222-4333-8444-555555555555"
	if err := s.UpdateSubagent("agent-a", id, "a1", func(r *Subagent) { r.Type, r.Started = "Explore", 100 }); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSubagent("agent-a", id, "a1", func(r *Subagent) { r.Prompt, r.Tokens = "look", &Tokens{Input: 1, Output: 2} }); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSubagent("agent-a", id, "a0", func(r *Subagent) { r.Type = "general-purpose" }); err != nil {
		t.Fatal(err)
	}
	if err := s.Update("agent-a", id, func(r *Session) { r.State = "working" }); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(s.Dir, "sessions", "agent-a", id, "subagents", "a1.json")
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("record %s: %v (%v), want mode 0600", p, fi, err)
	}
	r, ok, err := s.LoadSubagent("agent-a", id, "a1")
	if err != nil || !ok || r.Session != id || r.Agent != "agent-a" || r.Type != "Explore" || r.Started != 100 || r.Prompt != "look" || r.Tokens.Total() != 3 {
		t.Errorf("a1 = %+v, %v (%v)", r, ok, err)
	}
	all, err := s.AllSubagents("agent-a")
	if err != nil || len(all) != 2 || all[0].ID != "a0" || all[1].ID != "a1" {
		t.Fatalf("AllSubagents = %+v (%v)", all, err)
	}
	if r := all[1]; r.Session != id || r.Type != "Explore" || r.Started != 100 || r.Tokens.Total() != 3 || r.Prompt != "" {
		t.Errorf("a1 of all = %+v, want its numbers and no prompt", r)
	}
	if _, _, err := s.LoadSubagent("agent-a", "../x", "a1"); err == nil {
		t.Error("a session id with a path in it was taken")
	}
}

// A state folder with glob metacharacters is read literally, not as a pattern.
func TestSubagentsDirWithGlobMetacharacters(t *testing.T) {
	root := t.TempDir()
	// A sibling folder that a glob pattern "state*" would match if unescaped.
	other := &Store{Dir: filepath.Join(root, "state-other")}
	if err := other.UpdateSubagent("agent-a", "s-other", "sub-1", func(r *Subagent) { r.Started = 10 }); err != nil {
		t.Fatal(err)
	}
	// "[bad" is invalid glob syntax (ErrBadPattern); "*" and "?" are wildcards.
	s := &Store{Dir: filepath.Join(root, "state[bad*?")}
	if err := s.UpdateSubagent("agent-a", "s2", "sub-1", func(r *Subagent) { r.Started = 200 }); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSubagent("agent-a", "s1", "sub-1", func(r *Subagent) { r.Started = 100 }); err != nil {
		t.Fatal(err)
	}

	all, err := s.AllSubagents("agent-a")
	if err != nil {
		t.Fatalf("AllSubagents: %v", err)
	}
	if len(all) != 2 || all[0].Session != "s1" || all[1].Session != "s2" {
		t.Fatalf("AllSubagents = %+v, want s1 then s2", all)
	}

	sess, ok, err := s.SubagentSession("agent-a", "sub-1")
	if err != nil || !ok || sess != "s1" {
		t.Fatalf("SubagentSession = (%q, %v, %v), want (s1, true, nil)", sess, ok, err)
	}
	if sess, ok, err := s.SubagentSession("agent-a", "missing"); err != nil || ok || sess != "" {
		t.Fatalf("SubagentSession missing = (%q, %v, %v), want empty", sess, ok, err)
	}
	if sess, ok, err := s.SubagentSession("no-agent", "sub-1"); err != nil || ok || sess != "" {
		t.Fatalf("SubagentSession missing agent = (%q, %v, %v), want empty", sess, ok, err)
	}

	// Valid glob syntax ("state*") must not match sibling "state-other".
	wild := &Store{Dir: filepath.Join(root, "state*")}
	if all, err := wild.AllSubagents("agent-a"); err != nil || len(all) != 0 {
		t.Fatalf("AllSubagents(state*) = %+v (%v), want empty", all, err)
	}
	if sess, ok, err := wild.SubagentSession("agent-a", "sub-1"); err != nil || ok || sess != "" {
		t.Fatalf("SubagentSession(state*) = (%q, %v, %v), want empty", sess, ok, err)
	}
}

// SubagentSession decodes no prompt or result: texts that would not decode
// as strings do not keep it from the earliest record.
func TestSubagentSessionSkipsTexts(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	for session, record := range map[string]string{
		"s1": `{"started":200,"prompt":"later","result":"later"}`,
		"s2": `{"started":100,"prompt":1,"result":2}`,
	} {
		dir := filepath.Join(s.Dir, "sessions", "agent-a", session, "subagents")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sub-1.json"), []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sess, ok, err := s.SubagentSession("agent-a", "sub-1")
	if err != nil || !ok || sess != "s2" {
		t.Fatalf("SubagentSession = (%q, %v, %v), want (s2, true, nil)", sess, ok, err)
	}
}

// One damaged subagent record is skipped and logged so the rest still load.
func TestAllSubagentsSkipsDamaged(t *testing.T) {
	var mu sync.Mutex
	var logged []string
	s := &Store{
		Dir: t.TempDir(),
		Log: func(format string, args ...any) {
			mu.Lock()
			logged = append(logged, fmt.Sprintf(format, args...))
			mu.Unlock()
		},
	}
	if err := s.UpdateSubagent("agent-a", "s1", "good", func(r *Subagent) { r.Type = "Explore" }); err != nil {
		t.Fatal(err)
	}
	badSyntax := filepath.Join(s.Dir, "sessions", "agent-a", "s1", "subagents", "bad-syntax.json")
	if err := os.WriteFile(badSyntax, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	badType := filepath.Join(s.Dir, "sessions", "agent-a", "s1", "subagents", "bad-type.json")
	if err := os.WriteFile(badType, []byte(`{"started":"wrong"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	all, err := s.AllSubagents("agent-a")
	if err != nil {
		t.Fatalf("AllSubagents: %v", err)
	}
	if len(all) != 1 || all[0].ID != "good" {
		t.Fatalf("AllSubagents = %+v, want only good", all)
	}
	if len(logged) != 2 {
		t.Fatalf("logged = %q, want 2 warnings", logged)
	}
	joined := strings.Join(logged, "\n")
	for _, want := range []string{badSyntax, badType} {
		if !strings.Contains(joined, want) {
			t.Errorf("log %q does not mention %s", joined, want)
		}
	}
}

// A process killed in the middle of a write leaves its temp file. An old one
// goes, in every folder of the store; a write in progress and the records,
// however old, stay.
func TestRemoveStaleTemps(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: t.TempDir()}
	old := time.Now().Add(-2 * staleTemp)
	write := func(rel string, mtime time.Time) string {
		t.Helper()
		p := filepath.Join(s.Dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := []string{
		write("sessions/agent-a/.tmp-1", old),
		write("sessions/agent-a/id/.tmp-2", old),
		write("sessions/agent-a/id/subagents/.tmp-3", old),
		write("tasks/source-a/.tmp-4", old),
	}
	kept := []string{
		write("sessions/agent-a/.tmp-5", time.Now()),
		write("sessions/agent-a/id.json", old),
		write("sessions/agent-a/id/usage.json", old),
	}
	if err := s.RemoveStaleTemps(); err != nil {
		t.Fatal(err)
	}
	for _, p := range stale {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there (%v)", p, err)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestRemoveStaleTempsWithoutFolder(t *testing.T) {
	t.Parallel()
	s := &Store{Dir: filepath.Join(t.TempDir(), "none")}
	if err := s.RemoveStaleTemps(); err != nil {
		t.Error(err)
	}
}
