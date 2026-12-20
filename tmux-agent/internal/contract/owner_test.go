package contract

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// ownedRow is what list --json says of an agent that start opened.
type ownedRow struct {
	Window  string `json:"window"`
	Command string `json:"command"`
	Rank    int    `json:"rank"`
	State   string `json:"state"`
	Reason  string `json:"reason"`
	Owner   string `json:"owner"`
}

// startFrom runs start from pane for a chat stub in a new window named
// name, and returns its pane.
func (e *env) startFrom(t *testing.T, pane, name, session string) string {
	t.Helper()
	e.stubEnv(t, "STUB_MODE", "chat", "STUB_TAG", name, "STUB_SESSION", session)
	out, stderr, code := e.tmuxAgentIn(t, pane, "", "start", "--name", name, "claude")
	if code != 0 {
		t.Fatalf("start %s: exit %d, %q, %q", name, code, out, stderr)
	}
	return out
}

// listRow is list --json's row of the window name.
func (e *env) listRow(t *testing.T, name string) ownedRow {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, "list", "--json")
	if code != 0 {
		t.Fatalf("list --json: exit %d, %s", code, stderr)
	}
	var list struct{ Panes []ownedRow }
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("list --json: %v\n%s", err, out)
	}
	rows := list.Panes
	i := slices.IndexFunc(rows, func(r ownedRow) bool { return r.Window == name })
	if i < 0 {
		t.Fatalf("no row of %s in\n%s", name, out)
	}
	return rows[i]
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// treeLines are the panel's tree as pick-rows prints it, each line's
// shown text: a row's third field, a label line whole.
func (e *env) treeLines(t *testing.T) []string {
	t.Helper()
	out, stderr, code := e.tmuxAgent(t, "pick-rows")
	if code != 0 {
		t.Fatalf("pick-rows: exit %d, %s", code, stderr)
	}
	var lines []string
	for l := range strings.SplitSeq(ansi.ReplaceAllString(out, ""), "\n") {
		if f := strings.Split(l, "\t"); len(f) >= 3 {
			l = f[2]
		}
		lines = append(lines, l)
	}
	return lines
}

// An agent that start opens from an agent's pane is an agent row, owned
// by that pane.
func TestStartOwnedRow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.startChat(t, "own-a", sessionA)
	e.startFrom(t, owner, "kid-a", sessionB)
	want := ownedRow{Window: "kid-a", Command: "claude", Rank: 3, Owner: "own-a"}
	if got := e.listRow(t, "kid-a"); got != want {
		t.Errorf("row = %+v, want %+v", got, want)
	}
}

// The tree shows an owned agent right after its owner's rows, with └
// before its mark.
func TestStartOwnedTree(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.startChat(t, "own-a", sessionA)
	e.startChat(t, "mid-a", sessionC) // between the two by index
	e.startFrom(t, owner, "kid-a", sessionB)
	lines := e.treeLines(t)
	at := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "own-a") })
	if at < 0 {
		t.Fatalf("no row of own-a in\n%s", strings.Join(lines, "\n"))
	}
	next := ""
	for _, l := range lines[at+1:] {
		if strings.TrimSpace(l) != "" {
			next = l
			break
		}
	}
	if !strings.Contains(next, "kid-a") || !strings.Contains(next, "└ ✳") {
		t.Errorf("the line after own-a's is %q, want kid-a's with └ before its mark; tree:\n%s", next, strings.Join(lines, "\n"))
	}
}

// When the owner's pane closes, the owned agent needs the user: orphaned,
// with a notification.
func TestStartOwnerEnds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.startChat(t, "own-a", sessionA)
	e.startFrom(t, owner, "kid-a", sessionB)
	e.MustTmux(t, "kill-pane", "-t", owner)
	want := ownedRow{Window: "kid-a", Command: "claude", Rank: 0, State: "needs-you", Reason: "orphaned: own-a ended"}
	if got := e.listRow(t, "kid-a"); got != want {
		t.Errorf("row = %+v, want %+v", got, want)
	}
	e.wantNotification(t, notification{"kid-a needs you", "orphaned: own-a ended"})
}

// An owner whose end waits for the lock in vain still flags the agent it
// owned: the end's work has its time after the wait. No list or sweep runs
// here, which would flag it too.
func TestOwnerEndsWhileLockBusy(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.startChat(t, "own-a", sessionA)
	kid := e.startFrom(t, owner, "kid-a", sessionB)
	launcher := e.paneOpt(t, owner, "@agent_run")
	e.holdLockUntilGivenUp(t, launcher, func() { e.MustTmux(t, "kill-pane", "-t", owner) })
	tmuxtest.WaitFor(t, 10*time.Second, "kid-a orphaned", func() bool {
		return e.paneOpt(t, kid, "@attention") == "needs-you" && e.paneOpt(t, kid, "@attention_reason") == "orphaned: own-a ended"
	})
}

