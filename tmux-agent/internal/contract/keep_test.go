package contract

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// warmPing is the Claude Code adapter's ping.
const warmPing = "Reply with only: ok"

// pingDue starts a turn whose call was 58 minutes ago: with the default
// lead, the ping fires at its end; the ping's own call is now.
func (h *handoffEnv) pingDue(t *testing.T) {
	t.Helper()
	h.write(t, "call_at", time.Now().Add(-58*time.Minute).UTC().Format("2006-01-02T15:04:05.000Z"))
	h.say(t, "hello")
}

func (h *handoffEnv) count(line string) int {
	n := 0
	for _, l := range h.lines() {
		if l == line {
			n++
		}
	}
	return n
}

// An idle session whose cache would go cold gets the ping, which the
// rewind takes back; the pane shows the turn before it as it was.
func TestWarmPing(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"})
	h.pingDue(t)
	h.wantFlag(t, "done", "turn ended")
	h.waitLine(t, warmPing)
	h.waitLine(t, "/rewind")
	h.waitExists(t, "agent.rewound")
	if got := strings.TrimSpace(h.file(t, "agent.rewound")); got != warmPing {
		t.Errorf("rewound %q, want the ping", got)
	}
	h.waitExists(t, "agent.cleared")
	tmuxtest.WaitFor(t, 10*time.Second, "the ping's end", func() bool { return h.opt(t, "@agent_keep") == "" })
	h.wantFlag(t, "done", "turn ended")
	if h.opt(t, "@agent_warm") == "" {
		t.Error("@agent_warm unset after the ping")
	}
	if n := len(h.notifications()); n > 1 {
		t.Errorf("%d notifications, want the first turn's at most: %+v", n, h.notifications())
	}
	if _, err := os.Stat(h.kept(sessionA, "move.json")); err == nil {
		t.Error("a move record was written")
	}
}

// A ping the rewind does not take back stops the warming.
func TestWarmRewindFails(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m", "@agent_handoff_timeout": "3s"})
	h.write(t, "rewind.none", "")
	h.pingDue(t)
	h.waitLine(t, "/rewind")
	tmuxtest.WaitFor(t, 10*time.Second, "the stop's label", func() bool { return strings.HasPrefix(h.label(t), "↻ stopped") })
	h.look(t)
	if n := h.count(warmPing); n != 1 {
		t.Errorf("%d pings, want 1", n)
	}
	h.wantOpt(t, "@agent_handoff_armed", "")
}

// A prompt sent while the ping runs waits for the rewind, then goes in.
func TestSendDuringPing(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"})
	h.write(t, "turn2.hold", "") // the ping's turn, the second prompt, waits
	h.pingDue(t)
	tmuxtest.WaitFor(t, 10*time.Second, "the ping taken", func() bool { return strings.Contains(h.opt(t, "@agent_keep"), `"prompt_id"`) })
	other := h.MustTmux(t, "split-window", "-d", "-t", h.pane, "-P", "-F", "#{pane_id}")
	cmd := h.Command(t, strings.TrimSpace(other), "tmux-agent", "send", h.pane, "after ping")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("send: %v: %s", err, out)
	}
	if slices.Contains(h.lines(), "after ping") {
		t.Fatal("typed during the ping")
	}
	h.remove(t, "turn2.hold")
	h.waitExists(t, "agent.rewound")
	h.waitLine(t, "after ping")
	lines := h.lines()
	if i, j := slices.Index(lines, "/rewind"), slices.Index(lines, "after ping"); i < 0 || j < i {
		t.Errorf("lines %q: want the prompt after the rewind", lines)
	}
}

// compact compacts an idle agent its own way; it types nothing into a
// working one, and finds no agent in a plain shell's pane. A signal ends
// its wait for the compaction's end with exit 130.
func TestCompactCommand(t *testing.T) {
	t.Parallel()
	t.Run("idle", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff": "off"})
		out, errOut, code := h.tmuxAgent(t, "compact")
		if code != 0 {
			t.Fatalf("exit %d: %s%s", code, out, errOut)
		}
		if n := h.count("/compact"); n != 1 {
			t.Errorf("typed /compact %d times, lines %q", n, h.lines())
		}
		h.waitExists(t, "agent.compacts")
	})
	t.Run("working", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff": "off"})
		h.write(t, "turn.hold", "")
		h.typeLine(t, "busy")
		h.waitOpt(t, "@attention", "working")
		_, errOut, code := h.tmuxAgent(t, "compact")
		if code != 3 {
			t.Errorf("exit %d (%s), want 3", code, errOut)
		}
		if slices.Contains(h.lines(), "/compact") {
			t.Error("/compact typed")
		}
		h.remove(t, "turn.hold")
	})
	t.Run("signal", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff": "off"})
		h.write(t, "compact.none", "")
		cmd := h.Command(t, h.pane, "tmux-agent", "compact")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		h.waitExists(t, "agent.compacts")
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		err := cmd.Wait()
		if ee, ok := errors.AsType[*exec.ExitError](err); !ok || ee.ExitCode() != 130 {
			t.Errorf("compact: %v; want exit 130", err)
		}
	})
	t.Run("no agent", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		_, errOut, code := e.tmuxAgent(t, "compact", e.pane)
		if code != 4 {
			t.Errorf("exit %d (%s), want 4", code, errOut)
		}
		if _, err := os.Stat(filepath.Join(e.dir, "agent.compacts")); err == nil {
			t.Error("compacted")
		}
	})
}

