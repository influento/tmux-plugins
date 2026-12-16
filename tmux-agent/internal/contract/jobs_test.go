package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

type jobsPayload struct {
	Version int `json:"version"`
	Jobs    []struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Source   string `json:"source"`
		Summary  string `json:"summary"`
		Schedule string `json:"schedule"`
		Awaits   bool   `json:"awaits"`
		Pane     string `json:"pane"`
		Window   string `json:"window"`
		Agent    string `json:"agent"`
	} `json:"jobs"`
}

func (e *env) jobsJSON(t *testing.T, args ...string) jobsPayload {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, append([]string{"jobs", "--json"}, args...)...)
	if code != 0 {
		t.Fatalf("tmux-agent jobs --json: exit %d: %s%s", code, out, stderr)
	}
	var got jobsPayload
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("parse jobs json %q: %v", out, err)
	}
	if got.Version != 1 {
		t.Errorf("version = %d, want 1", got.Version)
	}
	return got
}

func (e *env) hook(t *testing.T, pane, ag string, payload map[string]any) {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	cmd := e.Command(t, pane, "tmux-agent", "hook", ag)
	cmd.Stdin = strings.NewReader(string(b))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hook %s: %v: %s", ag, err, out)
	}
}

// Entry 2, Check 1 & 3: Claude Code Stop with a running monitor and a
// recurring cron shows both in `tmux-agent jobs --json` and `⧗ 2 jobs` on
// the panel, without holding `send --wait`; ending the session clears them.
func TestJobsNativeViewClaude(t *testing.T) {
	t.Parallel()
	t.Run("monitor and cron in jobs view and cleared on end", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.hook(t, e.pane, "claude", map[string]any{
			"hook_event_name": "SessionStart",
			"session_id":      sessionA,
			"cwd":             e.dir,
		})
		e.hook(t, e.pane, "claude", map[string]any{
			"hook_event_name": "Stop",
			"session_id":      sessionA,
			"background_tasks": []any{
				map[string]any{"id": "mon-1", "type": "monitor", "status": "running", "description": "watch logs"},
			},
			"session_crons": []any{
				map[string]any{"id": "cron-1", "schedule": "*/5 * * * *", "recurring": true, "prompt": "check ci"},
			},
		})

		got := e.jobsJSON(t)
		if len(got.Jobs) != 2 {
			t.Fatalf("got %d jobs (%+v), want 2", len(got.Jobs), got.Jobs)
		}
		kinds := map[string]string{}
		for _, j := range got.Jobs {
			kinds[j.ID] = j.Kind
		}
		if kinds["mon-1"] != "monitor" || kinds["cron-1"] != "cron" {
			t.Errorf("kinds = %v, want monitor and cron", kinds)
		}
		if rows := e.panelText(t); !strings.Contains(rows, "⧗ 2 jobs") {
			t.Errorf("panel missing ⧗ 2 jobs:\n%s", rows)
		}
		e.wantOpt(t, "@agent_held", "")

		// Ending the session removes native jobs and clears ⧗ N jobs.
		e.hook(t, e.pane, "claude", map[string]any{
			"hook_event_name": "SessionEnd",
			"session_id":      sessionA,
			"reason":          "prompt_input_exit",
		})
		if after := e.jobsJSON(t); len(after.Jobs) != 0 {
			t.Errorf("after SessionEnd: got %+v, want none", after.Jobs)
		}
		if rows := e.panelText(t); strings.Contains(rows, "⧗") {
			t.Errorf("panel still shows ⧗ after SessionEnd:\n%s", rows)
		}
	})

	t.Run("send --wait does not block on recurring cron", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff": "off"})
		h.write(t, "jobs."+sessionA, `[{"id":"cron-1","schedule":"*/5 * * * *","recurring":true,"prompt":"check ci"}]`)
		h.say(t, "hello")
		if got := h.jobsJSON(t); len(got.Jobs) != 1 || got.Jobs[0].Kind != "cron" {
			t.Fatalf("got %+v, want 1 cron", got.Jobs)
		}
		if rows := h.panelText(t); !strings.Contains(rows, "⧗ 1 job") {
			t.Errorf("panel missing ⧗ 1 job:\n%s", rows)
		}
		h.wantOpt(t, "@agent_held", "")

		other := strings.TrimSpace(h.MustTmux(t, "split-window", "-d", "-t", h.pane, "-P", "-F", "#{pane_id}"))
		cmd := h.Command(t, other, "tmux-agent", "send", "--wait", "--timeout", "10s", h.pane, "ping")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("send --wait blocked or failed: %v: %s", err, out)
		}
	})
}

