package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The sessions to resume: Claude Code's in proj-a and proj-b, agy's in
// proj-a.
const (
	resumeClaudeA = "c1c1c1c1-1111-4222-8333-444444444444"
	resumeClaudeB = "c2c2c2c2-1111-4222-8333-444444444444"
	resumeAgyA    = "a1a1a1a1-1111-4222-8333-444444444444"
)

// pastSession is a session's fixture; a zero field keeps its default.
type pastSession struct {
	agent, id, dir string
	ago            time.Duration // since its last prompt; its answer is a minute later
	window, role   string
	entry          string // Claude Code's entrypoint
	prompts        []string
	noRecord       bool
}

// repo makes a git repository in the sandbox's home.
func (e *env) repo(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(e.Home, name)
	if out, err := exec.CommandContext(t.Context(), "git", "init", "-q", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return dir
}

// past writes the session's transcript, as the agent does, and its record.
func (e *env) past(t *testing.T, p pastSession) {
	t.Helper()
	last := time.Now().Add(-p.ago).UTC()
	stamp := func(at time.Time) string { return at.Format("2006-01-02T15:04:05.000Z") }
	var rows []map[string]any
	var path string
	switch p.agent {
	case "claude":
		entry := p.entry
		if entry == "" {
			entry = "cli"
		}
		row := func(kind string, at time.Time, message map[string]any) {
			rows = append(rows, map[string]any{
				"type": kind, "cwd": p.dir, "gitBranch": "topic", "entrypoint": entry, "sessionId": p.id,
				"timestamp": stamp(at), "message": message, "effort": "high",
			})
		}
		if p.role != "" {
			rows = append(rows, map[string]any{"type": "agent-setting", "agentSetting": p.role, "sessionId": p.id})
		}
		for i, text := range p.prompts {
			at := last.Add(time.Duration(i-len(p.prompts)+1) * time.Hour)
			row("user", at, map[string]any{"role": "user", "content": text})
			row("assistant", at.Add(time.Minute), map[string]any{
				"id": fmt.Sprintf("msg_%d", i), "role": "assistant", "model": "claude-opus-5-5", "stop_reason": "end_turn",
				"content": []any{map[string]any{"type": "text", "text": "answer to " + text}},
				"usage":   map[string]any{"input_tokens": 100_000, "output_tokens": 10},
			})
		}
		if p.window != "" {
			rows = append(rows, map[string]any{"type": "agent-name", "agentName": p.window, "sessionId": p.id})
		}
		path = filepath.Join(e.Home, ".claude", "projects", strings.ReplaceAll(p.dir, "/", "-"), p.id+".jsonl")
	case "agy":
		for i, text := range p.prompts {
			at := last.Add(time.Duration(i-len(p.prompts)+1) * time.Hour)
			rows = append(rows, map[string]any{
				"step_index": 2 * i, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
				"created_at": stamp(at), "content": "<USER_REQUEST>\n" + text + "\n</USER_REQUEST>",
			}, map[string]any{
				"step_index": 2*i + 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
				"created_at": stamp(at.Add(time.Minute)), "content": "answer to " + text,
				"model": "gemini-4-neon-medium", "input_tokens": 100_000,
			})
		}
		path = filepath.Join(e.Home, ".gemini", "antigravity-cli", "brain", p.id, ".system_generated", "logs", "transcript.jsonl")
	}
	var b strings.Builder
	for _, r := range rows {
		j, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(j)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if p.noRecord {
		return
	}
	st := &store.Store{Dir: filepath.Join(e.StateHome, "tmux-agent")}
	if err := st.Update(p.agent, p.id, func(s *store.Session) {
		s.Transcript = path
		s.Cwd = p.dir
		s.Title = p.window
	}); err != nil {
		t.Fatal(err)
	}
}

// threePast are a session of each agent in proj-a, and one in proj-b.
func (e *env) threePast(t *testing.T) (a, b string) {
	t.Helper()
	a, b = e.repo(t, "proj-a"), e.repo(t, "proj-b")
	e.past(t, pastSession{agent: "claude", id: resumeClaudeA, dir: a, ago: 3 * time.Hour, window: "w-one", prompts: []string{"fix the kettle", "and the lid"}})
	e.past(t, pastSession{agent: "agy", id: resumeAgyA, dir: a, ago: 2 * time.Hour, window: "w-two", prompts: []string{"paint the fence"}})
	e.past(t, pastSession{agent: "claude", id: resumeClaudeB, dir: b, ago: time.Hour, window: "w-three", prompts: []string{"count the spoons"}})
	return a, b
}

// resumeRow is a session in `resume --json`.
type resumeRow struct {
	Agent, Session, Window, Repo, Branch, Dir, Model string
	Context                                          int
	First                                            string `json:"first_prompt"`
	Last                                             string `json:"last_prompt"`
	Answer                                           string `json:"last_answer"`
	At                                               time.Time
}

func (e *env) resumeJSON(t *testing.T) []resumeRow {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, "resume", "--json")
	if code != 0 {
		t.Fatalf("resume --json: exit %d, %s", code, stderr)
	}
	var got struct {
		Version  int
		Sessions []resumeRow
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	if got.Version != 1 {
		t.Errorf("resume --json: version %d; want 1: %q", got.Version, out)
	}
	if got.Sessions == nil {
		t.Errorf("resume --json: no sessions list: %q", out)
	}
	return got.Sessions
}

// resume --json gives every agent's sessions of the last 7 days, the
// newest first, with all that the popup shows of them.
func TestResumeJSON(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b := e.threePast(t)
	rows := e.resumeJSON(t)
	for i := range rows {
		if age := time.Since(rows[i].At); age > 3*time.Hour || age < 50*time.Minute {
			t.Errorf("%s: at is %v ago", rows[i].Session, age)
		}
		if rows[i].Context <= 0 || rows[i].Context > 100 {
			t.Errorf("%s: context %d%%", rows[i].Session, rows[i].Context)
		}
		rows[i].At, rows[i].Context = time.Time{}, 0
	}
	want := []resumeRow{
		{
			Agent: "claude", Session: resumeClaudeB, Window: "w-three", Repo: "proj-b", Branch: "topic", Dir: b, Model: "opus 5.5 high",
			First: "count the spoons", Last: "count the spoons", Answer: "answer to count the spoons",
		},
		{
			Agent: "agy", Session: resumeAgyA, Window: "w-two", Repo: "proj-a", Branch: "main", Dir: a, Model: "neon 4 medium",
			First: "paint the fence", Last: "paint the fence", Answer: "answer to paint the fence",
		},
		{
			Agent: "claude", Session: resumeClaudeA, Window: "w-one", Repo: "proj-a", Branch: "topic", Dir: a, Model: "opus 5.5 high",
			First: "fix the kettle", Last: "and the lid", Answer: "answer to and the lid",
		},
	}
	if !slices.Equal(rows, want) {
		t.Errorf("resume --json =\n%+v\nwant\n%+v", rows, want)
	}
}

// An agent whose transcripts cannot be listed costs only its own sessions:
// resume --json gives the other agents', and says why on stderr.
func TestResumeJSONOneAgentFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.threePast(t)
	cmd := e.Command(t, e.pane, "tmux-agent", "resume", "--json")
	// A folder whose name is no pattern: Claude Code's transcripts cannot be
	// listed.
	cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+filepath.Join(e.Home, "bad["))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("resume --json: %v, %s", err, stderr.String())
	}
	var got struct {
		Version  int
		Sessions []resumeRow
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	if got.Version != 1 {
		t.Errorf("resume --json: version %d; want 1: %q", got.Version, out)
	}
	rows := got.Sessions
	if len(rows) != 1 || rows[0].Agent != "agy" || rows[0].Session != resumeAgyA {
		t.Errorf("resume --json = %+v, want agy's session %s alone", rows, resumeAgyA)
	}
	if !strings.Contains(stderr.String(), "claude: ") {
		t.Errorf("stderr is %q, want why claude's sessions are not listed", stderr.String())
	}
}

