package cli_test

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/selftest"
)

// followWait is how long a followed line may take to come.
const followWait = 5 * time.Second

// follower is a run of `tmux-agent log --follow` and the lines it prints.
type follower struct {
	cmd   *exec.Cmd
	lines chan string
	done  chan error
}

func startFollow(t *testing.T, s *tmuxtest.Server, pane string, args ...string) *follower {
	t.Helper()
	cmd := s.Command(t, pane, "tmux-agent", append([]string{"log", "--follow"}, args...)...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	f := &follower{cmd: cmd, lines: make(chan string, 64), done: make(chan error, 1)}
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			f.lines <- sc.Text()
		}
		close(f.lines)
		f.done <- cmd.Wait()
	}()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return f
}

// next is the next line the follower prints.
func (f *follower) next(t *testing.T) string {
	t.Helper()
	select {
	case l, ok := <-f.lines:
		if !ok {
			t.Fatal("log --follow ended")
		}
		return l
	case <-time.After(followWait):
		t.Fatal("log --follow printed no line")
	}
	return ""
}

// want checks that the next line holds each of parts.
func (f *follower) want(t *testing.T, parts ...string) {
	t.Helper()
	l := f.next(t)
	for _, p := range parts {
		if !strings.Contains(l, p) {
			t.Fatalf("log --follow printed %s\nwant it to hold %s", l, p)
		}
	}
}

// stop sends sig and checks that the follower exits 0.
func (f *follower) stop(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if err := f.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	for range f.lines {
	}
	select {
	case err := <-f.done:
		if err != nil {
			t.Fatalf("log --follow after %v: %v, want exit 0", sig, err)
		}
	case <-time.After(followWait):
		t.Fatalf("log --follow did not end after %v", sig)
	}
}