// Entry 2, Check 2: agy Stop with a recurring schedule and a running
// run_command lists both in `tmux-agent jobs --json` and `⧗ 2 jobs` on the
// panel, with `@agent_held` = `tasks` only while the command runs.
func TestJobsNativeViewAgy(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tr := filepath.Join(e.dir, "agy-transcript.jsonl")
	lines := []string{
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"make test","IsDaemon":false}},{"name":"schedule","args":{"CronExpression":"*/5 * * * *","IsDaemon":false,"Prompt":"check ci"}}]}`,
		`{"step_index":2,"source":"SYSTEM","type":"RUN_COMMAND","status":"DONE","content":"Tool is running as a background task with task id: conv/cmd-1"}`,
		`{"step_index":3,"source":"SYSTEM","type":"SCHEDULE","status":"DONE","content":"Tool is running as a background task with task id: conv/cron-1"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"Waiting."}`,
	}
	if err := os.WriteFile(tr, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.hook(t, e.pane, "agy", map[string]any{
		"hookEventName":  "SessionStart",
		"conversationId": sessionA,
		"transcriptPath": tr,
		"cwd":            e.dir,
	})
	e.hook(t, e.pane, "agy", map[string]any{
		"hookEventName":  "Stop",
		"conversationId": sessionA,
		"transcriptPath": tr,
		"fullyIdle":      false,
	})

	got := e.jobsJSON(t)
	if len(got.Jobs) != 2 {
		t.Fatalf("got %d jobs (%+v), want 2", len(got.Jobs), got.Jobs)
	}
	e.wantOpt(t, "@agent_held", "tasks")
	if rows := e.panelText(t); !strings.Contains(rows, "⧗ 2 jobs") {
		t.Errorf("panel missing ⧗ 2 jobs:\n%s", rows)
	}

	// Command finishes; only the recurring schedule remains -> @agent_held clears, ⧗ 1 job stays.
	lines = append(lines,
		`{"step_index":5,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","content":"Task id \"conv/cmd-1\" finished with exit code 0"}`,
		`{"step_index":6,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"Tests done."}`,
	)
	if err := os.WriteFile(tr, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.hook(t, e.pane, "agy", map[string]any{
		"hookEventName":  "Stop",
		"conversationId": sessionA,
		"transcriptPath": tr,
		"fullyIdle":      false,
	})
	got2 := e.jobsJSON(t)
	if len(got2.Jobs) != 1 || got2.Jobs[0].Kind != "cron" {
		t.Fatalf("got %+v, want 1 cron job", got2.Jobs)
	}
	e.wantOpt(t, "@agent_held", "")
	if rows := e.panelText(t); !strings.Contains(rows, "⧗ 1 job") {
		t.Errorf("panel missing ⧗ 1 job:\n%s", rows)
	}
}

// Entry 3, Check 1: a `tmux-agent job run` targeting a Claude Code pane
// does not block `@agent_handoff move` and delivers its completion to the
// moved session.
func TestManagedJobSurvivesMove(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	gate := filepath.Join(h.dir, "release-job")

	out, stderr, code := h.tmuxAgent(t, "job", "run", "--target", h.pane, "--name", "build", "--json", "--",
		"sh", "-c", "while [ ! -f "+gate+" ]; do sleep 0.05; done; echo job-finished-ok")
	if code != 0 {
		t.Fatalf("job run: exit %d: %s%s", code, out, stderr)
	}
	if rows := h.panelText(t); !strings.Contains(rows, "⧗ 1 job") {
		t.Errorf("panel missing ⧗ 1 job:\n%s", rows)
	}

	// Trigger the move while the managed job runs.
	h.say(t, "turn")
	h.waitMoved(t)

	// Release the job; its completion must arrive in the moved session.
	h.write(t, "release-job", "")
	tmuxtest.WaitFor(t, 10*time.Second, "job completion delivered to moved session", func() bool {
		for _, l := range h.lines() {
			if strings.Contains(l, "job-finished-ok") {
				return true
			}
		}
		return false
	})
	if after := h.jobsJSON(t); len(after.Jobs) != 0 {
		t.Errorf("jobs after exit = %+v, want none", after.Jobs)
	}
}

// Entry 3, Check 2: `tmux-agent job give` transfers a running job to
// another running agent, moving the panel count and delivering completion
// only to the new target.
func TestManagedJobGive(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "off"})
	h.MustTmux(t, "rename-window", "-t", h.pane, "agent-a")

	// Start a second stub agent in window agent-b.
	winB := strings.TrimSpace(h.MustTmux(t, "new-window", "-d", "-n", "agent-b", "-P", "-F", "#{pane_id}"))
	h.MustTmux(t, "send-keys", "-t", winB,
		`mkdir -p "$HOME/proj-b" && cd "$HOME/proj-b" && STUB_TAG=agentb STUB_MODE=named STUB_SESSION=`+sessionB+` tmux-agent run claude`, "Enter")
	h.waitExists(t, "agentb.drawn")

	gate := filepath.Join(h.dir, "release-give")
	out, stderr, code := h.tmuxAgent(t, "job", "run", "--target", "agent-a", "--name", "task", "--json", "--",
		"sh", "-c", "while [ ! -f "+gate+" ]; do sleep 0.05; done; echo given-done")
	if code != 0 {
		t.Fatalf("job run: exit %d: %s%s", code, out, stderr)
	}
	var started struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatal(err)
	}

	// Give the job from agent-a to agent-b.
	if out, stderr, code := h.tmuxAgent(t, "job", "give", "--json", started.ID, "agent-b"); code != 0 {
		t.Fatalf("job give: exit %d: %s%s", code, out, stderr)
	}
	gotA := h.jobsJSON(t, "agent-a")
	gotB := h.jobsJSON(t, "agent-b")
	if len(gotA.Jobs) != 0 || len(gotB.Jobs) != 1 || gotB.Jobs[0].ID != started.ID {
		t.Fatalf("after give: A=%+v B=%+v", gotA.Jobs, gotB.Jobs)
	}

	// Release the job: agent-b receives it, agent-a does not.
	h.write(t, "release-give", "")
	tmuxtest.WaitFor(t, 10*time.Second, "agent-b receives given job", func() bool {
		b, _ := os.ReadFile(filepath.Join(h.dir, "agentb.lines"))
		return strings.Contains(string(b), "given-done")
	})
	for _, l := range h.lines() {
		if strings.Contains(l, "given-done") {
			t.Errorf("agent-a unexpectedly received given job output: %q", l)
		}
	}
}

// Entry 3, Check 3: `tmux-agent job watch` delivers stdout lines to its
// target, and after `tmux-agent job give`, subsequent lines go to the new
// target.
func TestManagedJobWatchGive(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "off"})
	h.MustTmux(t, "rename-window", "-t", h.pane, "watch-a")

	winB := strings.TrimSpace(h.MustTmux(t, "new-window", "-d", "-n", "watch-b", "-P", "-F", "#{pane_id}"))
	h.MustTmux(t, "send-keys", "-t", winB,
		`mkdir -p "$HOME/proj-b" && cd "$HOME/proj-b" && STUB_TAG=watchb STUB_MODE=named STUB_SESSION=`+sessionB+` tmux-agent run claude`, "Enter")
	h.waitExists(t, "watchb.drawn")

	gate := filepath.Join(h.dir, "watch-step2")
	out, stderr, code := h.tmuxAgent(t, "job", "watch", "--target", "watch-a", "--name", "tail", "--json", "--",
		"sh", "-c", "echo event-one; while [ ! -f "+gate+" ]; do sleep 0.05; done; echo event-two")
	if code != 0 {
		t.Fatalf("job watch: exit %d: %s%s", code, out, stderr)
	}
	var started struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatal(err)
	}

	tmuxtest.WaitFor(t, 10*time.Second, "watch-a receives event-one", func() bool {
		for _, l := range h.lines() {
			if strings.Contains(l, "event-one") {
				return true
			}
		}
		return false
	})

	if out, stderr, code := h.tmuxAgent(t, "job", "give", "--json", started.ID, "watch-b"); code != 0 {
		t.Fatalf("job give: exit %d: %s%s", code, out, stderr)
	}
	h.write(t, "watch-step2", "")

	tmuxtest.WaitFor(t, 10*time.Second, "watch-b receives event-two", func() bool {
		b, _ := os.ReadFile(filepath.Join(h.dir, "watchb.lines"))
		return strings.Contains(string(b), "event-two")
	})
}

// Entry 3, Check 4: `tmux-agent job cancel` stops a running job, removes
// it from `tmux-agent jobs`, and clears its count from the panel.
func TestManagedJobCancel(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "off"})
	out, stderr, code := h.tmuxAgent(t, "job", "run", "--target", h.pane, "--name", "sleeper", "--json", "--",
		"sleep", "60")
	if code != 0 {
		t.Fatalf("job run: exit %d: %s%s", code, out, stderr)
	}
	var started struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatal(err)
	}
	if rows := h.panelText(t); !strings.Contains(rows, "⧗ 1 job") {
		t.Errorf("panel missing ⧗ 1 job:\n%s", rows)
	}

	if out, stderr, code := h.tmuxAgent(t, "job", "cancel", "--json", started.ID); code != 0 {
		t.Fatalf("job cancel: exit %d: %s%s", code, out, stderr)
	}
	if after := h.jobsJSON(t); len(after.Jobs) != 0 {
		t.Errorf("jobs after cancel = %+v, want none", after.Jobs)
	}
	if rows := h.panelText(t); strings.Contains(rows, "⧗") {
		t.Errorf("panel still shows ⧗ after cancel:\n%s", rows)
	}
}