// The list keeps what it read of the transcripts for the next one, which
// says the same, but for a transcript written since; a damaged file of the
// reads costs only the reads.
func TestResumeKeepsReads(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, _ := e.threePast(t)
	first := e.resumeJSON(t)
	kept := filepath.Join(e.RuntimeDir, "tmux-agent", "resume.gob")
	if fi, err := os.Stat(kept); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the kept reads: %v (%v), want mode 0600", fi, err)
	}
	if again := e.resumeJSON(t); !slices.Equal(again, first) {
		t.Errorf("the second list =\n%+v\nwant the first's\n%+v", again, first)
	}
	e.past(t, pastSession{agent: "agy", id: resumeAgyA, dir: a, ago: time.Minute, window: "w-two", prompts: []string{"paint the fence", "and the gate"}})
	rows := e.resumeJSON(t)
	if len(rows) != 3 || rows[0].Session != resumeAgyA || rows[0].Last != "and the gate" || !slices.Equal(rows[1:], []resumeRow{first[0], first[2]}) {
		t.Errorf("the list after a prompt =\n%+v", rows)
	}
	if err := os.WriteFile(kept, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again := e.resumeJSON(t); !slices.Equal(again, rows) {
		t.Errorf("the list with damaged reads =\n%+v\nwant\n%+v", again, rows)
	}
}

