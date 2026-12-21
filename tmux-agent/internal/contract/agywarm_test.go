package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// warmEvery is how long an idle agy session waits for each ping here.
const warmEvery = "2s"

// idleAgy is an agy stand-in whose turn ended at 50k tokens, with pings
// due every warmEvery, as agy's warming is turned on.
func idleAgy(t *testing.T) (*env, *agyPane) {
	t.Helper()
	e := newEnv(t)
	e.MustTmux(t, "rename-window", "-t", e.pane, callerWindow)
	e.MustTmux(t, "set-option", "-g", "@agent_warm_every", warmEvery, ";", "set-option", "-g", "@agent_warm_for_agy", "12h",
		";", "set-environment", "-g", "TMUX_AGENT_DEBUG", "1")
	a := startAgy(t, e, "agy-a")
	if err := os.WriteFile(filepath.Join(e.dir, a.tag+".tokens"), []byte("50000"), 0o600); err != nil {
		t.Fatal(err)
	}
	return e, a
}

// prompt types a line into the stand-in as the user would.
func (a *agyPane) prompt(t *testing.T, text string) {
	t.Helper()
	a.MustTmux(t, "send-keys", "-t", a.pane, "-l", text, ";", "send-keys", "-t", a.pane, "Enter")
	tmuxtest.WaitFor(t, 5*time.Second, "the turn's end", func() bool {
		return strings.Contains(a.lines(), text+"\n") && a.paneOpt(t, a.pane, "@attention") == "done"
	})
}

// pings is how many warm pings the stand-in got.
func (a *agyPane) pings() int { return strings.Count(a.lines(), warmPing+"\n") }

func (e *env) log() string {
	b, _ := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", "log"))
	return string(b)
}

// An idle agy session is pinged once it idled warmEvery, and again each
// warmEvery after: the pane stays as the turn left it, with no
// notification, and shows its cache warm.
func TestWarmAgy(t *testing.T) {
	t.Parallel()
	e, a := idleAgy(t)
	a.prompt(t, "hello")
	flag := a.flag(t)
	tmuxtest.WaitFor(t, 8*time.Second, "the first ping", func() bool { return a.pings() >= 1 })
	tmuxtest.WaitFor(t, 8*time.Second, "the second ping", func() bool { return a.pings() >= 2 })
	warmed := func() string {
		b, _ := os.ReadFile(filepath.Join(e.StateHome, "tmux-agent", "handoffs.jsonl"))
		return string(b)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the second ping's end", func() bool { return strings.Count(warmed(), `"what":"warmed"`) >= 2 })
	if got := a.flag(t); got != flag {
		t.Errorf("flag %q after the pings, want %q", got, flag)
	}
	if n := len(e.notifications()); n != 1 {
		t.Errorf("%d notifications after the pings, want the turn's alone: %+v", n, e.notifications())
	}
	if w := a.paneOpt(t, a.pane, "@agent_warm"); w == "" || len(strings.Fields(w)) != 2 {
		t.Errorf("@agent_warm = %q, want a warm cache", w)
	}
	if got := strings.Count(a.lines(), "/rewind\n"); got < 2 {
		t.Errorf("%d rewinds typed, want at least 2: %q", got, a.lines())
	}
	rewound, _ := os.ReadFile(filepath.Join(e.dir, a.tag+".rewound"))
	if got := strings.Count(string(rewound), warmPing+"\n"); got < 2 {
		t.Errorf("%d pings rewound, want at least 2: %q", got, string(rewound))
	}
}

// agy's idle sessions get no ping unless an option turns warming on: the
// session shows why it is not kept warm.
func TestWarmAgyOffByDefault(t *testing.T) {
	t.Parallel()
	e, a := idleAgy(t)
	e.MustTmux(t, "set-option", "-gu", "@agent_warm_for_agy")
	a.prompt(t, "hello")
	tmuxtest.WaitFor(t, 8*time.Second, "the skip", func() bool { return strings.Contains(e.log(), "handoff "+a.pane+": skipped") })
	if n := a.pings(); n != 0 {
		t.Errorf("%d pings with warming off", n)
	}
	if w := a.paneOpt(t, a.pane, "@agent_warm"); !strings.HasSuffix(w, " off") {
		t.Errorf("@agent_warm = %q, want why off", w)
	}
}

// No ping goes into a draft.
func TestWarmAgyDraft(t *testing.T) {
	t.Parallel()
	e, a := idleAgy(t)
	a.prompt(t, "hello")
	a.show(t, "queued", "alt+m to send immediately")
	tmuxtest.WaitFor(t, 8*time.Second, "the skip", func() bool { return strings.Contains(e.log(), "handoff "+a.pane+": skipped") })
	if n := a.pings(); n != 0 {
		t.Errorf("%d pings into a draft", n)
	}
}

// A client that shows the pane keeps no ping off.
func TestWarmAgyShown(t *testing.T) {
	t.Parallel()
	e, a := idleAgy(t)
	e.MustTmux(t, "select-window", "-t", a.pane)
	e.Attach(t, "proj-a", 120, 40)
	a.prompt(t, "hello")
	tmuxtest.WaitFor(t, 8*time.Second, "the ping", func() bool { return a.pings() >= 1 })
}

// read and send --wait give the last real answer, never a ping's.
func TestWarmAgyAnswers(t *testing.T) {
	t.Parallel()
	e, a := idleAgy(t)
	a.prompt(t, "hello")
	tmuxtest.WaitFor(t, 8*time.Second, "the ping", func() bool { return a.pings() >= 1 })
	tmuxtest.WaitFor(t, 8*time.Second, "the ping's end", func() bool { return strings.Contains(a.paneOpt(t, a.pane, "@agent_keep"), `"step":"done"`) })
	if out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "read", "agy-a"); code != 0 || strings.TrimSpace(out) != "reply: hello" {
		t.Errorf("read: exit %d, %q (%s), want reply: hello", code, out, stderr)
	}
	if out, stderr, code := e.tmuxAgentIn(t, e.pane, "", "send", "--wait", "agy-a", "next"); code != 0 || strings.TrimSpace(out) != "reply: next" {
		t.Errorf("send --wait: exit %d, %q (%s), want reply: next", code, out, stderr)
	}
}
