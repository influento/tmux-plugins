package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

const tokensSession = "aaaaaaaa-1111-4222-8333-444444444444"

// tokensApp is an app whose HOME holds one Claude Code transcript in
// /work/proj-a, with two model calls, and whose store is empty.
func tokensApp(t *testing.T) (*app, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	home, state := t.TempDir(), t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", "-work-proj-a")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"user","cwd":"/work/proj-a","message":{"content":"fix the build"}}`,
		`{"type":"assistant","timestamp":"2026-01-05T10:00:00Z","effort":"high","perTurnEffort":"high","message":{"id":"m1","model":"model-a","usage":{"input_tokens":3,"cache_creation_input_tokens":1000,"cache_read_input_tokens":20000,"output_tokens":400}}}`,
		`{"type":"assistant","timestamp":"2026-01-05T10:01:00Z","effort":"high","perTurnEffort":"high","message":{"id":"m2","model":"model-a","usage":{"input_tokens":2,"cache_creation_input_tokens":0,"cache_read_input_tokens":21000,"output_tokens":100}}}`,
	}
	if err := os.WriteFile(filepath.Join(dir, tokensSession+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HOME": home, "XDG_STATE_HOME": state, "XDG_RUNTIME_DIR": t.TempDir()}
	var stdout, stderr bytes.Buffer
	return newApp("test", &stdout, &stderr, func(k string) string { return env[k] }), &stdout, &stderr
}

var tokensNow = time.Date(2026, 1, 6, 12, 0, 0, 0, time.UTC)

func TestTokens(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	if code := a.tokenReport([]string{"--by", "path", "--since", "7d"}, tokensNow); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := "path          model          fresh in  cache read     hit    output  subagents   runs\n" +
		"/work/proj-a  model-a high       1.0k       41.0k   97.6%       500          –      –\n" +
		"total         model-a high       1.0k       41.0k   97.6%       500          –      –\n"
	if stdout.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestTokensPath(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{"/work/proj-a": "500", "/work/proj-b": "0"} {
		a, stdout, stderr := tokensApp(t)
		if code := a.tokenReport([]string{"--by", "model", "--since", "all", "--path", path}, tokensNow); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if f := strings.Fields(lines[len(lines)-1]); f[4] != want {
			t.Errorf("--path %s: total line %q, want output %s", path, lines[len(lines)-1], want)
		}
	}
}

func TestTokensJSON(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	if code := a.tokenReport([]string{"--by", "session", "--since", "all", "--json"}, tokensNow); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var r struct {
		Rows []struct {
			Key, Session string
			Output       int64
		}
	}
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Rows) != 1 || r.Rows[0].Session != tokensSession || r.Rows[0].Output != 500 || r.Rows[0].Key != "aaaaaaaa proj-a · fix the build" {
		t.Errorf("rows = %+v", r.Rows)
	}
}

// --model and --effort keep what they name.
func TestTokensModelAndEffort(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--model", "model-a"}, "500"},
		{[]string{"--model", "model-b"}, "0"},
		{[]string{"--effort", "high"}, "500"},
		{[]string{"--effort", "?"}, "0"},
	} {
		a, stdout, stderr := tokensApp(t)
		if code := a.tokenReport(append([]string{"--by", "model", "--since", "all"}, c.args...), tokensNow); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if f := strings.Fields(lines[len(lines)-1]); f[4] != c.want {
			t.Errorf("%q: total line %q, want output %s", c.args, lines[len(lines)-1], c.want)
		}
	}
}

func TestTokensScanPrintsNothing(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	if code := a.tokenReport([]string{"scan"}, tokensNow); code != 0 || stdout.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	u, ok, err := a.env.Store.LoadUsage("claude", tokensSession)
	if err != nil || !ok || u.Hours["2026-01-05T10"]["model-a"]["high"].Output != 500 {
		t.Errorf("tally = %+v, %v, %v", u, ok, err)
	}
}

// The scan removes what a write cut short left in the store.
func TestTokensScanRemovesStaleTemps(t *testing.T) {
	t.Parallel()
	a, _, stderr := tokensApp(t)
	stale := filepath.Join(a.env.Store.Dir, "sessions", "claude", ".tmp-1")
	if err := os.MkdirAll(filepath.Dir(stale), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if code := a.tokenReport([]string{"scan"}, tokensNow); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("%s is still there (%v)", stale, err)
	}
}