// A prompt the user types while the ping runs stays in the session: the
// ping is then not taken back, as a rewind to before it would drop the
// prompt too.
func TestUserPromptDuringPing(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"})
	h.write(t, "turn2.hold", "") // the ping's turn, the second prompt, waits
	h.pingDue(t)
	tmuxtest.WaitFor(t, 10*time.Second, "the ping taken", func() bool { return strings.Contains(h.opt(t, "@agent_keep"), `"prompt_id"`) })
	h.typeLine(t, "my question")
	h.remove(t, "turn2.hold")
	h.waitLine(t, "my question")
	tmuxtest.WaitFor(t, 10*time.Second, "the ping's end", func() bool { return h.opt(t, "@agent_keep") == "" })
	h.waitOpt(t, "@attention", "done")
	h.look(t)
	h.promptStays(t)
}

// So does a prompt whose hook runs just after the rewind was typed, which
// then opens after that prompt's turn: it is closed.
func TestUserPromptAsPingEnds(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"})
	h.write(t, "turn2.hold", "")
	h.pingDue(t)
	tmuxtest.WaitFor(t, 10*time.Second, "the ping taken", func() bool { return strings.Contains(h.opt(t, "@agent_keep"), `"prompt_id"`) })
	h.write(t, "submit.hold", "")
	h.typeLine(t, "my question")
	h.remove(t, "turn2.hold")
	tmuxtest.WaitFor(t, 10*time.Second, "the rewind typed", func() bool { return strings.Contains(h.opt(t, "@agent_keep"), `"rewinding"`) })
	h.remove(t, "submit.hold")
	h.waitLine(t, "/rewind")
	tmuxtest.WaitFor(t, 10*time.Second, "the ping's end", func() bool { return h.opt(t, "@agent_keep") == "" })
	h.promptStays(t)
}

// promptStays checks that no rewind took the user's prompt back, and that the
// input box takes the next one.
func (h *handoffEnv) promptStays(t *testing.T) {
	t.Helper()
	h.say(t, "and then")
	if _, err := os.Stat(filepath.Join(h.dir, "agent.rewound")); err == nil {
		t.Errorf("rewound to before %q", h.file(t, "agent.rewound"))
	}
	if got := h.prompts(t, sessionA); !slices.Contains(got, "my question") || !slices.Contains(got, "and then") {
		t.Errorf("prompts %q, want the user's two", got)
	}
}

// A session resumed in a new run while its cache is warm is kept warm with
// no new turn, also when the agent draws its input box only after the ping
// is due: the end of the run before disarmed the pane.
func TestWarmResumed(t *testing.T) {
	t.Parallel()
	warmResumed(t, "STUB_DRAW_AFTER=1")
}

// So is one whose agent writes its status file only after the ping is due.
func TestWarmResumedLateStatus(t *testing.T) {
	t.Parallel()
	warmResumed(t, "STUB_STATUS_AFTER=1")
}

// warmResumed resumes a session whose ping is due, its stub run with
// stubEnv, and wants the ping typed.
func warmResumed(t *testing.T, stubEnv string) {
	t.Helper()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"})
	h.write(t, "call_at", time.Now().Add(-10*time.Minute).UTC().Format("2006-01-02T15:04:05.000Z"))
	h.say(t, "hello")
	h.wantFlag(t, "done", "turn ended")
	h.keys(t, "C-d")
	tmuxtest.WaitFor(t, 10*time.Second, "the run's end", func() bool { return h.opt(t, "@agent_run") == "" })
	h.wantOpt(t, "@agent_handoff_armed", "")
	for _, f := range []string{"agent.pid", "agent.fifo", "agent.drawn"} {
		h.remove(t, f)
	}
	// The ping's time, 50 minutes before the cache goes cold, is the first
	// turn's.
	h.MustTmux(t, "set-option", "-g", "@agent_handoff_lead", "50m")
	h.launchAgent(t, "STUB_SOURCE=resume", stubEnv)
	h.waitLine(t, warmPing)
	if got, want := h.lines(), []string{"hello", warmPing}; !slices.Equal(got[:min(len(got), 2)], want) {
		t.Errorf("lines %q, want %q first", got, want)
	}
}