// A closed pane can end the agent (its terminal gone) before the hangup
// reaches the launcher: a hangup during the run's end work still leaves
// the agent it owned flagged.
func TestOwnerHangupAfterAgentEnded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.startChat(t, "own-a", sessionA)
	kid := e.startFrom(t, owner, "kid-a", sessionB)
	launcher := e.paneOpt(t, owner, "@agent_run")
	out, err := exec.CommandContext(t.Context(), "ps", "-o", "pid=", "--ppid", launcher).Output()
	if err != nil {
		t.Fatalf("the launcher's agent: %v", err)
	}
	agentPID := strings.TrimSpace(string(out))
	pid, err := strconv.Atoi(launcher)
	if err != nil {
		t.Fatal(err)
	}
	e.holdLockUntilGivenUp(t, launcher, func() {
		e.MustTmux(t, "send-keys", "-t", owner, "C-d") // the chat stub ends at the end of its input
		tmuxtest.WaitFor(t, 10*time.Second, "the agent reaped", func() bool {
			_, err := os.Stat("/proc/" + agentPID)
			return errors.Is(err, fs.ErrNotExist)
		})
		if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
	})
	tmuxtest.WaitFor(t, 10*time.Second, "kid-a orphaned", func() bool {
		return e.paneOpt(t, kid, "@attention") == "needs-you" && e.paneOpt(t, kid, "@attention_reason") == "orphaned: own-a ended"
	})
}

// adopt from another agent's pane makes it the owner, and clears the
// orphaned flag.
func TestAdopt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	owner := e.startChat(t, "own-a", sessionA)
	other := e.startChat(t, "own-b", sessionC)
	e.startFrom(t, owner, "kid-a", sessionB)
	e.MustTmux(t, "kill-pane", "-t", owner)
	if got := e.listRow(t, "kid-a"); got.State != "needs-you" {
		t.Fatalf("before adopt: %+v", got)
	}
	if out, stderr, code := e.tmuxAgentIn(t, other, "", "adopt", "kid-a"); code != 0 {
		t.Fatalf("adopt: exit %d, %q, %q", code, out, stderr)
	}
	want := ownedRow{Window: "kid-a", Command: "claude", Rank: 3, Owner: "own-b"}
	if got := e.listRow(t, "kid-a"); got != want {
		t.Errorf("row = %+v, want %+v", got, want)
	}
}

// An agent handed over to another owner stays unflagged when the first
// owner ends.
func TestAdoptHandsOver(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := e.startChat(t, "own-a", sessionA)
	kid := e.startFrom(t, first, "kid-a", sessionB)
	e.startFrom(t, first, "kid-b", sessionC)
	if out, stderr, code := e.tmuxAgentIn(t, kid, "", "adopt", "kid-b"); code != 0 {
		t.Fatalf("adopt: exit %d, %q, %q", code, out, stderr)
	}
	e.MustTmux(t, "kill-pane", "-t", first)
	want := ownedRow{Window: "kid-b", Command: "claude", Rank: 3, Owner: "kid-a"}
	if got := e.listRow(t, "kid-b"); got != want {
		t.Errorf("row = %+v, want %+v", got, want)
	}
}

// start from a pane where no agent runs gives no owner.
func TestStartFromShellUnowned(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.startFrom(t, e.pane, "kid-a", sessionB)
	want := ownedRow{Window: "kid-a", Command: "claude", Rank: 3}
	if got := e.listRow(t, "kid-a"); got != want {
		t.Errorf("row = %+v, want %+v", got, want)
	}
}

// In a session with repository groups, plain windows go under a rule line
// with no name.
func TestTreePlainRule(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, w := range []struct{ name, session, repo string }{{"rep-a", sessionA, "repo-a"}, {"rep-b", sessionB, "repo-b"}} {
		pane := e.startChat(t, w.name, w.session)
		if _, stderr, code := e.tmuxAgent(t, "report", "--pane", pane, "--source", "demo", "--token", "repo="+w.repo); code != 0 {
			t.Fatalf("report: exit %d, %s", code, stderr)
		}
	}
	plain := e.Display(t, e.pane, "#{window_name}")
	lines := e.treeLines(t)
	at := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, plain) })
	last := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "rep-b") })
	if at < 0 || last < 0 || last > at {
		t.Fatalf("rows of rep-b and %s not in order in\n%s", plain, strings.Join(lines, "\n"))
	}
	rule := regexp.MustCompile(`^ *─+$`)
	if !slices.ContainsFunc(lines[last+1:at], rule.MatchString) {
		t.Errorf("no line of only ─ between rep-b's row and %s's in\n%s", plain, strings.Join(lines, "\n"))
	}
}

// start --no-owner from an agent's pane gives the new agent no owner: no
// owner on its row or in its record, and nothing when the caller ends.
func TestStartNoOwner(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	caller := e.startChat(t, "own-a", sessionA)
	e.stubEnv(t, "STUB_MODE", "chat", "STUB_TAG", "kid-a", "STUB_SESSION", sessionB)
	if out, stderr, code := e.tmuxAgentIn(t, caller, "", "start", "--no-owner", "--name", "kid-a", "claude"); code != 0 {
		t.Fatalf("start: exit %d, %q, %q", code, out, stderr)
	}
	want := ownedRow{Window: "kid-a", Command: "claude", Rank: 3}
	if got := e.listRow(t, "kid-a"); got != want {
		t.Errorf("row = %+v, want %+v", got, want)
	}
	if owner := e.record(t, sessionB).Owner; owner != "" {
		t.Errorf("record's owner = %q, want none", owner)
	}
	e.MustTmux(t, "kill-pane", "-t", caller)
	if got := e.listRow(t, "kid-a"); got != want {
		t.Errorf("row after the caller ended = %+v, want %+v", got, want)
	}
	time.Sleep(2500 * time.Millisecond) // a notifier waits a moment before it sends
	if ns := e.notifications(); len(ns) != 0 {
		t.Errorf("notifications = %+v, want none", ns)
	}
}
