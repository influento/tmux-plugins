package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// The pane under test prints these rows, then waits. The empty row and the
// short rows are what a flat offset got wrong: it assumed one cursor-right
// step per line break, which holds for neither mode-keys setting.
var jumpRows = []string{
	"alpha beta",
	"",
	"zeta foo one",
	"  foo two",
	"éx foo", // a combining mark shares the cell of its base letter
	"宽 foo",   // a wide rune takes two screen columns
}

const jumpScript = `printf '%b\n' 'alpha beta' '' 'zeta foo one' '  foo two' 'e\0314\0201x foo' '宽 foo'; exec cat`

// startJumpPane runs jumpScript in a private server and points this process's
// tmux calls at its pane.
func startJumpPane(t *testing.T, modeKeys string) *tmuxtest.Server {
	t.Helper()
	srv := tmuxtest.Start(t, tmuxtest.Options{
		Config:  tmuxtest.DefaultConfig + "set -g mode-keys " + modeKeys + "\n",
		Command: jumpScript,
		Width:   80, Height: 20,
	})
	srv.WaitForContent(t, "main", "宽 foo")
	srv.InPane(t, srv.Display(t, "main", "#{pane_id}"))
	return srv
}

// jumpTargets are (rune column, row, screen column) of each "foo" and of a
// few other cells; the screen column differs from the rune column only on the
// wide-rune row and the combining-mark row.
var jumpTargets = []struct{ x, y, col int }{
	{0, 0, 0},
	{6, 0, 6},
	{5, 2, 5},
	{2, 3, 2},
	{4, 4, 3},
	{2, 5, 3},
}

func TestJumpLandsOnTarget(t *testing.T) {
	for _, mode := range []string{"vi", "emacs"} {
		t.Run(mode, func(t *testing.T) {
			srv := startJumpPane(t, mode)
			for _, tc := range jumpTargets {
				ps, err := capturePaneState()
				if err != nil {
					t.Fatal(err)
				}
				content, err := captureContent(ps)
				if err != nil {
					t.Fatal(err)
				}
				if err := jumpToPosition(ps, content, tc.x, tc.y); err != nil {
					t.Fatal(err)
				}
				got := srv.Display(t, ps.PaneID, "#{pane_in_mode} #{copy_cursor_x},#{copy_cursor_y}")
				if want := fmt.Sprintf("1 %d,%d", tc.col, tc.y); got != want {
					t.Errorf("jump to rune %d of row %d %q: copy mode and cursor = %q, want %q",
						tc.x, tc.y, jumpRows[tc.y], got, want)
				}
				srv.MustTmux(t, "send-keys", "-X", "-t", ps.PaneID, "cancel")
			}
		})
	}
}

// A single match jumps without the overlay, so the whole search path runs
// without an attached client.
func TestSingleMatchJumps(t *testing.T) {
	srv := startJumpPane(t, "vi")
	paneID := srv.Display(t, "main", "#{pane_id}")
	srv.MustTmux(t, "set-option", "-p", "-t", paneID, optQuery, "two")
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if got := srv.Display(t, "main", "#{copy_cursor_x},#{copy_cursor_y}"); got != "6,3" {
		t.Errorf("cursor = %s, want 6,3 (the 't' of \"two\")", got)
	}
	if _, err := srv.Tmux("show-options", "-pv", "-t", paneID, optQuery); err == nil {
		t.Error("the query option is still set after the run")
	}
}

// The debug log names the search text as the query: it is a char or a word.
func TestDebugLogNamesQuery(t *testing.T) {
	t.Parallel()
	srv := tmuxtest.Start(t, tmuxtest.Options{
		Command: jumpScript,
		Width:   80, Height: 20,
	})
	srv.WaitForContent(t, "main", "宽 foo")
	paneID := srv.Display(t, "main", "#{pane_id}")
	srv.MustTmux(t, "set-option", "-p", "-t", paneID, optQuery, "two")

	logPath := filepath.Join(t.TempDir(), "debug.log")
	cmd := exec.CommandContext(t.Context(), filepath.Join(filepath.Dir(buildWarp(t)), "tmux-warp"))
	cmd.Env = srv.PaneEnv(t, paneID,
		"TMUX_WARP_DEBUG=1", "TMUX_WARP_LOG="+logPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tmux-warp: %v\n%s", err, out)
	}
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := `query="two" matches=1`; !strings.Contains(string(got), want) {
		t.Errorf("debug log has no %q:\n%s", want, got)
	}
}

