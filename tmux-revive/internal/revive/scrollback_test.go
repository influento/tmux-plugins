package revive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/tmux-revive/internal/snapshot"
)

// fakeTmuxServer speaks the minimal subset of tmux's direct imsg protocol
// used by internal/tmux/direct.go so Capture tests can deterministically
// control command replies, errors, and mid-capture cancellation without
// spawning external processes or relying on timing.
func fakeTmuxServer(t *testing.T, handle func(args []string) (stdout, stderr string, code int32)) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "rv-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = conn.Close() }()
				serveFakeTmuxConn(conn, handle)
			}()
		}
	}()
	return sock
}

func serveFakeTmuxConn(conn net.Conn, handle func(args []string) (stdout, stderr string, code int32)) {
	const (
		msgHeader = 16
		msgCmd    = 200
		msgExit   = 203
		msgWrite  = 304
		protoVer  = 8
	)
	head := make([]byte, msgHeader)
	for {
		if _, err := io.ReadFull(conn, head); err != nil {
			return
		}
		kind := binary.NativeEndian.Uint32(head[0:4])
		size := int(binary.NativeEndian.Uint32(head[4:8]))
		if size < msgHeader {
			return
		}
		data := make([]byte, size-msgHeader)
		if _, err := io.ReadFull(conn, data); err != nil {
			return
		}
		if kind != msgCmd {
			continue
		}
		if len(data) < 4 {
			return
		}
		argc := int(binary.NativeEndian.Uint32(data[:4]))
		raw := data[4:]
		args := make([]string, 0, argc)
		for range argc {
			i := bytes.IndexByte(raw, 0)
			if i < 0 {
				break
			}
			args = append(args, string(raw[:i]))
			raw = raw[i+1:]
		}
		stdout, stderr, code := handle(args)
		writeMsg := func(msgKind uint32, payload []byte) {
			b := make([]byte, msgHeader+len(payload))
			binary.NativeEndian.PutUint32(b[0:4], msgKind)
			binary.NativeEndian.PutUint32(b[4:8], uint32(len(b)))
			binary.NativeEndian.PutUint32(b[8:12], protoVer)
			binary.NativeEndian.PutUint32(b[12:16], uint32(os.Getpid()))
			copy(b[msgHeader:], payload)
			_, _ = conn.Write(b)
		}
		if stdout != "" {
			p := binary.NativeEndian.AppendUint32(nil, 1)
			p = append(p, stdout...)
			writeMsg(msgWrite, p)
		}
		if stderr != "" {
			p := binary.NativeEndian.AppendUint32(nil, 2)
			p = append(p, stderr...)
			writeMsg(msgWrite, p)
		}
		var exitBuf [4]byte
		binary.NativeEndian.PutUint32(exitBuf[:], uint32(code))
		writeMsg(msgExit, exitBuf[:])
		return
	}
}

func paneRow(pane, id, alt, cursorY, hist, ready, savedY string) string {
	return strings.Join([]string{pane, id, alt, cursorY, hist, ready, savedY}, sep)
}

