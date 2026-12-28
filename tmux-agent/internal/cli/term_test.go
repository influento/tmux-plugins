package cli

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// A key sequence that one read cuts is one key, once the next read gives
// its end; a lone ESC is the Esc key, unless a read that filled the buffer
// ends with it.
func TestSplitKeysAcrossReads(t *testing.T) {
	t.Parallel()
	const wheel = "\x1b[<65;50;20M"
	keys, rest := splitKeys("j"+wheel[:7], true)
	keys2, rest2 := splitKeys(rest+wheel[7:]+"q", false)
	if got := append(keys, keys2...); !slices.Equal(got, []string{"j", wheel, "q"}) || rest2 != "" {
		t.Errorf("keys %q, left %q; want j, the wheel, q and nothing left", got, rest2)
	}
	if keys, rest := splitKeys("j\x1b", true); !slices.Equal(keys, []string{"j"}) || rest != "\x1b" {
		t.Errorf("a full read ending in ESC: keys %q, left %q; want j, and ESC left", keys, rest)
	}
	if keys, rest := splitKeys("\x1b", false); !slices.Equal(keys, []string{"\x1b"}) || rest != "" {
		t.Errorf("a lone ESC: keys %q, left %q; want the Esc key", keys, rest)
	}
}

// A CSI sequence ends at its final byte, whichever it is: one the code
// has no key for (shift-tab, a focus event, the kitty protocol's keys) is
// one key, and the keys after it come through.
func TestSplitKeysEndsEveryCSI(t *testing.T) {
	t.Parallel()
	for _, seq := range []string{"\x1b[Z", "\x1b[I", "\x1b[O", "\x1b[97;5u", "\x1b[1;2P"} {
		if keys, rest := splitKeys(seq+"q\x03", false); !slices.Equal(keys, []string{seq, "q", "\x03"}) || rest != "" {
			t.Errorf("%q, q, ctrl-c: keys %q, left %q; want the three keys and nothing left", seq, keys, rest)
		}
	}
	// No sequence holds a control character: alt-[ sends ESC [ alone, and
	// ctrl-c after it must still end the popup.
	if keys, rest := splitKeys("\x1b[\x03", false); !slices.Equal(keys, []string{"\x1b[", "\x03"}) || rest != "" {
		t.Errorf("ESC [ then ctrl-c: keys %q, left %q; want ESC [, ctrl-c and nothing left", keys, rest)
	}
	if keys, rest := splitKeys("\x1b[\x1b[A", false); !slices.Equal(keys, []string{"\x1b[", "\x1b[A"}) || rest != "" {
		t.Errorf("ESC [ then up: keys %q, left %q; want ESC [, up and nothing left", keys, rest)
	}
}

// A character of several bytes is one key, also when a read cuts it; a
// byte that starts no character holds no key back.
func TestSplitKeysKeepsCharactersWhole(t *testing.T) {
	t.Parallel()
	if keys, rest := splitKeys("aé日", false); !slices.Equal(keys, []string{"a", "é", "日"}) || rest != "" {
		t.Errorf("keys %q, left %q; want a, é, 日 and nothing left", keys, rest)
	}
	const cut = "日"
	keys, rest := splitKeys("a"+cut[:2], false)
	keys2, rest2 := splitKeys(rest+cut[2:]+"q", false)
	if got := append(keys, keys2...); !slices.Equal(got, []string{"a", cut, "q"}) || rest2 != "" {
		t.Errorf("a character cut by a read: keys %q, left %q; want a, 日, q and nothing left", got, rest2)
	}
	if keys, rest := splitKeys("\xffq", false); !slices.Equal(keys, []string{"\xff", "q"}) || rest != "" {
		t.Errorf("a byte of no character: keys %q, left %q; want it, q and nothing left", keys, rest)
	}
}