func appendEvents(t *testing.T, dir string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

// log --follow --json, started before events.jsonl exists, prints each
// line as it is written, across a move to events.jsonl.old, each once;
// a label's report writes a line when the label changes, and none when
// it stays as it is. SIGINT ends it with exit 0.
//
// Serial: report's tmux calls end at their time limit, which a machine
// loaded by the parallel tests misses.
func TestLogFollow(t *testing.T) {
	sb := tmuxtest.NewSandbox(t)
	selftest.Install(t, sb)
	s := tmuxtest.StartIn(t, sb, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "=proj-a:0", "#{pane_id}")
	window := s.Display(t, pane, "#{window_name}")
	dir := filepath.Join(sb.StateHome, "tmux-agent")
	report := func(args ...string) {
		t.Helper()
		cmd := s.Command(t, pane, "tmux-agent", append([]string{"report"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("report %q: %v: %s", args, err, out)
		}
	}

	// The line in .old shows the follower has read the log, and follows it.
	writeLines(t, filepath.Join(dir, "events.jsonl.old"),
		`{"v":1,"at":"2026-01-05T09:00:00Z","event":"flag","pane":"%9","window":"win-old","to":"done"}`)
	if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("events.jsonl before the follow: %v, want none", err)
	}
	f := startFollow(t, s, pane, "--json")
	f.want(t, `"window":"win-old"`)

	report("--source", "tool-a", "--text", "review 1", "--token", "item=42")
	f.want(t, `"event":"label"`, `"source":"tool-a"`, `"to":"review 1"`, `"tokens":{"item":"42"}`, `"window":"`+window+`"`)
	report("--source", "tool-a", "--text", "review 1", "--token", "item=42", "--ttl", "1h")
	report("--source", "tool-b", "--text", "x")
	f.want(t, `"source":"tool-b"`) // none for tool-a's report that changed only the time
	report("--source", "tool-a", "--clear")
	f.want(t, `"event":"label"`, `"source":"tool-a"`, `"from":"review 1"`)

	if err := os.Rename(filepath.Join(dir, "events.jsonl"), filepath.Join(dir, "events.jsonl.old")); err != nil {
		t.Fatal(err)
	}
	report("--source", "tool-a", "--text", "review 2")
	f.want(t, `"to":"review 2"`)
	report("--source", "tool-a", "--text", "review 3")
	f.want(t, `"to":"review 3"`)
	f.stop(t, syscall.SIGINT)
}

// log --follow with --tail 0 prints no line written before it, and
// --window and --session apply to the lines it follows, a line that names
// only its pane taking the pane's window and session from the lines
// before, as log does. SIGTERM ends it with exit 0.
func TestLogFollowFilters(t *testing.T) {
	t.Parallel()
	sb := tmuxtest.NewSandbox(t)
	selftest.Install(t, sb)
	s := tmuxtest.StartIn(t, sb, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "=proj-a:0", "#{pane_id}")
	dir := filepath.Join(sb.StateHome, "tmux-agent")
	writeLines(t, filepath.Join(dir, "events.jsonl"),
		`{"v":1,"at":"2026-01-05T09:00:00Z","event":"session.start","pane":"%9","window":"win-a","agent":"claude","session":"sess-x","reason":"history"}`)

	f := startFollow(t, s, pane, "--json", "--tail", "0", "--window", "win-a", "--session", "sess-x")
	// Lines written until it prints one: a line before its first read is
	// history, which --tail 0 leaves out.
	ready := make(chan string)
	go func() {
		l, ok := <-f.lines
		if ok {
			ready <- l
		}
		close(ready)
	}()
	var first string
	for i := 0; first == ""; i++ {
		if i == int(followWait/(50*time.Millisecond)) {
			t.Fatal("log --follow printed no line")
		}
		appendEvents(t, dir, fmt.Sprintf(`{"v":1,"at":"2026-01-05T10:00:00Z","event":"flag","pane":"%%9","window":"win-a","agent":"claude","session":"sess-x","reason":"ready-%d"}`, i))
		select {
		case first = <-ready:
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !strings.Contains(first, "ready-") {
		t.Fatalf("log --follow --tail 0 printed %s first, want a line written after it started", first)
	}

	appendEvents(t, dir,
		`{"v":1,"at":"2026-01-05T10:01:00Z","event":"flag","pane":"%8","window":"win-b","session":"sess-x","reason":"other-window"}`,
		`{"v":1,"at":"2026-01-05T10:01:00Z","event":"flag","pane":"%7","window":"win-a","session":"sess-y","reason":"other-session"}`,
		`{"v":1,"at":"2026-01-05T10:02:00Z","event":"move","pane":"%9","agent":"claude","reason":"filled"}`)
	l := f.next(t)
	for strings.Contains(l, "ready-") {
		l = f.next(t)
	}
	if !strings.Contains(l, `"reason":"filled"`) {
		t.Fatalf("log --follow printed %s\nwant the line of pane %%9 alone", l)
	}
	f.stop(t, syscall.SIGTERM)
}

func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The catch-up of a tool: lines written after the time it noted come
// from log --follow --since TIME, those in the log when the follow
// starts as those written later, and none from before.
func TestLogFollowSinceTime(t *testing.T) {
	t.Parallel()
	sb := tmuxtest.NewSandbox(t)
	selftest.Install(t, sb)
	s := tmuxtest.StartIn(t, sb, tmuxtest.Options{Session: "proj-a"})
	pane := s.Display(t, "=proj-a:0", "#{pane_id}")
	dir := filepath.Join(sb.StateHome, "tmux-agent")
	writeLines(t, filepath.Join(dir, "events.jsonl"),
		`{"v":1,"at":"2026-01-05T10:00:00.000000100Z","event":"flag","pane":"%9","reason":"before"}`,
		`{"v":1,"at":"2026-01-05T10:00:00.000000300Z","event":"flag","pane":"%9","reason":"after-in-log"}`)

	f := startFollow(t, s, pane, "--json", "--since", "2026-01-05T10:00:00.000000200Z")
	f.want(t, `"reason":"after-in-log"`)
	appendEvents(t, dir, `{"v":1,"at":"2026-01-05T10:00:01Z","event":"flag","pane":"%9","reason":"later"}`)
	f.want(t, `"reason":"later"`)
	f.stop(t, syscall.SIGTERM)
}