// One pass reads at a time: a background scan leaves the work to the pass
// that runs, a report waits for it.
func TestTokensOnePassAtATime(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	unlock, err := lockfile.Lock(t.Context(), filepath.Join(store.RuntimeDir(a.getenv), "tokens.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if code := a.tokenReport([]string{"scan"}, tokensNow); code != 0 {
		t.Fatalf("scan: exit %d: %s", code, stderr)
	}
	if _, ok, _ := a.env.Store.LoadUsage("claude", tokensSession); ok {
		t.Fatal("scan read while another pass ran")
	}
	done := make(chan int)
	go func() { done <- a.tokenReport([]string{"--by", "agent"}, tokensNow) }()
	select {
	case <-done:
		t.Fatal("report ran while another pass ran")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	if code := <-done; code != 0 || !strings.Contains(stdout.String(), "500") {
		t.Errorf("report: exit %d, %q, %q", code, stdout, stderr)
	}
}

func TestTokensRefusesBadArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"--by", "project"}, {"--since", "soon"}, {"--sort", "price"}, {"extra"}, {"--top", "-1"}} {
		a, _, _ := tokensApp(t)
		if code := a.tokenReport(args, tokensNow); code == 0 {
			t.Errorf("tokens %v: exit 0", args)
		}
	}
}

func TestTokensSubreportsSharedFlags(t *testing.T) {
	t.Parallel()
	bad := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"spenders", "--since", "soon"}, "tmux-agent tokens spenders:"},
		{[]string{"spenders", "--top", "-1"}, "usage:"},
		{[]string{"spenders", "extra"}, "usage:"},
		{[]string{"idle", "--by", "model"}, "usage:"},
		{[]string{"idle", "--path", "/work/proj-a"}, "usage:"},
		{[]string{"idle", "--since", "soon"}, "tmux-agent tokens idle:"},
		{[]string{"moves", "--path", "/work/proj-a"}, "usage:"},
		{[]string{"moves", "--since", "soon"}, "tmux-agent tokens moves:"},
		{[]string{"moves", "--top", "-1"}, "usage:"},
	}
	for _, tc := range bad {
		a, _, stderr := tokensApp(t)
		if code := a.tokenReport(tc.args, tokensNow); code != exitUsage {
			t.Errorf("tokens %v: exit %d, want %d", tc.args, code, exitUsage)
		}
		if !strings.Contains(stderr.String(), tc.wantErr) {
			t.Errorf("tokens %v: stderr %q, want %q", tc.args, stderr, tc.wantErr)
		}
	}
	for _, args := range [][]string{{"spenders", "--since", "all"}, {"idle", "--since", "all"}, {"moves", "--since", "all"}} {
		a, stdout, stderr := tokensApp(t)
		if code := a.tokenReport(args, tokensNow); code != 0 || stdout.Len() == 0 {
			t.Errorf("tokens %v: exit %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}

// Marks come back in order of time, whatever the order they were made in;
// text with a control character is no mark.
func TestTokensMark(t *testing.T) {
	t.Parallel()
	a, stdout, stderr := tokensApp(t)
	run := func(want int, args ...string) string {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if code := a.tokenReport(append([]string{"mark"}, args...), tokensNow); code != want {
			t.Fatalf("tokens mark %q: exit %d, want %d: %s", args, code, want, stderr)
		}
		return stdout.String()
	}
	run(0, "reviews on model-b")
	run(0, "auto-handoff on", "--at", "2026-01-05 09:30")
	for _, text := range []string{"two\nlines", "a\x1b[31mcolour", "", " "} {
		run(2, text)
	}
	run(2, "a", "b")
	run(2, "a", "--at", "soon")
	run(2, "--at", "2026-01-05")
	at := func(ts time.Time) string { return ts.In(time.Local).Format("2006-01-02 15:04") }
	early := time.Date(2026, 1, 5, 9, 30, 0, 0, time.Local)
	if got, want := run(0), at(early)+"  auto-handoff on\n"+at(tokensNow)+"  reviews on model-b\n"; got != want {
		t.Errorf("marks:\n%s\nwant:\n%s", got, want)
	}
	var out struct {
		Marks []struct {
			At   time.Time
			Text string
		}
	}
	if err := json.Unmarshal([]byte(run(0, "--json")), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Marks) != 2 || out.Marks[0].Text != "auto-handoff on" || !out.Marks[0].At.Equal(early) || !out.Marks[1].At.Equal(tokensNow) {
		t.Errorf("marks = %+v", out.Marks)
	}
	fi, err := os.Stat(filepath.Join(a.env.Store.Dir, "marks.jsonl"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("marks.jsonl: %v, %v; want mode 0600", fi, err)
	}
}
