package cli

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"
)

// term is a raw-mode terminal on the alternate screen, with its key stream
// and resize and stop signals, until close.
type term struct {
	in, out *os.File
	saved   syscall.Termios
	keys    chan string
	resized chan os.Signal
	stop    chan os.Signal
}

func openTerm(stdin io.Reader, stdout io.Writer) (*term, error) {
	f, ok := stdout.(*os.File)
	if !ok {
		return nil, fmt.Errorf("stdout is no terminal")
	}
	in, ok := stdin.(*os.File)
	if !ok {
		return nil, fmt.Errorf("stdin is no terminal")
	}
	t := &term{in: in, out: f}
	if err := ioctl(in.Fd(), syscall.TCGETS, unsafe.Pointer(&t.saved)); err != nil {
		return nil, fmt.Errorf("stdin is no terminal: %w", err)
	}
	raw := t.saved
	raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG
	raw.Iflag &^= syscall.IXON | syscall.ICRNL
	raw.Cc[syscall.VMIN], raw.Cc[syscall.VTIME] = 1, 0
	if err := ioctl(in.Fd(), syscall.TCSETS, unsafe.Pointer(&raw)); err != nil {
		return nil, err
	}
	fmt.Fprint(f, "\x1b[?1049h\x1b[?25l"+mouseOn)
	t.keys = make(chan string, keysHeld)
	go t.readKeys(t.keys)
	t.resized = make(chan os.Signal, 1)
	signal.Notify(t.resized, syscall.SIGWINCH)
	t.stop = make(chan os.Signal, 1)
	signal.Notify(t.stop, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	return t, nil
}

func (t *term) close() {
	signal.Stop(t.resized)
	signal.Stop(t.stop)
	fmt.Fprint(t.out, mouseOff+"\x1b[?25h\x1b[?1049l")
	_ = ioctl(t.in.Fd(), syscall.TCSETS, unsafe.Pointer(&t.saved)) // best effort: the terminal goes on
}

func ioctl(fd uintptr, req uint, arg unsafe.Pointer) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(req), uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// size is the terminal's columns and rows.
func (t *term) size() (cols, rows int) {
	var ws struct{ Row, Col, X, Y uint16 }
	if ioctl(t.out.Fd(), syscall.TIOCGWINSZ, unsafe.Pointer(&ws)) != nil || ws.Col == 0 {
		return 80, 24
	}
	return int(ws.Col), int(ws.Row)
}

// draw writes the lines from the screen's top, in one write.
func (t *term) draw(lines []string) {
	_, _ = io.WriteString(t.out, "\x1b[H"+strings.Join(lines, "\r\n")+"\x1b[J") // a terminal that is gone ends the keys
}

// readKeys sends each key the terminal reads (an escape sequence is one)
// until it fails.
func (t *term) readKeys(out chan<- string) {
	defer close(out)
	buf := make([]byte, 64)
	rest := ""
	for {
		n, err := t.in.Read(buf)
		if err != nil {
			return
		}
		var keys []string
		keys, rest = splitKeys(rest+string(buf[:n]), n == len(buf))
		for _, k := range keys {
			out <- k
		}
	}
}

// keysHeld is how many keys can wait for a draw: more than a turn of the
// wheel gives.
const keysHeld = 64

// The terminal's mouse: the presses and the wheel, as SGR sequences
// (ESC [ < BUTTON ; COLUMN ; ROW M, a release ending in m).
const (
	mouseOn        = "\x1b[?1000h\x1b[?1006h"
	mouseOff       = "\x1b[?1006l\x1b[?1000l"
	mouseLeft      = 0
	mouseWheelUp   = 64
	mouseWheelDown = 65
)

// mouse reads a press from the key k: its button, and its column and row
// from 0.
func mouse(k string) (button, x, y int, ok bool) {
	rest, isPress := strings.CutPrefix(k, "\x1b[<")
	if !isPress || !strings.HasSuffix(rest, "M") {
		return 0, 0, 0, false
	}
	f := strings.Split(strings.TrimSuffix(rest, "M"), ";")
	if len(f) != 3 {
		return 0, 0, 0, false
	}
	var n [3]int
	for i, v := range f {
		var err error
		if n[i], err = strconv.Atoi(v); err != nil {
			return 0, 0, 0, false
		}
	}
	return n[0], n[1] - 1, n[2] - 1, true
}

// splitKeys splits what reads gave into keys, and the start of an escape
// sequence or of a character the next read ends: a held key, a turn of the
// wheel or keys typed meanwhile come in one read, and a read can end in a
// sequence. An escape sequence (ESC [ up to its final byte) is one key, and
// so is a character of several bytes; a lone ESC is one too, unless it ends
// a read that filled the buffer (full).
func splitKeys(in string, full bool) (keys []string, rest string) {
	for in != "" {
		var n int
		switch {
		case strings.HasPrefix(in, csi):
			if n = csiLen(in); n == 0 {
				return keys, in
			}
		case in == "\x1b" && full, !utf8.FullRuneInString(in):
			return keys, in
		default:
			_, n = utf8.DecodeRuneInString(in)
		}
		keys = append(keys, in[:n])
		in = in[n:]
	}
	return keys, ""
}

const csi = "\x1b["

// csiLen is the length of the CSI sequence in starts with, 0 when its end
// is still to come. After ESC [ come parameter and intermediate bytes
// (space to ?), then one final byte (@ to ~), whichever key it is: a
// sequence that waits for a final byte the code knows holds every later
// key back. Any other byte (a control character, the next ESC) is no part
// of a sequence, which ends before it.
func csiLen(in string) int {
	for i := len(csi); i < len(in); i++ {
		switch c := in[i]; {
		case c >= '@' && c <= '~':
			return i + 1
		case c < ' ' || c > '~':
			return i
		}
	}
	return 0
}
