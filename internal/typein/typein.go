// Package typein types a command into the shell that runs in a pane, and
// runs it once the shell shows the whole of it.
package typein

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/internal/cells"
	"github.com/influento/tmux-plugins/internal/foreground"
	"github.com/influento/tmux-plugins/internal/tmux"
)

// Timing of typing into a shell. One that just started can be slow: zsh
// echoes late, may drop what is typed while it starts, and a new pane
// reports "tmux" as its command until its shell runs.
const (
	typeTimeout  = 30 * time.Second       // all attempts
	typeAttempts = 4                      // tries before giving up
	promptQuiet  = 300 * time.Millisecond // a prompt is drawn and still
	anyQuiet     = 2 * time.Second        // still, but no prompt seen
	echoWait     = 2 * time.Second        // for typed text to show
	startWait    = 3 * time.Second        // for the command to start
	pollEvery    = 40 * time.Millisecond
)

var (
	errNotTyped = errors.New("the shell never showed the typed command")
	errControl  = errors.New("the command holds a newline or another control character")
)

// cursor is where the cursor stood at a shell prompt.
type cursor struct {
	x, y, history int
}

// Shell types text into the pane's shell and runs it, exactly once. shell
// is the default-shell. Enter is pressed only after the whole text shows on
// the prompt line, so a command whose text the shell dropped is typed again,
// never run twice. What the user left at the prompt is the caller's to clear.
func Shell(ctx context.Context, client *tmux.Client, pane, text, shell string) error {
	// The shell acts on a control character as it arrives: a newline runs
	// the text before it before the check below, and again on each retry.
	if strings.ContainsFunc(text, unicode.IsControl) {
		return errControl
	}
	ctx, cancel := context.WithTimeout(ctx, typeTimeout)
	defer cancel()
	for attempt := 1; ; attempt++ {
		at, err := waitPrompt(ctx, client, pane, shell)
		if err != nil {
			return err
		}
		// A pane the user scrolls (copy mode, or any other mode) takes
		// the keys in its mode: it leaves the mode first.
		if _, err := client.Run(ctx, "copy-mode", "-q", "-t", pane, ";", "send-keys", "-t", pane, "-l", "--", text); err != nil {
			return err
		}
		if echoed, ok := waitEcho(ctx, client, pane, at, text); ok {
			if _, err := client.Run(ctx, "send-keys", "-t", pane, "Enter"); err != nil {
				return err
			}
			waitStart(ctx, client, pane, shell, echoed)
			return nil
		}
		// Clear whatever part arrived before typing again.
		if _, err := client.Run(ctx, "send-keys", "-t", pane, "C-u"); err != nil {
			return err
		}
		if attempt == typeAttempts {
			return errNotTyped
		}
	}
}

// stateFormat is the pane's process and cursor, as parseState reads them.
const stateFormat = "#{pane_pid} #{cursor_x} #{cursor_y} #{history_size}"

func parseState(s string) (pid int, at cursor, err error) {
	f := strings.Fields(s)
	if len(f) != 4 {
		return 0, cursor{}, fmt.Errorf("display-message: unexpected output %q", s)
	}
	var n [4]int
	for i, field := range f {
		v, err := strconv.Atoi(field)
		if err != nil {
			return 0, cursor{}, fmt.Errorf("display-message: unexpected output %q: %w", s, err)
		}
		n[i] = v
	}
	return n[0], cursor{x: n[1], y: n[2], history: n[3]}, nil
}

// paneState reads the pane's process and cursor.
func paneState(ctx context.Context, client *tmux.Client, pane string) (pid int, at cursor, err error) {
	out, err := client.Display(ctx, pane, stateFormat)
	if err != nil {
		return 0, cursor{}, err
	}
	return parseState(out)
}