// resume leaves out what cannot go on, and what nobody goes on with.
func TestResumeLeavesOut(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.repo(t, "proj-a")
	id := func(n int) string { return fmt.Sprintf("d%07d-1111-4222-8333-444444444444", n) }
	prompt := []string{"fix the kettle"}
	e.past(t, pastSession{agent: "claude", id: id(0), dir: a, prompts: prompt})
	e.past(t, pastSession{agent: "claude", id: id(1), dir: a, prompts: prompt, entry: "sdk-cli", noRecord: true}) // claude -p
	e.past(t, pastSession{agent: "claude", id: id(2), dir: a, prompts: prompt, ago: 8 * 24 * time.Hour})          // its file was written today
	e.past(t, pastSession{agent: "claude", id: id(3), dir: filepath.Join(e.Home, "gone"), prompts: prompt})
	e.past(t, pastSession{agent: "claude", id: id(4), dir: a, prompts: prompt, role: "wb-reviewer"})
	e.past(t, pastSession{agent: "claude", id: id(5), dir: a})
	e.past(t, pastSession{agent: "agy", id: id(6), dir: a})
	st := &store.Store{Dir: filepath.Join(e.StateHome, "tmux-agent")}
	// Its transcript is gone.
	if err := st.Update("claude", id(7), func(s *store.Session) {
		s.Transcript = filepath.Join(e.Home, "gone.jsonl")
		s.Cwd = a
		s.Title = "w-gone"
	}); err != nil {
		t.Fatal(err)
	}
	// One that runs in a pane now.
	e.past(t, pastSession{agent: "claude", id: sessionA, dir: a, prompts: prompt})
	e.stubEnv(t, "STUB_MODE", "wait", "STUB_HOOK", e.hooks(t, "run.jsonl", hookEvent("SessionStart", sessionA, "source", "resume", "cwd", a)))
	if _, stderr, code := e.start(t, "--name", "w-run", "--cwd", a, "--", "claude", "--resume", sessionA); code != 0 {
		t.Fatalf("start: exit %d: %s", code, stderr)
	}
	var got []string
	for _, r := range e.resumeJSON(t) {
		got = append(got, r.Session)
	}
	if !slices.Equal(got, []string{id(0)}) {
		t.Errorf("resume --json lists %q; want %q alone", got, id(0))
	}
}