// buildWarp builds the binary next to a copy of the wrapper, as installs
// place them.
func buildWarp(t *testing.T) string {
	t.Helper()
	tmuxtest.Require(t, "go")
	dir := t.TempDir()
	bin := filepath.Join(dir, "tmux-warp")
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	wrapper, err := os.ReadFile("tmux-warp.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh := filepath.Join(dir, "tmux-warp.sh")
	if err := os.WriteFile(sh, wrapper, 0o755); err != nil {
		t.Fatal(err)
	}
	return sh
}

// stubWarp puts a copy of the wrapper next to a stand-in for the binary that
// only writes its process id to the file ran.
func stubWarp(t *testing.T) (sh, ran string) {
	t.Helper()
	dir := t.TempDir()
	ran = filepath.Join(dir, "ran")
	stub := fmt.Sprintf("#!/bin/sh\necho $$ >'%s'\n", ran)
	if err := os.WriteFile(filepath.Join(dir, "tmux-warp"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	wrapper, err := os.ReadFile("tmux-warp.sh")
	if err != nil {
		t.Fatal(err)
	}
	sh = filepath.Join(dir, "tmux-warp.sh")
	if err := os.WriteFile(sh, wrapper, 0o755); err != nil {
		t.Fatal(err)
	}
	return sh, ran
}

// Esc at the query prompt ends the wrapper without the binary: the binary
// would wait out inputTimeout for a query that never comes, and hold a
// foreground binding's client meanwhile.
func TestCancelledQueryStartsNoBinary(t *testing.T) {
	t.Parallel()
	sh, ran := stubWarp(t)
	srv := tmuxtest.Start(t, tmuxtest.Options{Command: "exec cat", Width: 80, Height: 20})
	// The second command runs once the wrapper has ended.
	srv.MustTmux(t, "bind-key", "s", fmt.Sprintf("run-shell '%s' ; set-option -g @warp_ended 1", sh))
	c := srv.Attach(t, "main", 80, 20)

	c.Type(t, "\x02s")
	tmuxtest.WaitFor(t, 5*time.Second, "the query prompt", func() bool {
		return strings.Contains(c.Output(), "warp:")
	})
	c.Type(t, "\x1b") // Esc cancels command-prompt
	tmuxtest.WaitFor(t, 5*time.Second, "the wrapper's end", func() bool {
		_, err := srv.Tmux("show-options", "-gv", "@warp_ended")
		return err == nil
	})
	if pid, err := os.ReadFile(ran); err == nil {
		t.Errorf("the binary ran (pid %s) after a cancelled query prompt", strings.TrimSpace(string(pid)))
	}
}

// The wrapper becomes the binary: no bash stays behind it while it runs.
func TestWrapperExecsBinary(t *testing.T) {
	t.Parallel()
	sh, ran := stubWarp(t)
	srv := tmuxtest.Start(t, tmuxtest.Options{Command: "exec cat", Width: 80, Height: 20})
	c := srv.Attach(t, "main", 80, 20)

	cmd := exec.CommandContext(t.Context(), sh)
	cmd.Env = srv.PaneEnv(t, srv.Display(t, "main", "#{pane_id}"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitFor(t, 5*time.Second, "the query prompt", func() bool {
		return strings.Contains(c.Output(), "warp:")
	})
	c.Type(t, "foo\r")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wrapper: %v", err)
	}
	got, err := os.ReadFile(ran)
	if err != nil {
		t.Fatalf("the binary did not run after a submitted query: %v", err)
	}
	if want := fmt.Sprint(cmd.Process.Pid); strings.TrimSpace(string(got)) != want {
		t.Errorf("binary's pid = %s, want the wrapper's own, %s", strings.TrimSpace(string(got)), want)
	}
}

// The key binding works in the foreground and with run-shell -b on the tmux
// this repo targets: the query prompt, the labels and the label prompt all
// reach the client either way.
func TestBindingModes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	sh := buildWarp(t)
	for _, flag := range []string{"", "-b"} {
		name := "foreground"
		if flag != "" {
			name = "background"
		}
		t.Run(name, func(t *testing.T) {
			srv := tmuxtest.Start(t, tmuxtest.Options{Command: jumpScript, Width: 80, Height: 20})
			srv.WaitForContent(t, "main", "宽 foo")
			bind := []string{"bind-key", "s", "run-shell"}
			if flag != "" {
				bind = append(bind, flag)
			}
			srv.MustTmux(t, append(bind, sh)...)
			c := srv.Attach(t, "main", 80, 20)

			c.Type(t, "\x02s") // prefix (C-b), then s
			tmuxtest.WaitFor(t, 5*time.Second, "the query prompt", func() bool {
				return strings.Contains(c.Output(), "warp:")
			})
			c.Type(t, "foo\r")
			tmuxtest.WaitFor(t, 5*time.Second, "the label prompt", func() bool {
				return strings.Contains(c.Output(), "label:")
			})
			// Labels go to the nearest match first; the cursor sits on the
			// last row, so the first label is the bottom "foo".
			label := firstLabel(t, srv, "main")
			c.Type(t, label)
			// The jump enters copy mode first and moves the cursor after,
			// so wait for the position, not for the mode.
			var got string
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				got, _ = srv.Tmux("display-message", "-p", "-t", "main",
					"#{pane_in_mode} #{copy_cursor_x},#{copy_cursor_y}")
				if got == "1 3,5" {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if got != "1 3,5" {
				t.Errorf("after label %q: copy mode and cursor = %q, want \"1 3,5\"", label, got)
			}
		})
	}
}

// firstLabel returns the label the overlay painted on the last "foo" row.
func firstLabel(t *testing.T, srv *tmuxtest.Server, target string) string {
	t.Helper()
	var label string
	tmuxtest.WaitFor(t, 5*time.Second, "labels on the pane", func() bool {
		out, err := srv.Tmux("capture-pane", "-p", "-t", target)
		if err != nil {
			return false
		}
		rows := strings.Split(out, "\n")
		if len(rows) < 6 || !strings.HasPrefix(rows[5], "宽 ") {
			return false
		}
		rest := []rune(strings.TrimPrefix(rows[5], "宽 "))
		if len(rest) == 0 || strings.HasPrefix(string(rest), "foo") {
			return false
		}
		label = string(rest[0])
		return true
	})
	return label
}

// altScript draws rows on the alternate screen, then puts its terminal in
// raw mode without output processing, as full-screen programs such as vim
// do, and waits.
const altScript = `printf '\033[?1049h\033[H'; printf 'one foo\r\ntwo foo\r\nthree'; stty raw -echo -opost; exec sleep 3600`

// Warp over a full-screen program puts that program's screen back as it was
// when no label is picked.
func TestAltScreenComesBack(t *testing.T) {
	sh := buildWarp(t)
	srv := tmuxtest.Start(t, tmuxtest.Options{Command: altScript, Width: 80, Height: 20})
	srv.WaitForContent(t, "main", "three")
	tmuxtest.WaitFor(t, 5*time.Second, "raw mode", func() bool {
		return srv.Display(t, "main", "#{pane_current_command}") == "sleep"
	})
	srv.MustTmux(t, "bind-key", "s", "run-shell", sh)
	c := srv.Attach(t, "main", 80, 20)
	// After the attach: the status line takes a row from the pane.
	before := srv.MustTmux(t, "capture-pane", "-p", "-t", "main")

	c.Type(t, "\x02s")
	tmuxtest.WaitFor(t, 5*time.Second, "the query prompt", func() bool {
		return strings.Contains(c.Output(), "warp:")
	})
	c.Type(t, "foo\r")
	tmuxtest.WaitFor(t, 5*time.Second, "the label prompt", func() bool {
		return strings.Contains(c.Output(), "label:")
	})
	c.Type(t, "x") // no label: two matches are labelled j and f

	var got string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got = srv.MustTmux(t, "capture-pane", "-p", "-t", "main"); got == before {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("screen after warp:\n%q\nwant:\n%q", got, before)
}

// altBottomRowScript draws on the alternate screen including text on the
// bottom row (row 19 of a 20-row window with a 1-row status bar), as
// full-screen programs with a status line do.
const altBottomRowScript = `printf '\033[?1049h\033[Hone foo\r\ntwo foo\r\nthree\033[19;1Hbottom status'; stty raw -echo -opost; exec sleep 3600`

// Restoring an alternate screen whose bottom row has text must home the cursor
// after clearing; otherwise savedScreen starts after the bottom row's text
// instead of at (1,1) and shifts the first line right.
func TestAltScreenBottomRowComesBack(t *testing.T) {
	sh := buildWarp(t)
	srv := tmuxtest.Start(t, tmuxtest.Options{Command: altBottomRowScript, Width: 80, Height: 20})
	srv.WaitForContent(t, "main", "bottom status")
	tmuxtest.WaitFor(t, 5*time.Second, "raw mode", func() bool {
		return srv.Display(t, "main", "#{pane_current_command}") == "sleep"
	})
	srv.MustTmux(t, "bind-key", "s", "run-shell", sh)
	c := srv.Attach(t, "main", 80, 20)
	before := srv.MustTmux(t, "capture-pane", "-p", "-t", "main")

	c.Type(t, "\x02s")
	tmuxtest.WaitFor(t, 5*time.Second, "the query prompt", func() bool {
		return strings.Contains(c.Output(), "warp:")
	})
	c.Type(t, "foo\r")
	tmuxtest.WaitFor(t, 5*time.Second, "the label prompt", func() bool {
		return strings.Contains(c.Output(), "label:")
	})
	c.Type(t, "x") // no label: two matches are labelled j and f

	var got string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got = srv.MustTmux(t, "capture-pane", "-p", "-t", "main"); got == before {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("screen after warp:\n%q\nwant:\n%q", got, before)
}

// Pressing Esc at the label prompt exits command-prompt without setting
// @warp_label; warp must restore the screen immediately instead of waiting out
// inputTimeout (10s).
func TestCancelLabelPromptRestoresImmediately(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	sh := buildWarp(t)
	srv := tmuxtest.Start(t, tmuxtest.Options{Command: altScript, Width: 80, Height: 20})
	srv.WaitForContent(t, "main", "three")
	tmuxtest.WaitFor(t, 5*time.Second, "raw mode", func() bool {
		return srv.Display(t, "main", "#{pane_current_command}") == "sleep"
	})
	srv.MustTmux(t, "bind-key", "s", "run-shell", sh)
	c := srv.Attach(t, "main", 80, 20)
	before := srv.MustTmux(t, "capture-pane", "-p", "-t", "main")

	c.Type(t, "\x02s")
	tmuxtest.WaitFor(t, 5*time.Second, "the query prompt", func() bool {
		return strings.Contains(c.Output(), "warp:")
	})
	c.Type(t, "foo\r")
	tmuxtest.WaitFor(t, 5*time.Second, "the label prompt", func() bool {
		return strings.Contains(c.Output(), "label:")
	})

	start := time.Now()
	c.Type(t, "\x1b") // Esc cancels command-prompt

	var got string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got = srv.MustTmux(t, "capture-pane", "-p", "-t", "main"); got == before {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("screen after Esc cancel (waited %v):\n%q\nwant:\n%q", time.Since(start), got, before)
}

// command-prompt substitutes %1 anywhere in its template. Running the wrapper
// and label prompt in pane %1 verifies that neither template embeds a pane ID
// that %1 substitution would corrupt.
func TestWarpInPercentOnePane(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	sh := buildWarp(t)
	srv := tmuxtest.Start(t, tmuxtest.Options{Command: "exec cat", Width: 80, Height: 20})
	paneID := srv.MustTmux(t, "new-window", "-P", "-F", "#{pane_id}", "-t", "main", jumpScript)
	if paneID != "%1" {
		t.Fatalf("new-window pane_id = %q, want %%1", paneID)
	}
	srv.WaitForContent(t, paneID, "宽 foo")
	srv.MustTmux(t, "bind-key", "s", "run-shell", sh)
	c := srv.Attach(t, "main", 80, 20)

	c.Type(t, "\x02s")
	tmuxtest.WaitFor(t, 5*time.Second, "the query prompt", func() bool {
		return strings.Contains(c.Output(), "warp:")
	})
	c.Type(t, "foo\r")
	tmuxtest.WaitFor(t, 5*time.Second, "the label prompt", func() bool {
		return strings.Contains(c.Output(), "label:")
	})
	label := firstLabel(t, srv, paneID)
	c.Type(t, label)

	var got string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, _ = srv.Tmux("display-message", "-p", "-t", paneID,
			"#{pane_in_mode} #{copy_cursor_x},#{copy_cursor_y}")
		if got == "1 3,5" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got != "1 3,5" {
		t.Errorf("in pane %s after label %q: copy mode and cursor = %q, want \"1 3,5\"", paneID, label, got)
	}
}

// Pane-scoped options keep concurrent runs on different panes of the same
// server from overwriting each other's @warp_query.
func TestPaneScopedQueryIsolation(t *testing.T) {
	srv := startJumpPane(t, "vi")
	paneA := srv.Display(t, "main", "#{pane_id}")
	paneB := srv.MustTmux(t, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", paneA, jumpScript)
	srv.WaitForContent(t, paneB, "宽 foo")

	srv.MustTmux(t, "set-option", "-p", "-t", paneA, optQuery, "one")
	srv.MustTmux(t, "set-option", "-p", "-t", paneB, optQuery, "two")

	srv.InPane(t, paneA)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if got := srv.Display(t, paneA, "#{copy_cursor_x},#{copy_cursor_y}"); got != "9,2" {
		t.Errorf("paneA cursor = %s, want 9,2 (the 'o' of \"one\")", got)
	}
	if got, err := srv.Tmux("show-options", "-pv", "-t", paneB, optQuery); err != nil || got != "two" {
		t.Fatalf("paneB %s after paneA run = %q, %v; want \"two\"", optQuery, got, err)
	}

	srv.MustTmux(t, "select-pane", "-t", paneB)
	srv.InPane(t, paneB)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if got := srv.Display(t, paneB, "#{copy_cursor_x},#{copy_cursor_y}"); got != "6,3" {
		t.Errorf("paneB cursor = %s, want 6,3 (the 't' of \"two\")", got)
	}
}

// promptChar cancels and reaps its child command-prompt when ctx expires, and
// readOptionValue stops immediately when done closes.
func TestPromptCharTimeoutAndDone(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	srv := startJumpPane(t, "vi")
	paneID := srv.Display(t, "main", "#{pane_id}")
	_ = srv.Attach(t, "main", 80, 20)

	// Timeout cancels the child command-prompt and returns ok=false without error.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	ch, ok, err := promptChar(ctx, paneID, "label:")
	if err != nil || ok || ch != 0 {
		t.Fatalf("promptChar on timeout = %q, %v, %v; want 0, false, nil", ch, ok, err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("promptChar timeout took %v, want ~200ms", elapsed)
	}

	// readOptionValue with an already-closed done channel does one final read:
	// returns ok=false immediately when unset, and ok=true when set.
	closed := make(chan struct{})
	close(closed)

	longCtx, longCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer longCancel()
	if v, ok, err := readOptionValue(longCtx, paneID, optLabel, closed); err != nil || ok || v != "" {
		t.Fatalf("readOptionValue(closed, unset) = %q, %v, %v; want \"\", false, nil", v, ok, err)
	}

	srv.MustTmux(t, "set-option", "-p", "-t", paneID, optLabel, "j")
	if v, ok, err := readOptionValue(longCtx, paneID, optLabel, closed); err != nil || !ok || v != "j" {
		t.Fatalf("readOptionValue(closed, set) = %q, %v, %v; want \"j\", true, nil", v, ok, err)
	}
}

// When invoked from copy mode, capturePaneState records copy_cursor_x/y and
// pickLabel ranks the shortest label from the copy cursor rather than the
// underlying program cursor.
func TestCopyModeRanksFromCopyCursor(t *testing.T) {
	srv := startJumpPane(t, "vi")
	paneID := srv.Display(t, "main", "#{pane_id}")

	// Enter copy mode and move the copy cursor to top-left (0,0), while the
	// underlying program cursor remains below row 5 ("宽 foo").
	srv.MustTmux(t, "copy-mode", "-t", paneID)
	srv.MustTmux(t, "send-keys", "-X", "-t", paneID, "top-line")
	srv.MustTmux(t, "send-keys", "-X", "-t", paneID, "start-of-line")

	ps, err := capturePaneState()
	if err != nil {
		t.Fatal(err)
	}
	if !ps.InCopyMode || !ps.HasCopyCursor {
		t.Fatalf("InCopyMode=%v HasCopyCursor=%v, want true, true", ps.InCopyMode, ps.HasCopyCursor)
	}
	if ps.CopyCursorX != 0 || ps.CopyCursorY != 0 {
		t.Fatalf("copy cursor = (%d,%d), want (0,0)", ps.CopyCursorX, ps.CopyCursorY)
	}
	if ps.CursorY <= 5 {
		t.Fatalf("program CursorY = %d, want > 5 so it differs from copy cursor", ps.CursorY)
	}

	content, err := captureContent(ps)
	if err != nil {
		t.Fatal(err)
	}
	positions := FindMatches(content, "foo")
	r, _ := fileRenderer(t)
	got, err := pickLabel(r, ps, content, "foo", positions, typedKeys(string(labelKeys[0]), nil))
	if err != nil {
		t.Fatalf("pickLabel: %v", err)
	}
	// Nearest "foo" to (0,0) is row 3 col 2 ("  foo two", dist=sqrt(13));
	// nearest to the program cursor (0,6) would be row 5 col 2 ("宽 foo").
	want := Position{Row: 3, Col: 2}
	if got == nil || got.Pos != want {
		t.Errorf("first label picked %+v, want %+v", got, want)
	}
}

// Typing ', " or \ at the label prompt must not break the command-prompt
// template: promptChar returns the typed byte immediately.
// Serial: startJumpPane calls InPane, which modifies process-wide TMUX env.
func TestPromptCharQuotes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	srv := startJumpPane(t, "vi")
	paneID := srv.Display(t, "main", "#{pane_id}")
	c := srv.Attach(t, "main", 80, 20)

	for i, want := range []byte{'\'', '"', '\\'} {
		prompt := fmt.Sprintf("q%d:", i)
		type result struct {
			ch  byte
			ok  bool
			err error
		}
		resCh := make(chan result, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		go func() {
			ch, ok, err := promptChar(ctx, paneID, prompt)
			resCh <- result{ch, ok, err}
		}()

		tmuxtest.WaitFor(t, 5*time.Second, "label prompt "+prompt, func() bool {
			return strings.Contains(c.Output(), prompt)
		})
		c.Type(t, string(want))

		res := <-resCh
		cancel()
		if res.err != nil || !res.ok || res.ch != want {
			t.Errorf("promptChar(%q) = %q, %v, %v; want %q, true, nil", want, res.ch, res.ok, res.err, want)
		}
	}
}

// Queries containing quotes and tmux specials (', ", \, $, ;) are stored
// literally by tmux-warp.sh's %%% template and jump to the matching text.
func TestQueryPromptQuotes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	sh := buildWarp(t)
	script := `printf '%s\n' "say it's ok" 'a"b\c$d;e' 'ready'; exec cat`
	srv := tmuxtest.Start(t, tmuxtest.Options{Command: script, Width: 80, Height: 20})
	srv.WaitForContent(t, "main", "ready")
	srv.MustTmux(t, "bind-key", "s", "run-shell", sh)
	c := srv.Attach(t, "main", 80, 20)

	cases := []struct {
		query string
		want  string
	}{
		{"it's", "1 4,0"},
		{`a"b\c$d;e`, "1 0,1"},
	}
	for _, tc := range cases {
		before := strings.Count(c.Output(), "warp:")
		c.Type(t, "\x02s")
		tmuxtest.WaitFor(t, 5*time.Second, "the query prompt", func() bool {
			return strings.Count(c.Output(), "warp:") > before
		})
		c.Type(t, tc.query+"\r")

		var got string
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			got, _ = srv.Tmux("display-message", "-p", "-t", "main",
				"#{pane_in_mode} #{copy_cursor_x},#{copy_cursor_y}")
			if got == tc.want {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if got != tc.want {
			t.Errorf("query %q: copy mode and cursor = %q, want %q", tc.query, got, tc.want)
		}
		srv.MustTmux(t, "send-keys", "-X", "-t", "main", "cancel")
	}
}

// Joined emoji sequences (ZWJ, skin-tone modifiers, flag pairs) and their
// tmux 3.8a boundaries (unmerged skin-tone bases, non-emoji ZWJ targets,
// 32-byte cell cap, visible Cf runes) must land on the target in copy mode.
func TestJumpLandsOnJoinedEmoji(t *testing.T) {
	t.Parallel()
	cases := []struct {
		text    string
		wantCol int
	}{
		{"👩‍💻 foo", 3},
		{"👨‍👩‍👧 foo", 3},
		{"👋🏽 foo", 3},
		{"👩🏽‍💻 foo", 3},
		{"🇺🇸 foo", 3},
		{"✌🏽 foo", 5},
		{"🙂‍↔️ foo", 3},
		{"👩🏽‍❤️‍💋‍👨🏿 foo", 5},
		{"a\u00adb foo", 4},
	}
	var b strings.Builder
	b.WriteString("printf '%s\\n'")
	for _, tc := range cases {
		fmt.Fprintf(&b, " '%s'", tc.text)
	}
	b.WriteString("; exec cat")

	srv := tmuxtest.Start(t, tmuxtest.Options{
		Command: b.String(),
		Width:   80, Height: 20,
	})
	srv.WaitForContent(t, "main", "a\u00adb foo")
	paneID := srv.Display(t, "main", "#{pane_id}")

	content := strings.Split(strings.TrimSuffix(srv.MustTmux(t, "capture-pane", "-p", "-t", paneID), "\n"), "\n")
	ps := &PaneState{PaneID: paneID}
	matches := FindMatches(content, "foo")
	if len(matches) != len(cases) {
		t.Fatalf("FindMatches(foo) = %d matches, want %d\ncontent: %q", len(matches), len(cases), content)
	}
	for row, pos := range matches {
		down, right := jumpSteps(content, pos.Col, pos.Row)
		srv.MustTmux(t, jumpArgs(ps.PaneID, ps.ScrollPosition, down, right)...)
		got := srv.Display(t, paneID, "#{pane_in_mode} #{copy_cursor_x},#{copy_cursor_y}")
		if want := fmt.Sprintf("1 %d,%d", cases[row].wantCol, row); got != want {
			t.Errorf("row %d %q (rune col %d): copy mode and cursor = %q, want %q",
				row, content[row], pos.Col, got, want)
		}
		srv.MustTmux(t, "send-keys", "-X", "-t", paneID, "cancel")
	}
}
