package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// newSchedules is an env whose agents, resumed ones too, are named stubs
// that take a paste as one prompt, in the session A, tagged proj-b.
func newSchedules(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	for k, v := range map[string]string{"STUB_PASTE": "1", "STUB_MODE": "named", "STUB_TAG": "proj-b", "STUB_SESSION": sessionA} {
		e.MustTmux(t, "set-environment", "-g", k, v)
	}
	return e
}

func (e *env) schedule(t *testing.T, args ...string) string {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, append([]string{"schedule"}, args...)...)
	if code != 0 {
		t.Fatalf("schedule %q: exit %d, %s", args, code, stderr)
	}
	return out
}

// waitNoSchedule waits until the agent took the prompt of the last schedule:
// a look that resumed the agent holds the prompt, and returns, while the
// agent has not drawn its input box yet.
func (e *env) waitNoSchedule(t *testing.T) {
	t.Helper()
	tmuxtest.WaitFor(t, 5*time.Second, "the schedule to be done", func() bool { return e.schedule(t, "list") == "" })
}

var scheduleID = regexp.MustCompile(`^s-[0-9a-f]{8}`)

// addDue keeps a schedule that is due now, and returns its id.
func (e *env) addDue(t *testing.T, to, text string) string {
	t.Helper()
	id := scheduleID.FindString(e.schedule(t, "add", "--at", "+0m", "--to", to, text))
	if id == "" {
		t.Fatal("schedule add printed no id")
	}
	return id
}

func (e *env) store() *store.Store {
	return &store.Store{Dir: filepath.Join(e.StateHome, "tmux-agent")}
}

// times counts the lines of the stub that are text.
func (h *heldPane) times(text string) int {
	n := 0
	for _, l := range h.lines() {
		if l == strings.ReplaceAll(text, " ", "_") {
			n++
		}
	}
	return n
}

func TestScheduleAddListRemove(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	startBoxed(t, e, "proj-b")

	out := e.schedule(t, "add", "--at", "tomorrow 10:00", "--to", "proj-b", "Check it")
	id := scheduleID.FindString(out)
	if id == "" {
		t.Fatalf("schedule add printed %q, no id", out)
	}
	list := e.schedule(t, "list")
	for _, want := range []string{id, time.Now().AddDate(0, 0, 1).Format("2006-01-02") + " 10:00", "proj-b", "Check it", "the user"} {
		if !strings.Contains(list, want) {
			t.Errorf("the list has no %q:\n%s", want, list)
		}
	}
	e.schedule(t, "rm", id)
	if list := e.schedule(t, "list"); list != "" {
		t.Errorf("the list after rm:\n%s", list)
	}

	for _, c := range []struct {
		at, to string
		code   int
	}{
		{"2020-01-01 10:00", "proj-b", 2},
		{"next week", "proj-b", 2},
		{"tomorrow 10:00", "nobody", 4},
	} {
		if _, stderr, code := e.tmuxAgent(t, "schedule", "add", "--at", c.at, "--to", c.to, "Check it"); code != c.code {
			t.Errorf("add --at %q --to %s: exit %d, %s; want %d", c.at, c.to, code, stderr, c.code)
		}
	}
	if list := e.schedule(t, "list"); list != "" {
		t.Errorf("a refused add kept:\n%s", list)
	}
}

// clockCalls are the systemctl calls on the timer, the verbs alone.
func (e *env) clockCalls() []string {
	var verbs []string
	for _, c := range e.Calls("systemctl") {
		if len(c.Args) == 3 && c.Args[0] == "--user" && c.Args[2] == "tmux-agent-schedule.timer" {
			verbs = append(verbs, c.Args[1])
		}
	}
	return verbs
}