func TestMouseParsesSGRPresses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in      string
		b, x, y int
		ok      bool
	}{
		{"\x1b[<0;1;1M", mouseLeft, 0, 0, true},
		{"\x1b[<64;12;5M", mouseWheelUp, 11, 4, true},
		{"\x1b[<65;50;20M", mouseWheelDown, 49, 19, true},
		{"\x1b[<0;1;1m", 0, 0, 0, false}, // release, not press
		{"\x1b[<0;1M", 0, 0, 0, false},   // missing row
		{"\x1b[<a;1;1M", 0, 0, 0, false}, // non-numeric
		{"q", 0, 0, 0, false},
	} {
		b, x, y, ok := mouse(c.in)
		if b != c.b || x != c.x || y != c.y || ok != c.ok {
			t.Errorf("mouse(%q) = (%d, %d, %d, %v); want (%d, %d, %d, %v)", c.in, b, x, y, ok, c.b, c.x, c.y, c.ok)
		}
	}
}

// openTerm sets raw mode, starts the key reader, and wires SIGWINCH onto
// t.resized; close stops the signal notifications and restores the terminal.
// Runs serial: sends SIGWINCH to the test process and registers process-wide
// SIGINT/SIGTERM/SIGHUP handlers via signal.Notify.
func TestOpenTermKeysAndResize(t *testing.T) {
	if _, err := openTerm(strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("openTerm accepted non-file stdout")
	}
	master, tty := openTestPTY(t, 92, 28)
	var before syscall.Termios
	if err := ioctl(tty.Fd(), syscall.TCGETS, unsafe.Pointer(&before)); err != nil {
		t.Fatalf("TCGETS before: %v", err)
	}
	tr, err := openTerm(tty, tty)
	if err != nil {
		t.Fatalf("openTerm: %v", err)
	}
	closed := false
	defer func() {
		if !closed {
			tr.close()
		}
	}()

	var during syscall.Termios
	if err := ioctl(tty.Fd(), syscall.TCGETS, unsafe.Pointer(&during)); err != nil {
		t.Fatalf("TCGETS during: %v", err)
	}
	if during.Lflag&(syscall.ICANON|syscall.ECHO|syscall.ISIG) != 0 {
		t.Errorf("termios Lflag = %#x; want raw mode (ICANON|ECHO|ISIG cleared)", during.Lflag)
	}

	if cols, rows := tr.size(); cols != 92 || rows != 28 {
		t.Errorf("size() = (%d, %d); want (92, 28)", cols, rows)
	}

	if _, err := master.WriteString("a\x1b[Aq"); err != nil {
		t.Fatal(err)
	}
	var got []string
	for range 3 {
		select {
		case k := <-tr.keys:
			got = append(got, k)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for keys, got %q", got)
		}
	}
	if !slices.Equal(got, []string{"a", "\x1b[A", "q"}) {
		t.Errorf("keys = %q; want [a ESC[A q]", got)
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tr.resized:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SIGWINCH on resized")
	}

	tr.close()
	closed = true

	var after syscall.Termios
	if err := ioctl(tty.Fd(), syscall.TCGETS, unsafe.Pointer(&after)); err != nil {
		t.Fatalf("TCGETS after: %v", err)
	}
	if after != before {
		t.Errorf("termios after close = %+v; want %+v", after, before)
	}
}

func openTestPTY(t *testing.T, cols, rows uint16) (master, tty *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close() })
	var locked, number int32
	if err := ioctl(master.Fd(), syscall.TIOCSPTLCK, unsafe.Pointer(&locked)); err != nil {
		t.Fatal(err)
	}
	if err := ioctl(master.Fd(), syscall.TIOCGPTN, unsafe.Pointer(&number)); err != nil {
		t.Fatal(err)
	}
	ws := struct{ Row, Col, X, Y uint16 }{Row: rows, Col: cols}
	if err := ioctl(master.Fd(), syscall.TIOCSWINSZ, unsafe.Pointer(&ws)); err != nil {
		t.Fatal(err)
	}
	tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	return master, tty
}