func TestIsCaptureGone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"missing pane", &tmux.Error{Stderr: "can't find pane: %9\n"}, true},
		{"no such pane", &tmux.Error{Stderr: "no such pane\n"}, true},
		{"no alternate screen", &tmux.Error{Stderr: "no alternate screen\n"}, true},
		{"context canceled", &tmux.Error{Stderr: "server exited unexpectedly", Err: context.Canceled}, false},
		{"context deadline", &tmux.Error{Stderr: "can't find pane: %9", Err: context.DeadlineExceeded}, false},
		{"server exited", &tmux.Error{Stderr: "server exited unexpectedly"}, false},
		{"other tmux error", &tmux.Error{Stderr: "usage: capture-pane"}, false},
		{"non-tmux error", errors.New("can't find pane: %9"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := isCaptureGone(c.err); got != c.want {
				t.Errorf("isCaptureGone(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}

func TestCaptureStopsOnContextCancelWithoutPruning(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var captured []string
	sock := fakeTmuxServer(t, func(args []string) (string, string, int32) {
		switch args[0] {
		case "show-options":
			return "2000\n", "", 0
		case "list-panes":
			return strings.Join([]string{
				paneRow("%1", "p1", "0", "3", "10", "1", "0"),
				paneRow("%2", "p2", "0", "3", "10", "1", "0"),
				paneRow("%3", "p3", "0", "3", "10", "1", "0"),
			}, "\n") + "\n", "", 0
		case "capture-pane":
			for i, a := range args {
				if a == "-t" && i+1 < len(args) {
					captured = append(captured, args[i+1])
					if args[i+1] == "%1" {
						cancel()
						return "line-1\n", "", 0
					}
				}
			}
			return "unexpected\n", "", 0
		}
		return "", "unexpected command", 1
	})

	store := &snapshot.Store{Dir: t.TempDir()}
	for _, id := range []string{"p1", "p2", "p3"} {
		if _, err := store.WriteScrollback(id, []byte("old-"+id+"\n")); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reviver{
		Tmux:  &tmux.Client{Socket: sock, Timeout: 2 * time.Second},
		Store: store,
	}

	err := r.Capture(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Capture() err = %v, want context.Canceled", err)
	}
	if len(captured) != 1 || captured[0] != "%1" {
		t.Errorf("capture-pane called for %v, want only [%%1]", captured)
	}
	for _, id := range []string{"p2", "p3"} {
		p, err := store.ScrollbackPath(id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p); err != nil {
			t.Errorf("scrollback for %s was pruned on cancelled capture: %v", id, err)
		}
	}
}

func TestCaptureReturnsNonGoneErrors(t *testing.T) {
	t.Parallel()
	sock := fakeTmuxServer(t, func(args []string) (string, string, int32) {
		switch args[0] {
		case "show-options":
			return "2000\n", "", 0
		case "list-panes":
			return strings.Join([]string{
				paneRow("%1", "p1", "0", "3", "10", "1", "0"),
				paneRow("%2", "p2", "0", "3", "10", "1", "0"),
			}, "\n") + "\n", "", 0
		case "capture-pane":
			for i, a := range args {
				if a == "-t" && i+1 < len(args) {
					if args[i+1] == "%1" {
						return "", "capture failed unexpectedly\n", 1
					}
					return "line-2\n", "", 0
				}
			}
		}
		return "", "unexpected command", 1
	})

	store := &snapshot.Store{Dir: t.TempDir()}
	r := &Reviver{
		Tmux:  &tmux.Client{Socket: sock, Timeout: 2 * time.Second},
		Store: store,
	}

	err := r.Capture(context.Background())
	if err == nil || !strings.Contains(err.Error(), "capture failed unexpectedly") {
		t.Fatalf("Capture() err = %v, want capture error", err)
	}
	p2, err := store.ScrollbackPath("p2")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p2)
	if err != nil || string(b) != "line-2\n" {
		t.Errorf("p2 scrollback = %q, %v; want %q", b, err, "line-2\n")
	}
}

func TestCaptureIgnoresGoneAndNoAlternateScreen(t *testing.T) {
	t.Parallel()
	sock := fakeTmuxServer(t, func(args []string) (string, string, int32) {
		switch args[0] {
		case "show-options":
			return "2000\n", "", 0
		case "list-panes":
			return strings.Join([]string{
				paneRow("%1", "p1", "0", "3", "10", "1", "0"),
				paneRow("%2", "p2", "1", "0", "0", "1", "5"),
				paneRow("%3", "p3", "0", "3", "10", "1", "0"),
			}, "\n") + "\n", "", 0
		case "capture-pane":
			for i, a := range args {
				if a == "-t" && i+1 < len(args) {
					switch args[i+1] {
					case "%1":
						return "", "can't find pane: %1\n", 1
					case "%2":
						return "", "no alternate screen\n", 1
					case "%3":
						return "line-3\n", "", 0
					}
				}
			}
		}
		return "", "unexpected command", 1
	})

	store := &snapshot.Store{Dir: t.TempDir()}
	if _, err := store.WriteScrollback("stale", []byte("old\n")); err != nil {
		t.Fatal(err)
	}
	r := &Reviver{
		Tmux:  &tmux.Client{Socket: sock, Timeout: 2 * time.Second},
		Store: store,
	}

	if err := r.Capture(context.Background()); err != nil {
		t.Fatalf("Capture() err = %v, want nil", err)
	}
	p3, err := store.ScrollbackPath("p3")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p3); err != nil || string(b) != "line-3\n" {
		t.Errorf("p3 scrollback = %q, %v; want %q", b, err, "line-3\n")
	}
	stale, err := store.ScrollbackPath("stale")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale scrollback stat err = %v, want ErrNotExist", err)
	}
}

func TestCaptureReturnsContextErrMidCommand(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var captured []string
	var mu sync.Mutex
	sock := fakeTmuxServer(t, func(args []string) (string, string, int32) {
		switch args[0] {
		case "show-options":
			return "2000\n", "", 0
		case "list-panes":
			return strings.Join([]string{
				paneRow("%1", "p1", "0", "3", "10", "1", "0"),
				paneRow("%2", "p2", "0", "3", "10", "1", "0"),
			}, "\n") + "\n", "", 0
		case "capture-pane":
			for i, a := range args {
				if a == "-t" && i+1 < len(args) {
					mu.Lock()
					captured = append(captured, args[i+1])
					mu.Unlock()
					if args[i+1] == "%1" {
						cancel()
						<-ctx.Done()
						// Keep the connection open briefly until client closes it on ctx cancel.
						return "", "", 0
					}
				}
			}
		}
		return "", "unexpected command", 1
	})

	store := &snapshot.Store{Dir: t.TempDir()}
	if _, err := store.WriteScrollback("p2", []byte("old-p2\n")); err != nil {
		t.Fatal(err)
	}
	r := &Reviver{
		Tmux:  &tmux.Client{Socket: sock, Timeout: 2 * time.Second},
		Store: store,
	}

	err := r.Capture(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Capture() err = %v, want context.Canceled", err)
	}
	mu.Lock()
	got := append([]string(nil), captured...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "%1" {
		t.Errorf("capture-pane called for %v, want only [%%1]", got)
	}
	p2, err := store.ScrollbackPath("p2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p2); err != nil {
		t.Errorf("scrollback for p2 was pruned: %v", err)
	}
}

func TestCaptureStopsWhenServerDiesMidCapture(t *testing.T) {
	t.Parallel()
	var captured []string
	sock := fakeTmuxServer(t, func(args []string) (string, string, int32) {
		switch args[0] {
		case "show-options":
			return "2000\n", "", 0
		case "list-panes":
			return strings.Join([]string{
				paneRow("%1", "p1", "0", "3", "10", "1", "0"),
				paneRow("%2", "p2", "0", "3", "10", "1", "0"),
				paneRow("%3", "p3", "0", "3", "10", "1", "0"),
			}, "\n") + "\n", "", 0
		case "capture-pane":
			for i, a := range args {
				if a == "-t" && i+1 < len(args) {
					captured = append(captured, args[i+1])
					switch args[i+1] {
					case "%1":
						return "line-1\n", "", 0
					case "%2":
						return "", "server exited unexpectedly\n", 1
					}
				}
			}
		}
		return "", "unexpected command", 1
	})

	store := &snapshot.Store{Dir: t.TempDir()}
	if _, err := store.WriteScrollback("p3", []byte("old-p3\n")); err != nil {
		t.Fatal(err)
	}
	r := &Reviver{
		Tmux:  &tmux.Client{Socket: sock, Timeout: 2 * time.Second},
		Store: store,
	}

	err := r.Capture(context.Background())
	if err == nil {
		t.Fatal("Capture() err = nil, want server-exited error")
	}
	if len(captured) != 2 || captured[0] != "%1" || captured[1] != "%2" {
		t.Errorf("capture-pane called for %v, want [%%1 %%2]", captured)
	}
	p3, err := store.ScrollbackPath("p3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p3); err != nil {
		t.Errorf("scrollback for p3 was pruned when server died mid-capture: %v", err)
	}
}