// The clock runs while a schedule is open, and its service's own command
// gives a due one.
func TestScheduleClock(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	h := startBoxed(t, e, "proj-b")
	init := func() {
		t.Helper()
		if _, stderr, code := e.tmuxAgent(t, "tmux-init"); code != 0 {
			t.Fatalf("tmux-init: exit %d, %s", code, stderr)
		}
	}
	want := func(when string, verbs ...string) {
		t.Helper()
		if got := e.clockCalls(); !slices.Equal(got, verbs) {
			t.Fatalf("%s: systemctl on the timer %q, want %q", when, got, verbs)
		}
	}
	init()
	want("tmux-init with no schedule")
	id := scheduleID.FindString(e.schedule(t, "add", "--at", "+3d", "--to", "proj-b", "later"))
	want("add", "start")
	init()
	want("tmux-init with a schedule", "start", "start")
	e.schedule(t, "rm", id)
	want("rm of the last", "start", "start", "stop")

	dir := filepath.Join(e.RuntimeDir, "systemd", "user")
	units := []string{filepath.Join(dir, "tmux-agent-schedule.service"), filepath.Join(dir, "tmux-agent-schedule.timer")}
	service, err := os.ReadFile(units[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(units[1]); err != nil {
		t.Fatal(err)
	}
	if analyze, err := exec.LookPath("systemd-analyze"); err == nil {
		cmd := exec.CommandContext(t.Context(), analyze, append([]string{"--user", "verify"}, units...)...)
		cmd.Env = e.Environ("SYSTEMD_UNIT_PATH=" + dir + ":")
		if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
			t.Errorf("systemd-analyze verify: %v\n%s", err, out)
		}
	}

	e.addDue(t, "proj-b", "on time")
	_, line, _ := strings.Cut(string(service), "ExecStart=-")
	line, _, _ = strings.Cut(line, "\n")
	if out, err := exec.CommandContext(t.Context(), "sh", "-c", line).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v, %s", line, err, out)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the prompt", func() bool { return h.got("on time") })
}

// A folder or record that cannot be read does not stop the clock: an open
// schedule can be behind it.
func TestScheduleClockUnreadable(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		file  string // the file with no JSON, below the state folder
		open  bool   // a schedule that can be read waits too
		verbs []string
	}{
		{name: "folder", file: "schedules"},
		{name: "only record", file: "schedules/s-00000001.json"},
		{name: "one of two records", file: "schedules/s-00000001.json", open: true, verbs: []string{"start"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			path := filepath.Join(e.store().Dir, c.file)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("no JSON"), 0o600); err != nil {
				t.Fatal(err)
			}
			if c.open {
				sc := store.Schedule{ID: "s-00000002", Due: time.Now().Add(time.Hour).Unix(), Agent: "claude", Session: sessionA}
				if err := e.store().SaveSchedule(sc); err != nil {
					t.Fatal(err)
				}
			}
			if _, stderr, code := e.tmuxAgent(t, "tmux-init"); code != 0 {
				t.Fatalf("tmux-init: exit %d, %s", code, stderr)
			}
			if got := e.clockCalls(); !slices.Equal(got, c.verbs) {
				t.Errorf("systemctl on the timer %q, want %q", got, c.verbs)
			}
		})
	}
}