// Warming has its own floor: an idle session of 45k tokens is kept warm,
// one of 35k is not, where a move would need 120k.
func TestWarmFloor(t *testing.T) {
	t.Parallel()
	t.Run("45k", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"}, "STUB_TOKENS=44990")
		h.pingDue(t)
		h.waitLine(t, warmPing)
	})
	t.Run("35k", func(t *testing.T) {
		t.Parallel()
		h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"}, "STUB_TOKENS=34990")
		h.pingDue(t)
		h.waitLog(t, "handoff "+h.pane+": skipped: context 35000 under 40000 tokens")
		if slices.Contains(h.lines(), warmPing) {
			t.Error("pinged")
		}
		if got := h.opt(t, "@agent_warm"); !strings.HasSuffix(got, " under 40k") {
			t.Errorf("@agent_warm = %q, want why: under 40k", got)
		}
	})
}

// An undone move leaves the pane disarmed until a real turn ends: the
// old session does not move again by itself.
func TestHandoffUndoDisarmed(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, nil)
	h.answer(t, goodBlock)
	h.say(t, "turn")
	h.waitMoved(t)
	if _, stderr, code := h.tmuxAgent(t, "handoff", "undo", h.pane); code != 0 {
		t.Fatalf("handoff undo: exit %d, %s", code, stderr)
	}
	tmuxtest.WaitFor(t, 10*time.Second, "back in session A", func() bool {
		b, _ := os.ReadFile(filepath.Join(h.dir, "sw.done"))
		return string(b) == sessionA
	})
	h.look(t)
	h.wantOpt(t, "@agent_handoff_armed", "")
	h.wantOpt(t, "@agent_move", "")
	if n := h.count("/handoff auto"); n != 1 {
		t.Errorf("typed the handoff %d times, want 1", n)
	}
}

// warmPinged waits until the ping is typed, rewound and taken back, with
// no skip on the way.
func (h *handoffEnv) warmPinged(t *testing.T) {
	t.Helper()
	h.waitLine(t, warmPing)
	h.waitLine(t, "/rewind")
	h.waitExists(t, "agent.cleared")
	tmuxtest.WaitFor(t, 10*time.Second, "the ping's end", func() bool { return h.opt(t, "@agent_keep") == "" })
	h.wantFlag(t, "done", "turn ended")
	if log := h.log(); strings.Contains(log, "skipped") {
		t.Errorf("a skip in the log:\n%s", log)
	}
}

// A background shell that runs past the turn keeps no ping off: the ping
// stays in the session, which the shell's end wakes.
func TestWarmBesideShell(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"}, "STUB_IDLE=shell")
	h.pingDue(t)
	h.warmPinged(t)
}

// A turn held by the job it awaits gets the ping too, and stays held:
// the job's end wakes the agent as before.
func TestWarmBesideHeldJob(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"}, "STUB_IDLE=shell")
	h.write(t, "tasks", "")
	h.pingDue(t)
	h.warmPinged(t)
	h.wantOpt(t, "@agent_held", "tasks")
	if rows := h.panelText(t); !strings.Contains(rows, "⧗1") {
		t.Errorf("the panel has no ⧗1:\n%s", rows)
	}
}

// A full session whose turn is held by a background job compacts anyway:
// compaction keeps the session, so the job stays attached.
func TestCompactBesideHeldJob(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_full": "10"}, "STUB_IDLE=shell")
	h.write(t, "tasks", "")
	h.say(t, "hello")
	h.waitLine(t, "/compact")
	h.waitExists(t, "agent.compacts")
	tmuxtest.WaitFor(t, 10*time.Second, "compaction end", func() bool {
		return h.opt(t, "@agent_keep") == "" || strings.Contains(h.opt(t, "@agent_keep"), `"step":"done"`)
	})
	h.wantOpt(t, "@agent_held", "tasks")
	if rows := h.panelText(t); !strings.Contains(rows, "⧗1") {
		t.Errorf("the panel has no ⧗1:\n%s", rows)
	}
	// The look after the compaction skips the next ping: the context is small.
	compacted := "keep " + h.pane + ": compacted session"
	h.waitLog(t, compacted)
	if before, _, _ := strings.Cut(h.log(), compacted); strings.Contains(before, "skipped") {
		t.Errorf("a skip before the compaction in the log:\n%s", before)
	}
}

// An idle session whose turn a job holds shows its cache's state beside
// the job.
func TestWarmShownBesideJob(t *testing.T) {
	t.Parallel()
	h := newHandoff(t, map[string]string{"@agent_handoff": "on", "@agent_handoff_lead": "3m"}, "STUB_IDLE=shell")
	h.write(t, "tasks", "")
	h.say(t, "hello")
	h.wantOpt(t, "@agent_held", "tasks")
	h.look(t)
	tmuxtest.WaitFor(t, 5*time.Second, "@agent_warm", func() bool { return h.opt(t, "@agent_warm") != "" })
	rows := h.panelText(t)
	for l := range strings.SplitSeq(rows, "\n") {
		if strings.Contains(l, "⧗1") && strings.Contains(l, "♨") {
			return
		}
	}
	t.Errorf("no line with ⧗1 and ♨:\n%s", rows)
}
