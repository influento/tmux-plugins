package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"github.com/influento/tmux-plugins/tmux-revive/internal/revive"
)

// paint prints the pane's saved scrollback, then becomes the pane's shell
// as tmux would have started it: default-command through default-shell,
// or default-shell as a login shell.
func (a *app) paint(file string) error {
	pane := a.getenv("TMUX_PANE")
	if pane != "" {
		ctx, cancel := context.WithTimeout(context.Background(), placeWait)
		a.waitPlaced(ctx, pane)
		if f, ok := a.stdout.(interface{ Fd() uintptr }); ok {
			a.waitSized(ctx, pane, int(f.Fd()))
		}
		cancel()
	}
	if err := revive.Paint(a.stdout, file); err != nil {
		fmt.Fprintf(a.stderr, "tmux-revive paint: %v\n", err)
	}
	shell, command := "", ""
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	if v, ok, err := a.tmux.Option(ctx, "-g", "", "default-shell"); err == nil && ok {
		shell = v
	}
	if v, ok, err := a.tmux.Option(ctx, "-g", "", "default-command"); err == nil && ok {
		command = v
	}
	cancel()
	if pane != "" {
		clearCtx, clearCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = a.tmux.Run(clearCtx, "set-option", "-p", "-t", pane, revive.OptPainting, "0")
		clearCancel()
	}
	if shell == "" {
		shell = a.getenv("SHELL")
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	argv := []string{"-" + filepath.Base(shell)}
	if command != "" {
		argv = []string{filepath.Base(shell), "-c", command}
	}
	if err := a.exec(shell, argv); err != nil {
		// The shell could not start; any shell is better than a pane that
		// closes at once.
		if err2 := a.exec("/bin/sh", []string{"-sh"}); err2 != nil {
			return errors.Join(err, err2)
		}
	}
	return nil
}

// placeWait bounds how long paint waits for restore to place its pane and
// for tmux to give the terminal the pane's size.
const placeWait = 3 * time.Second

// waitPlaced waits until restore gives the pane its saved id, which it does
// after the window's layout: the pane has its final size then. A pane that
// restore splits off changes size right after it starts, and a shell that
// started at the old width marks its first prompt with zsh's "%".
func (a *app) waitPlaced(ctx context.Context, pane string) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		if _, ok, err := a.tmux.Option(ctx, "-p", pane, revive.OptPaneID); err != nil || ok {
			return // placed, or tmux cannot tell: paint now
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// waitSized waits until the terminal on fd has the pane's size. tmux sets
// a pane's terminal size a moment after a layout changes the pane, so a
// placed pane can still have the size it was split at.
func (a *app) waitSized(ctx context.Context, pane string, fd int) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		want, err := a.tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{pane_height} #{pane_width}")
		if err != nil {
			return // tmux cannot tell: paint now
		}
		rows, cols, err := termSize(fd)
		if err != nil || fmt.Sprintf("%d %d", rows, cols) == want {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// termSize returns the rows and columns of the terminal on fd.
func termSize(fd int) (rows, cols int, err error) {
	var ws struct{ Row, Col, X, Y uint16 }
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return 0, 0, fmt.Errorf("terminal size: %w", errno)
	}
	return int(ws.Row), int(ws.Col), nil
}
