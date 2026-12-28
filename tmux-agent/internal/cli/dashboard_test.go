package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/dashboard"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

// A plan's name in the Act lines is the agent's own: agy is `agy`
// everywhere, and Claude's plan is Claude.
func TestPlanNames(t *testing.T) {
	t.Parallel()
	a := &app{reg: Registry()}
	for _, c := range []struct{ agent, group, want string }{
		{"agy", "", "agy"},
		{"agy", "gemini", "Gemini"},
		{"agy", "3p", "agy Claude and GPT"},
		{"claude", "", "Claude"},
	} {
		if got := a.planName(c.agent, c.group); got != c.want {
			t.Errorf("planName(%q, %q) = %q; want %q", c.agent, c.group, got, c.want)
		}
	}
}

// The read behind a drawn dashboard prints nothing: the terminal is raw,
// on the alternate screen, and a line there lands in the drawing. Its
// errors go to the log.
func TestDashRereadPrintsNothing(t *testing.T) {
	t.Parallel()
	// A runtime folder below a file: the scan cannot make its lock.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HOME": t.TempDir(), "XDG_STATE_HOME": t.TempDir(), "XDG_RUNTIME_DIR": filepath.Join(file, "run")}
	var stdout, stderr bytes.Buffer
	a := newApp(&stdout, &stderr, func(k string) string { return env[k] })
	if _, err := a.dashReread(); err != nil {
		t.Fatalf("dashReread: %v", err)
	}
	if stdout.Len() > 0 || stderr.Len() > 0 {
		t.Errorf("dashReread printed stdout %q, stderr %q; want nothing", &stdout, &stderr)
	}
	log, err := os.ReadFile(a.logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "tokens scan: ") {
		t.Errorf("log %q; want the scan's error", log)
	}
}

func TestDashStatePress(t *testing.T) {
	t.Parallel()
	newState := func() *dashState {
		return &dashState{
			agents: []string{"", "claude", "agy"},
			pi:     1, // 7d
			ai:     0, // all
			view:   dashboard.View{Height: 10},
			hits: []dashboard.Hit{
				{Line: 2, From: 4, To: 8, Pick: "period 30d"},
				{Line: 2, From: 10, To: 16, Pick: "agent agy"},
				{Line: 2, From: 20, To: 25, Pick: "agent unknown"},
			},
		}
	}

	for _, quit := range []string{"q", "\x1b", "\x03"} {
		if s := newState(); !s.press(quit) {
			t.Errorf("press(%q) = false; want quit", quit)
		}
	}

	s := newState()
	if s.press("a") || s.ai != 1 {
		t.Fatalf("after first 'a': ai=%d; want 1", s.ai)
	}
	if s.press("a") || s.ai != 2 {
		t.Fatalf("after second 'a': ai=%d; want 2", s.ai)
	}
	if s.press("a") || s.ai != 0 {
		t.Fatalf("after wrap 'a': ai=%d; want 0", s.ai)
	}

	if s.press("1") || s.pi != 0 {
		t.Fatalf("after '1': pi=%d; want 0", s.pi)
	}
	if s.press("3") || s.pi != 2 {
		t.Fatalf("after '3': pi=%d; want 2", s.pi)
	}
	if s.press("7") || s.pi != 1 {
		t.Fatalf("after '7': pi=%d; want 1", s.pi)
	}

	// Scrolling: j/down, k/up, space/PgDn, PgUp, wheel down/up.
	s.press("j")
	s.press("\x1b[B")
	s.press("k")
	s.press("\x1b[A")
	if s.scroll != 0 {
		t.Fatalf("scroll after j/down/k/up = %d; want 0", s.scroll)
	}
	s.press(" ")
	if s.scroll != 9 {
		t.Fatalf("scroll after space = %d; want 9", s.scroll)
	}
	s.press("\x1b[5~")
	if s.scroll != 0 {
		t.Fatalf("scroll after PgUp = %d; want 0", s.scroll)
	}
	s.press("\x1b[<65;1;1M") // wheel down
	if s.scroll != wheelLines {
		t.Fatalf("scroll after wheel down = %d; want %d", s.scroll, wheelLines)
	}
	s.press("\x1b[<64;1;1M") // wheel up
	if s.scroll != 0 {
		t.Fatalf("scroll after wheel up = %d; want 0", s.scroll)
	}

	// Left click takes scroll offset into account (1-based SGR coords).
	s.scroll = 1
	// Screen row y=1 (1-based: 2) + scroll=1 => line 2; col x=5 (1-based: 6) hits "period 30d".
	s.press("\x1b[<0;6;2M")
	if s.pi != 2 {
		t.Errorf("after clicking 30d: pi=%d; want 2", s.pi)
	}
	// Col x=12 (1-based: 13) hits "agent agy".
	s.press("\x1b[<0;13;2M")
	if s.ai != 2 {
		t.Errorf("after clicking agy: ai=%d; want 2", s.ai)
	}
	// Unknown hit does not corrupt selection.
	s.press("\x1b[<0;22;2M")
	if s.ai != 2 {
		t.Errorf("after clicking unknown agent: ai=%d; want 2", s.ai)
	}
}

func TestDashStateDrainKeys(t *testing.T) {
	t.Parallel()
	// Queued scroll keys are drained in one batch and clamped.
	s := &dashState{
		agents: []string{"", "claude"},
		pi:     1,
		view:   dashboard.View{Height: 5},
		lines:  make([]string, 8),
	}
	keys := make(chan string, 8)
	keys <- "j"
	keys <- "j"
	keys <- "j"
	keys <- "j"
	if s.drainKeys("j", true, keys) {
		t.Fatal("drainKeys quit on scroll keys")
	}
	if s.scroll != 3 {
		t.Errorf("scroll = %d; want 3 (clamped to len(lines)-Height)", s.scroll)
	}

	// A period or agent change stops draining early so the next draw updates
	// hit targets before any queued key is applied.
	keys <- "q"
	if s.drainKeys("1", true, keys) {
		t.Fatal("drainKeys did not stop after period change")
	}
	if s.pi != 0 {
		t.Errorf("pi = %d; want 0", s.pi)
	}
	if len(keys) != 1 {
		t.Errorf("queued keys left = %d; want 1 ('q' left for after redraw)", len(keys))
	}

	// Closed channel quits.
	if !s.drainKeys("", false, keys) {
		t.Error("drainKeys on closed channel = false; want true")
	}
}

func TestDashStateDraw(t *testing.T) {
	t.Parallel()
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()

	s := &dashState{
		in:     tally.DashInput{Loc: time.UTC},
		agents: []string{"", "claude"},
		pi:     1,
		view:   dashboard.View{Agents: []string{"", "claude"}, Periods: []string{"24h", "7d", "30d"}, Loc: time.UTC},
		scroll: 999,
	}
	s.rebuild(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	s.draw(&term{out: out})

	if s.view.Width != 80 || s.view.Height != 24 {
		t.Errorf("view size = %dx%d; want 80x24 fallback", s.view.Width, s.view.Height)
	}
	if len(s.lines) == 0 {
		t.Fatal("draw produced no lines")
	}
	if s.scroll != max(0, len(s.lines)-s.view.Height) {
		t.Errorf("scroll = %d; want clamped %d", s.scroll, max(0, len(s.lines)-s.view.Height))
	}
	data, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "\x1b[H") || !strings.HasSuffix(string(data), "\x1b[J") {
		t.Errorf("drawn frame missing home/clear escapes: %q", data)
	}
}
