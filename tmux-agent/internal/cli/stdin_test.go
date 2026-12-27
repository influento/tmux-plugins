package cli_test

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/cli"
	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

// The commands that need a terminal use the stdin Main was given, not the
// process's own.
func TestMainUsesItsStdin(t *testing.T) {
	tmuxtest.Require(t, "tmux")
	const cols = 100
	sb := tmuxtest.NewSandbox(t)
	fzfArgs := filepath.Join(sb.Dir, "fzf-args")
	sb.Stub(t, "fzf", "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$@\" >'"+fzfArgs+"'\nexit 130\n")
	s := tmuxtest.StartIn(t, sb, tmuxtest.Options{Session: "proj-a"})
	s.Attach(t, "proj-a", cols, 30)
	s.InPane(t, s.Display(t, "proj-a:0.0", "#{pane_id}"))
	t.Setenv("PATH", sb.Bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	run := func(t *testing.T, stdin io.Reader, cmd string) (stderr string, code int) {
		t.Helper()
		out, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = out.Close() }()
		var errb bytes.Buffer
		code = cli.Main("test", []string{"tmux-agent", cmd}, stdin, out, &errb)
		return errb.String(), code
	}

	t.Run("resume takes its keys", func(t *testing.T) {
		if stderr, code := run(t, terminal(t, cols, "\x1b"), "resume"); code != 0 {
			t.Errorf("exit %d after Esc, want 0: %s", code, stderr)
		}
	})
	t.Run("pick takes its width", func(t *testing.T) {
		if stderr, code := run(t, terminal(t, cols, ""), "pick"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		args, err := os.ReadFile(fzfArgs)
		if err != nil {
			t.Fatal(err)
		}
		if want := "--header=" + ui.Header(attention.TreeView, cols-1) + "\n"; !strings.Contains(string(args), want) {
			t.Errorf("fzf's arguments lack %q:\n%s", want, args)
		}
	})
	for _, cmd := range []string{"dashboard", "resume"} {
		t.Run(cmd+" refuses a reader that is no file", func(t *testing.T) {
			stderr, code := run(t, strings.NewReader(""), cmd)
			if want := "tmux-agent " + cmd + ": stdin is no terminal\n"; code != 1 || stderr != want {
				t.Errorf("exit %d, stderr %q; want 1 and %q", code, stderr, want)
			}
		})
	}
}

// terminal is a terminal cols wide in which keys were typed.
func terminal(t *testing.T, cols uint16, keys string) *os.File {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Its close ends a read of the terminal that still waits.
	t.Cleanup(func() { _ = master.Close() })
	ioctl := func(req uintptr, arg unsafe.Pointer) {
		t.Helper()
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), req, uintptr(arg)); errno != 0 {
			t.Fatal(errno)
		}
	}
	var locked, number int32
	ioctl(syscall.TIOCSPTLCK, unsafe.Pointer(&locked))
	ioctl(syscall.TIOCGPTN, unsafe.Pointer(&number))
	ioctl(syscall.TIOCSWINSZ, unsafe.Pointer(&struct{ Row, Col, X, Y uint16 }{Row: 30, Col: cols}))
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	if _, err := master.WriteString(keys); err != nil {
		t.Fatal(err)
	}
	return tty
}