// Two looks at once give a due prompt once, marked as a schedule's.
func TestScheduleOpenAgent(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	h := startBoxed(t, e, "proj-b")
	id := e.addDue(t, "proj-b", "Check it")

	looks := []*exec.Cmd{e.Command(t, e.pane, "tmux-agent", "schedule", "look"), e.Command(t, e.pane, "tmux-agent", "schedule", "look")}
	for _, l := range looks {
		if err := l.Start(); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range looks {
		if err := l.Wait(); err != nil {
			t.Errorf("a look: %v", err)
		}
	}
	e.schedule(t, "look")
	if n := h.times("Check it"); n != 1 {
		t.Errorf("the agent got the prompt %d times: %q", n, h.lines())
	}
	lines := strings.ReplaceAll(strings.Join(h.lines(), "\n"), "_", " ")
	day := time.Now().Format("2006-01-02")
	for _, want := range []string{"[scheduled prompt " + id + ": set by the user on " + day, "for " + day, "approves nothing"} {
		if !strings.Contains(lines, want) {
			t.Errorf("the prompt's first line has no %q:\n%s", want, lines)
		}
	}
	if list := e.schedule(t, "list"); list != "" {
		t.Errorf("the list after the prompt:\n%s", list)
	}
}

// An agent's own schedule goes to its own pane by default, and says whose
// it is.
func TestScheduleSetByAgent(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	h := startBoxed(t, e, "proj-b")
	h.typeLine(t, "tool tmux-agent schedule add --at +0m mine")
	if rc := strings.TrimSpace(e.file(t, "proj-b.tool.rc")); rc != "0" {
		t.Fatalf("schedule add from the agent: exit %s, %s", rc, e.file(t, "proj-b.tool.err"))
	}
	if list := e.schedule(t, "list"); !strings.Contains(list, "proj-b") || strings.Contains(list, "the user") {
		t.Errorf("the list does not name the agent as who set it:\n%s", list)
	}
	e.schedule(t, "look")
	if lines := strings.Join(h.lines(), "\n"); !strings.Contains(lines, "set_by_agent_proj-b_on_") || !h.got("mine") {
		t.Errorf("the agent got:\n%s", lines)
	}
}

// Behind a draft the prompt waits, past @agent_prompt_hold too.
func TestScheduleBehindDraft(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	e.MustTmux(t, "set-option", "-g", "@agent_prompt_hold", "1s")
	h := startBoxed(t, e, "proj-b")
	h.typeLine(t, "draft my words")
	e.addDue(t, "proj-b", "Check it")
	e.schedule(t, "look")
	time.Sleep(1200 * time.Millisecond) // past the hold
	h.seenByWatcher(t)
	e.schedule(t, "look")
	if list := e.schedule(t, "list"); !strings.Contains(list, "held") || h.got("Check it") {
		t.Fatalf("behind the draft: typed %q, list:\n%s", h.lines(), list)
	}
	h.typeLine(t, "clear")
	h.writeTranscript(t)
	tmuxtest.WaitFor(t, 10*time.Second, "the prompt", func() bool { return h.got("Check it") })
	tmuxtest.WaitFor(t, 5*time.Second, "an empty list", func() bool { return e.schedule(t, "list") == "" })
	if n := h.times("Check it"); n != 1 {
		t.Errorf("the agent got the prompt %d times", n)
	}
}

// A look killed once it claimed the pane, before it typed, leaves the
// prompt to a later look.
func TestScheduleLookKilled(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	h := startBoxed(t, e, "proj-b")
	id := e.addDue(t, "proj-b", "Check it")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	e.Stub(t, "tmux", fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *\" load-buffer \"*) kill -9 \"$PPID\"; exit 1 ;; esac\nexec %s \"$@\"\n", tmuxPath))
	if _, _, code := e.tmuxAgent(t, "schedule", "look"); code == 0 {
		t.Fatal("the look was not killed")
	}
	if err := os.Remove(filepath.Join(e.Bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	sc, ok, err := e.store().LoadSchedule(id)
	if err != nil || !ok || sc.Given == 0 || h.got("Check it") {
		t.Fatalf("after the killed look: %+v, %v, %v; typed %q", sc, ok, err, h.lines())
	}
	sc.Given -= time.Minute.Milliseconds() // the time its receipt has is over
	if err := e.store().SaveSchedule(sc); err != nil {
		t.Fatal(err)
	}
	e.schedule(t, "look")
	if n := h.times("Check it"); n != 1 {
		t.Errorf("the agent got the prompt %d times", n)
	}
	if list := e.schedule(t, "list"); list != "" {
		t.Errorf("the list after the prompt:\n%s", list)
	}
}

// closeAgent closes the agent's window.
func (h *heldPane) closeAgent(t *testing.T) {
	t.Helper()
	if _, stderr, code := h.tmuxAgent(t, "close", h.tag); code != 0 {
		t.Fatalf("close: exit %d, %s", code, stderr)
	}
}

// A closed agent's session is resumed for its prompt, but not on a server
// that just started.
func TestScheduleClosedAgent(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	h := startBoxed(t, e, "proj-b")
	h.typeLine(t, "first words")
	e.addDue(t, "proj-b", "Check it")
	h.closeAgent(t)
	e.schedule(t, "look")
	if names := e.MustTmux(t, "list-windows", "-a", "-F", "#{window_name}"); strings.Contains(names, "proj-b") {
		t.Fatalf("a look on a young server opened a window: %q", names)
	}
	if list := e.schedule(t, "list"); !strings.Contains(list, "closed") || !strings.Contains(list, "due") {
		t.Errorf("the list while it waits:\n%s", list)
	}

	e.MustTmux(t, "set-option", "-g", "@agent_schedule_grace", "1ms")
	e.schedule(t, "look")
	e.schedule(t, "look")
	e.waitNoSchedule(t)
	if n := h.times("Check it"); n != 1 {
		t.Errorf("the agent got the prompt %d times", n)
	}
	if args := e.args(t, "proj-b"); !slices.Contains(args, "--resume") || !slices.Contains(args, sessionA) {
		t.Errorf("the agent ran with %q", args)
	}
	panes := e.MustTmux(t, "list-panes", "-a", "-f", "#{==:#{@agent_session},"+sessionA+"}", "-F", "#{session_name} #{window_name}")
	if panes != "proj-a proj-b" {
		t.Errorf("the session runs in %q, want \"proj-a proj-b\"", panes)
	}
}

// A session that cannot go on fails its schedule aloud, and keeps it.
func TestScheduleTranscriptGone(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	e.MustTmux(t, "set-option", "-g", "@agent_schedule_grace", "1ms")
	h := startBoxed(t, e, "proj-b")
	h.typeLine(t, "first words")
	id := e.addDue(t, "proj-b", "Check it")
	transcript, err := filepath.EvalSymlinks(filepath.Join(e.dir, "proj-b.transcript"))
	if err != nil {
		t.Fatal(err)
	}
	h.closeAgent(t)
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	e.schedule(t, "look")
	list := e.schedule(t, "list")
	if !strings.Contains(list, "failed: its session could not be resumed") {
		t.Errorf("the list:\n%s", list)
	}
	if names := e.MustTmux(t, "list-windows", "-a", "-F", "#{window_name}"); strings.Contains(names, "proj-b") {
		t.Errorf("a window opened: %q", names)
	}
	failed := func(n notification) bool { return strings.Contains(fmt.Sprint(n), "schedule for proj-b did not run") }
	tmuxtest.WaitFor(t, 5*time.Second, "the notification", func() bool { return slices.ContainsFunc(e.notifications(), failed) })
	e.schedule(t, "look")
	if again := e.schedule(t, "list"); again != list {
		t.Errorf("the list after another look:\n%s", again)
	}
	if _, stderr, code := e.tmuxAgent(t, "schedule", "run", id); code != 1 || !strings.Contains(stderr, "could not be resumed") {
		t.Errorf("run: exit %d, %s", code, stderr)
	}
	e.schedule(t, "rm", id)
}

// scheduleSession is the session that the one schedule goes to.
func (e *env) scheduleSession(t *testing.T) string {
	t.Helper()
	scs, err := e.store().Schedules()
	if err != nil || len(scs) != 1 {
		t.Fatalf("schedules %+v, %v; want one", scs, err)
	}
	return scs[0].Session
}

// waitScheduledPrompt waits until session's transcript holds a scheduled
// prompt ending with text: schedule look/run returns at the UserPromptSubmit
// receipt, before the stub appends the prompt's user row to the transcript.
func (h *handoffEnv) waitScheduledPrompt(t *testing.T, session, text string) {
	t.Helper()
	tmuxtest.WaitFor(t, 10*time.Second, fmt.Sprintf("session %s to record %q", session, text), func() bool {
		path := h.transcript(session)
		if path == "" {
			return false
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		for line := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
			if line == "" {
				continue
			}
			var r row
			if json.Unmarshal([]byte(line), &r) != nil {
				continue
			}
			var s string
			if r.Type == "user" && json.Unmarshal(r.Message.Content, &s) == nil && strings.HasSuffix(s, "\n"+text) {
				return true
			}
			if r.Attachment.Type == "queued_command" && strings.HasSuffix(r.Attachment.Prompt, "\n"+text) {
				return true
			}
		}
		return false
	})
}

// wantScheduled runs the schedule, whose text must reach session in the
// pane of h.
func (h *handoffEnv) wantScheduled(t *testing.T, id, session, text string) {
	t.Helper()
	h.schedule(t, "run", id)
	h.waitScheduledPrompt(t, session, text)
}

func TestScheduleFollowsClear(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "off"}, "STUB_PASTE=1")
	h.say(t, "turn")
	id := h.addDue(t, h.pane, "Check it")
	h.say(t, "/clear")
	h.wantOpt(t, "@agent_session", sessionB)
	h.wantScheduled(t, id, sessionB, "Check it")
}