// The hook of a one-shot run says so in its record, which keeps the run
// out: agy's transcript does not tell it.
func TestResumeLeavesOutAgyOneShot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.repo(t, "proj-a")
	e.past(t, pastSession{agent: "agy", id: resumeAgyA, dir: a, prompts: []string{"paint the fence"}})
	if rows := e.resumeJSON(t); len(rows) != 1 {
		t.Fatalf("resume --json lists %d sessions; want the one", len(rows))
	}
	// The window's shell is the launcher that the hook runs under.
	script := filepath.Join(e.dir, "shot")
	payload := `{"hookEventName":"SessionStart","conversationId":"` + resumeAgyA + `","cwd":"` + a + `"}`
	if err := os.WriteFile(script, []byte(`export TMUX_AGENT_RUN=$$
tmux set-option -p -t "$TMUX_PANE" @agent_run $$ \; set-option -p -t "$TMUX_PANE" @agent_oneshot 1
tmux-agent hook agy <<< `+shellQuote(payload)+`
echo over
sleep 100`), 0o600); err != nil {
		t.Fatal(err)
	}
	pane := e.MustTmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "exec bash "+shellQuote(script))
	e.WaitForContent(t, pane, "over")
	if rows := e.resumeJSON(t); len(rows) != 0 {
		t.Errorf("resume --json lists %+v; want no one-shot run", rows)
	}
}

// resumeScreen runs resume in a window of its own for a pane in dir, and
// returns that window's pane.
func (e *env) resumeScreen(t *testing.T, dir string) string {
	t.Helper()
	from := e.MustTmux(t, "new-window", "-d", "-n", "from", "-c", dir, "-P", "-F", "#{pane_id}")
	pane := e.MustTmux(t, "new-window", "-d", "-n", "popup", "-P", "-F", "#{pane_id}")
	e.MustTmux(t, "resize-window", "-t", "popup", "-x", "160", "-y", "40")
	e.WaitForContent(t, pane, "$")
	e.MustTmux(t, "send-keys", "-t", pane, "tmux-agent resume --pane "+from, "Enter")
	e.WaitForContent(t, pane, "7 days")
	return pane
}

// wantScreen waits until the pane shows each of with, and none of without.
func (e *env) wantScreen(t *testing.T, pane string, with, without []string) {
	t.Helper()
	tmuxtest.WaitFor(t, 5*time.Second, fmt.Sprintf("%q without %q", with, without), func() bool {
		scr := e.MustTmux(t, "capture-pane", "-p", "-t", pane)
		in := func(s string) bool { return strings.Contains(scr, s) }
		return !slices.ContainsFunc(with, func(s string) bool { return !in(s) }) && !slices.ContainsFunc(without, in)
	})
}

// The popup opens on the sessions of its pane's repository; Tab shows
// every repository's, and a click on the other scope goes back.
func TestResumeScope(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, _ := e.threePast(t)
	pane := e.resumeScreen(t, a)
	e.wantScreen(t, pane, []string{"[this repo]", "2 sessions", "w-one", "w-two"}, []string{"w-three"})
	e.MustTmux(t, "send-keys", "-t", pane, "Tab")
	e.wantScreen(t, pane, []string{"[all repos]", "3 sessions", "w-one", "w-two", "w-three", "proj-b"}, nil)
	head, _, _ := strings.Cut(e.MustTmux(t, "capture-pane", "-p", "-t", pane), "\n")
	col := len([]rune(head[:strings.Index(head, "this repo")])) + 1
	e.MustTmux(t, "send-keys", "-t", pane, "-l", fmt.Sprintf("\x1b[<0;%d;1M\x1b[<0;%d;1m", col, col))
	e.wantScreen(t, pane, []string{"[this repo]", "2 sessions"}, []string{"w-three"})
}

