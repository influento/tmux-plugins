package tmux_test

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/tmux"
	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
)

// noProgram is srv's client with no tmux program to fall back to: the test
// process finds none on its PATH.
func noProgram(t *testing.T, srv *tmuxtest.Server) *tmux.Client {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	return &tmux.Client{Socket: srv.Socket, Env: srv.Environ()}
}

// A command on a running server needs no tmux program, and its output,
// its errors and the caller's environment are what the program gives.
func TestRunWithoutTheProgram(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{Session: "s1"})
	pane := srv.Display(t, "s1", "#{pane_id}")
	c := noProgram(t, srv)
	ctx := context.Background()

	if got, err := c.Output(ctx, "display-message", "-p", "✓ é"); err != nil || got != "✓ é" {
		t.Errorf("display-message = %q, %v; want the text unchanged", got, err)
	}
	long := strings.Repeat("0123456789", 1200)
	if _, err := c.Run(ctx, "set-option", "-g", "@long", long); err != nil {
		t.Fatal(err)
	}
	three := []string{"show-options", "-gv", "@long", ";", "show-options", "-gv", "@long", ";", "show-options", "-gv", "@long"}
	if got, err := c.Output(ctx, three...); err != nil || got != long+"\n"+long+"\n"+long {
		t.Errorf("36 kB of output: got %d bytes, %v", len(got), err)
	}
	if _, ok, err := c.Option(ctx, "-g", "", "@unset"); ok || err != nil {
		t.Errorf("an unset option: ok=%v err=%v, want false and nil", ok, err)
	}
	_, err := c.Run(ctx, "select-window", "-t", "none:9")
	if te, ok := errors.AsType[*tmux.Error](err); !ok || !strings.Contains(te.Stderr, "none") {
		t.Errorf("a refused command: %v, want tmux's own words", err)
	}
	if _, err := c.Run(ctx, "set-option", "-g", "@long", strings.Repeat("x", 17000)); err == nil || !strings.Contains(err.Error(), "command too long") {
		t.Errorf("a command over 16 KiB: %v, want command too long", err)
	}
	// The command's own pane and session come from TMUX_PANE.
	c.Env = append(c.Env, "TMUX="+srv.Socket+",1,0", "TMUX_PANE="+pane)
	if got, err := c.Display(ctx, "", "#{pane_id}"); err != nil || got != pane {
		t.Errorf("the current pane = %q, %v; want %s", got, err, pane)
	}
}

// The server has its client read a source-file: the program does it.
func TestSourceFile(t *testing.T) {
	srv := tmuxtest.Start(t, tmuxtest.Options{})
	conf := filepath.Join(t.TempDir(), "extra.conf")
	if err := os.WriteFile(conf, []byte("set -g @sourced yes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Client.Run(context.Background(), "source-file", conf); err != nil {
		t.Fatal(err)
	}
	if got := srv.MustTmux(t, "show-options", "-gv", "@sourced"); got != "yes" {
		t.Errorf("@sourced = %q, want yes", got)
	}
}

// A server that speaks another protocol version runs nothing, and the
// tmux program gets the command.
func TestOtherProtocolVersionRunsTheProgram(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "s")
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = io.ReadFull(conn, make([]byte, 16))
			var b []byte
			for _, v := range []uint32{12, 16, 9, 1} { // MSG_VERSION, its length, version 9, a pid
				b = binary.NativeEndian.AppendUint32(b, v)
			}
			_, _ = conn.Write(b)
			time.Sleep(50 * time.Millisecond) // closing at once can lose the message
			_ = conn.Close()
		}
	}()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\necho from the program\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	c := &tmux.Client{Socket: socket}
	if got, err := c.Output(context.Background(), "list-sessions"); err != nil || got != "from the program" {
		t.Errorf("Output = %q, %v; want the program's", got, err)
	}
}

// A server that refuses the first message can be gone before the client has
// sent an environment larger than the socket's buffer. The command, sent
// last, did not run, and the tmux program gets it.
func TestServerThatClosesDuringTheWriteRunsTheProgram(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "s")
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = io.ReadFull(conn, make([]byte, 16))
		_ = conn.Close()
	}()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\necho from the program\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	env := os.Environ()
	for i := range 40 { // 600 kB: past the buffer, under what exec takes
		env = append(env, fmt.Sprintf("BIG%d=%s", i, strings.Repeat("x", 15000)))
	}
	c := &tmux.Client{Socket: socket, Env: env}
	if got, err := c.Output(context.Background(), "list-sessions"); err != nil || got != "from the program" {
		t.Errorf("Output = %q, %v; want the program's", got, err)
	}
}