// A /clear with nothing after it leaves an empty chat that cannot be
// resumed: with the window closed, the conversation before it is.
func TestScheduleClearedClosed(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "off", "@agent_schedule_grace": "1ms"}, "STUB_PASTE=1")
	for k, v := range map[string]string{"STUB_PASTE": "1", "STUB_MODE": "named", "STUB_TAG": "agent", "STUB_SESSION": sessionA} {
		h.MustTmux(t, "set-environment", "-g", k, v)
	}
	h.say(t, "turn")
	h.addDue(t, h.pane, "Check it")
	h.say(t, "/clear")
	h.wantOpt(t, "@agent_session", sessionB)
	h.MustTmux(t, "new-window", "-d")
	h.MustTmux(t, "kill-pane", "-t", h.pane)
	h.schedule(t, "look")
	h.waitNoSchedule(t)
	h.waitScheduledPrompt(t, sessionA, "Check it")
}

// agy's /new sends no hook, and its new session starts at the first prompt:
// a schedule due before it is that prompt, not a resume beside it.
func TestScheduleFollowsAgyNew(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.MustTmux(t, "set-option", "-g", "@agent_schedule_grace", "1ms")
	a := startAgy(t, e, "proj-b")
	e.addDue(t, "proj-b", "Check it")
	a.show(t, "new", "Antigravity CLI")
	if err := os.WriteFile(filepath.Join(e.dir, "proj-b.sid"), []byte(sessionB), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.dir, "proj-b.agy.jsonl"), []byte("\n"), 0o600); err != nil { // wakes the watcher
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the old session to end", func() bool { return e.paneOpt(t, a.pane, "@agent_session") == "" })
	e.schedule(t, "look")
	if got := e.paneOpt(t, a.pane, "@agent_session"); got != sessionB {
		t.Errorf("after the look the pane is in session %q with %q", got, a.lines())
	}
	// The stand-in takes the prompt a line at a time: the look is over at
	// the first, the mark.
	tmuxtest.WaitFor(t, 5*time.Second, "the prompt's text", func() bool { return strings.Contains(a.lines(), "\nCheck it\n") })
	if list := e.schedule(t, "list"); list != "" {
		t.Errorf("the list after the prompt:\n%s", list)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the prompt's turn end", func() bool { return a.paneOpt(t, a.pane, "@attention") == "done" })
	if screen := e.MustTmux(t, "capture-pane", "-p", "-t", a.pane); strings.Contains(screen, "Antigravity CLI") {
		t.Errorf("the empty chat shows after its first prompt:\n%s", screen)
	}
	if got := e.paneOpt(t, a.pane, "@agent_session"); got != sessionB {
		t.Errorf("after the prompt's turn the pane is in session %q", got)
	}
}

// A prompt held in the pane goes to the conversation it was set for, not to
// the one that the user resumes there by hand.
func TestScheduleHeldStaysWithSession(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "off"}, "STUB_PASTE=1")
	h.say(t, "turn in A")
	h.say(t, "/clear")
	h.say(t, "turn in B")
	h.say(t, "/resume "+sessionA)
	h.wantOpt(t, "@agent_session", sessionA)
	id := h.addDue(t, h.pane, "Check it")
	h.say(t, "draft /resume") // the box is never empty in session A
	h.schedule(t, "look")
	if list := h.schedule(t, "list"); !strings.Contains(list, "held") {
		t.Fatalf("behind the draft the list is:\n%s", list)
	}
	h.say(t, " "+sessionB)
	h.wantOpt(t, "@agent_session", sessionB)
	tmuxtest.WaitFor(t, 10*time.Second, "the pane to give the schedule up", func() bool {
		sc, ok, err := h.store().LoadSchedule(id)
		return err == nil && (!ok || sc.Given == 0)
	})
	if list := h.schedule(t, "list"); !strings.Contains(list, "due") {
		t.Errorf("the schedule does not wait for its conversation:\n%s", list)
	}
	h.say(t, "/resume "+sessionA)
	h.wantOpt(t, "@agent_session", sessionA)
	h.schedule(t, "look")
	h.waitScheduledPrompt(t, sessionA, "Check it")
	if got := h.prompts(t, sessionB); slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, "Check it") }) {
		t.Errorf("the other conversation got %q", got)
	}
}