// What the user types keeps the sessions that have each word in a prompt,
// the window, the branch or the repository.
func TestResumeSearch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, _ := e.threePast(t)
	pane := e.resumeScreen(t, a)
	e.MustTmux(t, "send-keys", "-t", pane, "Tab")
	for _, c := range []struct {
		query, count  string
		with, without []string
	}{
		{"KETTLE", "1 of 3", []string{"w-one"}, []string{"w-two", "w-three"}}, // the first prompt
		{"lid", "1 of 3", []string{"w-one"}, []string{"w-two", "w-three"}},    // the last one
		{"two", "1 of 3", []string{"w-two"}, []string{"w-one", "w-three"}},    // the window
		{"topic", "2 of 3", []string{"w-one", "w-three"}, []string{"w-two"}},  // the branch
		{"proj-a", "2 of 3", []string{"w-one", "w-two"}, []string{"w-three"}}, // the repository
		{"proj-a fence", "1 of 3", []string{"w-two"}, []string{"w-one"}},      // both words
		{"kettlé", "0 of 3", []string{"no session matches"}, []string{"w-one"}},
	} {
		e.MustTmux(t, "send-keys", "-t", pane, "C-u")
		e.wantScreen(t, pane, []string{"3 sessions"}, nil)
		e.MustTmux(t, "send-keys", "-t", pane, "-l", c.query)
		e.wantScreen(t, pane, append(c.with, c.count), c.without)
	}
	e.MustTmux(t, "send-keys", "-t", pane, "BSpace") // the é, two bytes
	e.wantScreen(t, pane, []string{"/ kettl", "1 of 3", "w-one"}, nil)
}

// stand puts the test's pane in dir, with stubs for both agents.
func (e *env) stand(t *testing.T, dir string) {
	t.Helper()
	e.Stub(t, "agy", stub)
	e.stubEnv(t, "STUB_MODE", "wait")
	e.typeLine(t, "cd "+shellQuote(dir))
	tmuxtest.WaitFor(t, 5*time.Second, "the pane in "+dir, func() bool {
		return e.Display(t, e.pane, "#{pane_current_path}") == dir
	})
}

// popup opens the popup on a client that shows the test's pane, and
// returns the client once the popup shows.
func (e *env) popup(t *testing.T) *tmuxtest.AttachedClient {
	t.Helper()
	c := e.Attach(t, "proj-a", 160, 45)
	e.MustTmux(t, "run-shell", "-b", "tmux-agent resume --popup '"+e.MustTmux(t, "list-clients", "-F", "#{client_name}")+"'")
	tmuxtest.WaitFor(t, 10*time.Second, "the popup", func() bool { return strings.Contains(c.Output(), "ctrl-o") })
	return c
}

// Enter opens a new window in front, in the session's folder, where the
// launcher resumes it under its old name: an agent's window as any other,
// which the panel has.
func TestResumeEnter(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ agent, keys, session, window string }{
		{"agy", "\r", resumeAgyA, "w-two"}, // the newest is under the cursor
		{"claude", "\x1b[B\r", resumeClaudeA, "w-one"},
	} {
		t.Run(c.agent, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			a, _ := e.threePast(t)
			e.stand(t, a)
			client := e.popup(t)
			client.Type(t, c.keys)
			if args := e.args(t, "agent"); !slices.Equal(args, []string{"--resume", c.session}) &&
				!slices.Equal(args, []string{"--resume", c.session, "--name", c.window}) {
				t.Errorf("%s ran with %q", c.agent, args)
			}
			if got, want := e.Display(t, "proj-a:", "#{window_name} #{pane_current_path}"), c.window+" "+a; got != want {
				t.Errorf("the window in front is %q; want %q", got, want)
			}
			if tree := strings.Join(e.treeLines(t), "\n"); !strings.Contains(tree, c.window) {
				t.Errorf("the panel has no %s:\n%s", c.window, tree)
			}
			// An open popup would take the client's keys.
			tmuxtest.WaitFor(t, 5*time.Second, "a key to reach the window", func() bool {
				client.Type(t, "z")
				return strings.Contains(e.MustTmux(t, "capture-pane", "-p", "-t", "proj-a:"), "z")
			})
		})
	}
}