// paneInfo reads the pane's process and cursor, and the visible screen,
// in one call.
func paneInfo(ctx context.Context, client *tmux.Client, pane string) (pid int, at cursor, screen string, err error) {
	out, err := client.Run(ctx,
		"display-message", "-p", "-t", pane, stateFormat, ";",
		"capture-pane", "-p", "-t", pane)
	if err != nil {
		return 0, cursor{}, "", err
	}
	head, screen, _ := strings.Cut(out, "\n")
	pid, at, err = parseState(head)
	return pid, at, screen, err
}

// waitPrompt waits until a shell is in the pane's foreground and its
// screen has stopped changing with the cursor past column 0, as it is
// after a prompt is drawn; or, with no prompt to see, until the screen has
// been still for a while.
func waitPrompt(ctx context.Context, client *tmux.Client, pane, shell string) (cursor, error) {
	var (
		last  string
		since time.Time
	)
	for {
		pid, at, screen, err := paneInfo(ctx, client, pane)
		if err != nil {
			return cursor{}, err
		}
		now := time.Now()
		key := fmt.Sprintf("%d,%d\x00%s", at.x, at.y, screen)
		switch {
		case !foreground.IsShell("/proc", pid, shell):
			last = ""
		case key != last:
			last, since = key, now
		case at.x > 0 && now.Sub(since) >= promptQuiet, now.Sub(since) >= anyQuiet:
			return at, nil
		}
		if err := sleep(ctx, pollEvery); err != nil {
			return cursor{}, err
		}
	}
}

// waitEcho waits until the cursor has moved from where the prompt left it
// and text shows right before it, and returns the cursor there. Text
// elsewhere is not the shell's echo: the prompt can hold it, and zsh's
// suggestion, drawn after the cursor, can complete a text whose end the
// shell dropped. Lines that scrolled into the history are followed through
// #{history_size}.
func waitEcho(ctx context.Context, client *tmux.Client, pane string, at cursor, text string) (cursor, bool) {
	ctx, cancel := context.WithTimeout(ctx, echoWait)
	defer cancel()
	for {
		_, now, err := paneState(ctx, client, pane)
		if err != nil {
			return cursor{}, false
		}
		if now != at {
			before, err := beforeCursor(ctx, client, pane, at, now)
			if err == nil && strings.HasSuffix(before, text) {
				return now, true
			}
		}
		if sleep(ctx, pollEvery) != nil {
			return cursor{}, false
		}
	}
}

// beforeCursor is what the pane shows from the line of the prompt's cursor
// at up to the cursor now, its lines joined.
func beforeCursor(ctx context.Context, client *tmux.Client, pane string, at, now cursor) (string, error) {
	start := max(at.y-(now.history-at.history), -now.history)
	row := strconv.Itoa(now.y)
	out, err := client.Output(ctx, "capture-pane", "-p", "-J", "-t", pane, "-S", strconv.Itoa(start), "-E", row)
	if err != nil {
		return "", err
	}
	last, err := client.Output(ctx, "capture-pane", "-p", "-J", "-t", pane, "-S", row, "-E", row)
	if err != nil {
		return "", err
	}
	out, last = strings.ReplaceAll(out, "\n", ""), strings.ReplaceAll(last, "\n", "")
	above, ok := strings.CutSuffix(out, last)
	if !ok { // the screen changed between the two
		return "", nil
	}
	return above + cells.Cut(last, now.x), nil
}

// waitStart waits for the command to take the pane's foreground from the
// shell, so that the next save sees the program it started. A command that
// is over before a look sees it leaves the shell at its next prompt: a
// cursor past column 0, still, and not where it was when Enter was pressed.
func waitStart(ctx context.Context, client *tmux.Client, pane, shell string, echoed cursor) {
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	last, since := echoed, time.Now()
	for {
		pid, at, err := paneState(ctx, client, pane)
		if err != nil || !foreground.IsShell("/proc", pid, shell) {
			return
		}
		if at != last {
			last, since = at, time.Now()
		}
		if at != echoed && at.x > 0 && time.Since(since) >= promptQuiet {
			return
		}
		if sleep(ctx, pollEvery) != nil {
			return
		}
	}
}

// sleep waits d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
