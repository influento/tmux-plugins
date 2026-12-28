package revive

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/tmux"
)

// Capture saves the scrollback of every pane that has an id (a save gives
// it one), one file per pane, replaced each time and kept out of the
// snapshots. It takes the save lock so it never runs against a
// half-restored server or races with a save assigning pane ids. A restored
// pane whose paint has not finished carries OptPainting ("1"): Capture
// keeps its id in live so its scrollback file is not pruned, and skips
// overwriting it until paint sets the option to "0". A pane showing a
// full-screen program (the alternate screen) saves what the program
// covers, not the program's screen: that is not scrollback, and restore
// starts the program again anyway. Files of panes that are neither live
// nor in a kept snapshot go.
func (r *Reviver) Capture(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	unlock, err := lockfile.Lock(ctx, r.lockPath("save"))
	if err != nil {
		return err
	}
	defer unlock()
	lines, _ := r.intOption(ctx, OptScrollbackLines, DefaultScrollbackLines)
	if lines == 0 {
		return nil
	}
	out, err := r.Tmux.Output(ctx, "list-panes", "-a", "-F", strings.Join([]string{
		"#{pane_id}", "#{" + OptPaneID + "}", "#{alternate_on}", "#{cursor_y}", "#{history_size}", "#{" + OptReady + "}",
		"#{alternate_saved_y}", "#{" + OptPainting + "}",
	}, sep))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if errors.Is(noServer(err), errNoServer) {
			return nil
		}
		return err
	}
	rows := outLines(out)
	if len(rows) == 0 {
		return nil
	}
	live := map[string]bool{}
	var errs []error
	var changed bool
	for _, line := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := strings.Split(line, sep)
		if len(f) != 8 {
			continue
		}
		if f[5] != "1" {
			return nil // not restored yet: its panes have no ids worth keeping
		}
		if f[1] == "" {
			continue
		}
		live[f[1]] = true
		if f[7] == "1" {
			continue // paint has not finished printing the saved scrollback
		}
		var text string
		var err error
		if f[2] == "1" {
			text, err = r.captureCovered(ctx, f[0], lines, atoi(f[4]), atoi(f[6]))
		} else if y := atoi(f[3]); y > 0 || atoi(f[4]) > 0 {
			// Up to the line above the cursor: the cursor's line is the
			// prompt, and the restored shell draws a new one. With the cursor
			// on the top line and no history there is nothing above it, and
			// tmux would read -E -1 as the top line itself.
			text, err = r.Tmux.Output(ctx, "capture-pane", "-p", "-e", "-J", "-t", f[0],
				"-S", "-"+strconv.Itoa(lines), "-E", strconv.Itoa(y-1))
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if isCaptureGone(err) {
				continue // the pane closed, or left the alternate screen, since list-panes
			}
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) && errors.Is(noServer(err), errNoServer) {
				return err
			}
			errs = append(errs, err)
			continue
		}
		wrote, err := r.Store.WriteScrollback(f[1], cleanScrollback(text))
		if err != nil {
			errs = append(errs, err)
		}
		changed = changed || wrote
	}
	if changed {
		errs = append(errs, r.Store.SyncScrollback())
	}
	errs = append(errs, r.Store.PruneScrollback(live))
	return errors.Join(errs...)
}

// isCaptureGone reports whether err from capture-pane means only that the
// pane closed, or left the alternate screen, since list-panes.
func isCaptureGone(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	te, ok := errors.AsType[*tmux.Error](err)
	if !ok {
		return false
	}
	return strings.Contains(te.Stderr, "can't find") ||
		strings.Contains(te.Stderr, "no alternate screen")
}

// captureCovered captures what a full-screen program covers in pane, which
// is on the alternate screen: the history, then the screen as it was when
// the program started, up to the line above its cursor (savedY). The
// program draws its own screen again when it starts.
func (r *Reviver) captureCovered(ctx context.Context, pane string, lines, history, savedY int) (string, error) {
	var text string
	if history > 0 {
		h, err := r.Tmux.Output(ctx, "capture-pane", "-p", "-e", "-J", "-t", pane,
			"-S", "-"+strconv.Itoa(lines), "-E", "-1")
		if err != nil {
			return "", err
		}
		text = h + "\n"
	}
	if savedY > 0 {
		saved, err := r.Tmux.Output(ctx, "capture-pane", "-p", "-e", "-J", "-a", "-t", pane,
			"-S", "0", "-E", strconv.Itoa(savedY-1))
		if err != nil {
			return "", err
		}
		text += saved
	}
	return text, nil
}

// cleanScrollback drops trailing blanks on each line and the empty lines
// at the end.
func cleanScrollback(text string) []byte {
	ls := strings.Split(text, "\n")
	for i, l := range ls {
		ls[i] = strings.TrimRight(l, " ")
	}
	for len(ls) > 0 && ls[len(ls)-1] == "" {
		ls = ls[:len(ls)-1]
	}
	if len(ls) == 0 {
		return nil
	}
	return []byte(strings.Join(ls, "\n") + "\n")
}

// Paint prints a pane's saved scrollback, then resets the colours, so the
// shell that starts next draws its prompt below it. A missing file prints
// nothing.
func Paint(w io.Writer, path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := w.Write(b); err != nil {
		return err
	}
	_, err = io.WriteString(w, "\x1b[0m")
	return err
}