// A pane whose run was killed keeps its session: the look resumes the
// session once, and finds it in the pane where it runs.
func TestScheduleKilledRun(t *testing.T) {
	t.Parallel()
	e := newStarts(t)
	h := startBoxed(t, e, "proj-b")
	h.typeLine(t, "first words")
	e.addDue(t, "proj-b", "Check it")
	launcher, err := strconv.Atoi(e.paneOpt(t, h.pane, "@agent_run"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(launcher, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "the shell", func() bool { return e.Display(t, h.pane, "#{pane_current_command}") != "claude" })
	if got := e.paneOpt(t, h.pane, "@agent_session"); got != sessionA {
		t.Fatalf("the killed run left the session %q", got)
	}
	if list := e.schedule(t, "list"); !strings.Contains(list, "proj-b (closed)") {
		t.Errorf("the list names a pane where no agent runs:\n%s", list)
	}
	for range 2 {
		e.schedule(t, "look")
	}
	e.waitNoSchedule(t)
	if n := h.times("Check it"); n != 1 {
		t.Errorf("the agent got the prompt %d times", n)
	}
	if ws := strings.Fields(e.MustTmux(t, "list-windows", "-a", "-f", "#{m:proj-b*,#{window_name}}", "-F", "#{window_name}")); len(ws) != 2 {
		t.Errorf("windows %q, want the killed one and the resumed one", ws)
	}
}

// After a logout systemd has no unit of the clock: nothing is left to stop.
func TestScheduleRemoveNoClock(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	startBoxed(t, e, "proj-b")
	id := scheduleID.FindString(e.schedule(t, "add", "--at", "+3d", "--to", "proj-b", "later"))
	// What systemctl does for a unit it does not know.
	e.Stub(t, "systemctl", "#!/bin/sh\n[ \"$2\" = stop ] || exit 0\necho \"Failed to stop $3: Unit $3 not loaded.\" >&2\nexit 5\n")
	e.schedule(t, "rm", id)
}

func TestScheduleFollowsMove(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil, "STUB_PASTE=1")
	h.answer(t, goodBlock)
	first := scheduleID.FindString(h.schedule(t, "add", "--at", "+3d", "--to", h.pane, "in the new one"))
	h.say(t, "turn")
	session := h.waitMoved(t)
	h.MustTmux(t, "set-option", "-g", "@agent_handoff", "off") // no second move
	if got := h.scheduleSession(t); got != session {
		t.Fatalf("after the move the schedule is for %s, want %s", got, session)
	}
	if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code != 0 {
		t.Fatalf("handoff undo: exit %d, %s", code, stderr)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "session A", func() bool { return h.opt(t, "@agent_session") == sessionA })
	tmuxtest.WaitFor(t, 5*time.Second, "the schedule to go back", func() bool { return h.scheduleSession(t) == sessionA })
	h.wantScheduled(t, first, sessionA, "in the new one")
}

func TestSchedulePanel(t *testing.T) {
	t.Parallel()
	e := newSchedules(t)
	startBoxed(t, e, "proj-b")
	if rows := e.panelText(t); strings.Contains(rows, "scheduled") {
		t.Errorf("a scheduled group with no schedules:\n%s", rows)
	}
	id := scheduleID.FindString(e.schedule(t, "add", "--at", "2099-12-19 10:00", "--to", "proj-b", "Check it"))
	rows := e.panelText(t)
	_, group, ok := strings.Cut(rows, "▾ scheduled")
	if !ok || !strings.Contains(group, "proj-b") || !strings.Contains(group, "19 Dec 10:00") || !strings.Contains(group, "schedule:"+id) {
		t.Errorf("the panel's rows have no scheduled group with proj-b's:\n%s", rows)
	}
	if _, stderr, code := e.tmuxAgent(t, "kill", "schedule:"+id); code != 0 {
		t.Fatalf("kill: exit %d, %s", code, stderr)
	}
	if list := e.schedule(t, "list"); list != "" {
		t.Errorf("the list after kill:\n%s", list)
	}
}

func TestScheduleTold(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startChat(t, "agent-a", sessionA)
	e.waitExists(t, "agent-a.started")
	b, err := os.ReadFile(filepath.Join(e.dir, "agent-a.start"))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Hook struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	for _, want := range []string{"tmux-agent schedule add --at TIME", "what must outlive your session"} {
		if !strings.Contains(out.Hook.Context, want) {
			t.Errorf("the session's start does not tell %q", want)
		}
	}
}