// ctrl-o resumes the session in the pane itself, in the session's folder.
func TestResumeHere(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b := e.threePast(t)
	e.stand(t, b)
	c := e.popup(t)
	c.Type(t, "\t\x1b[B\x0f") // all repos, agy's session
	if args := e.args(t, "agent"); !slices.Equal(args, []string{"--resume", resumeAgyA}) {
		t.Errorf("agy ran with %q", args)
	}
	if got := e.Display(t, e.pane, "#{pane_current_path} #{session_windows}"); got != a+" 1" {
		t.Errorf("the pane is in %q; want %q with no new window", got, a+" 1")
	}
}

// ctrl-o over a program changes nothing and says why; then Esc closes the
// popup and leaves the pane as it was.
func TestResumeHereRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, _ := e.threePast(t)
	e.typeLine(t, "cd "+shellQuote(a)+" && cat")
	tmuxtest.WaitFor(t, 5*time.Second, "cat", func() bool { return e.Display(t, e.pane, "#{pane_current_command}") == "cat" })
	before := e.MustTmux(t, "capture-pane", "-p", "-t", e.pane)
	pane := e.MustTmux(t, "new-window", "-d", "-n", "popup", "-P", "-F", "#{pane_id}")
	e.MustTmux(t, "resize-window", "-t", "popup", "-x", "160", "-y", "40")
	e.WaitForContent(t, pane, "$")
	e.MustTmux(t, "send-keys", "-t", pane, "clear; tmux-agent resume --pane "+e.pane+"; echo closed-$?", "Enter")
	e.WaitForContent(t, pane, "7 days")
	e.MustTmux(t, "send-keys", "-t", pane, "C-o")
	e.WaitForContent(t, pane, "this pane runs cat")
	e.MustTmux(t, "send-keys", "-t", pane, "Escape")
	e.WaitForContent(t, pane, "closed-0")
	if after := e.MustTmux(t, "capture-pane", "-p", "-t", e.pane); after != before {
		t.Errorf("the pane shows\n%s\nwant\n%s", after, before)
	}
	if n := e.Display(t, e.pane, "#{session_windows}"); n != "2" {
		t.Errorf("%s windows; want the two", n)
	}
}

// ctrl-o resumes at a vi-mode prompt too, in normal mode and with a command
// left there from two inserts, and does not run that command.
func TestResumeHereViMode(t *testing.T) {
	t.Parallel()
	for name, left := range map[string][]string{
		"normal":      {"Escape"},
		"normal text": {"t", "o", "u", "c", "h", "Space", "x", "Escape"},
		"two inserts": {"t", "o", "u", "c", "h", "Space", "x", "Escape", "A", "Space", "y"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tmuxtest.Require(t, "zsh")
			e := newEnv(t)
			a, _ := e.threePast(t)
			if err := os.WriteFile(filepath.Join(e.Home, ".zshrc"), []byte("bindkey -v\nKEYTIMEOUT=1\nPROMPT='zsh> '\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			e.typeLine(t, "exec zsh")
			e.WaitForContent(t, e.pane, "zsh>")
			e.stand(t, a)
			e.keys(t, left...)
			if len(left) > 1 {
				e.WaitForContent(t, e.pane, "touch x")
			}
			e.popup(t).Type(t, "\x0f")
			if args := e.args(t, "agent"); !slices.Equal(args, []string{"--resume", resumeAgyA}) {
				t.Errorf("agy ran with %q", args)
			}
			for _, f := range []string{"x", "y"} {
				if _, err := os.Stat(filepath.Join(a, f)); err == nil {
					t.Errorf("the command left at the prompt ran: there is a file %s", f)
				}
			}
		})
	}
}

// Enter starts the agent in the session's folder, whose name tmux would
// read as a format.
func TestResumeEnterFormatFolder(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dir := e.repo(t, "we#Sb")
	e.past(t, pastSession{agent: "agy", id: resumeAgyA, dir: dir, window: "w-two", prompts: []string{"paint the fence"}})
	e.stand(t, dir)
	e.popup(t).Type(t, "\r")
	e.args(t, "agent")
	if got := e.Display(t, "proj-a:", "#{window_name} #{pane_current_path}"); got != "w-two "+dir {
		t.Errorf("the window in front is %q; want %q", got, "w-two "+dir)
	}
}
