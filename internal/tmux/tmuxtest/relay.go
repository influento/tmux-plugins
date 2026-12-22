package tmuxtest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
)

// Sent is one command that a client sent to the server.
type Sent struct {
	Args []string
	PID  int // the process that made it: the caller of the tmux program, not the program
}

// Relay puts itself between the server and every client that connects from
// now on, the tmux program or a direct one. see gets each command before
// the server does, and holds it back until it returns; with false the
// client's connection closes and the server never gets the command.
func (s *Server) Relay(tb testing.TB, see func(Sent) bool) {
	tb.Helper()
	behind := s.Socket + ".behind"
	if err := os.Rename(s.Socket, behind); err != nil {
		tb.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.Socket, Net: "unix"})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			client, err := l.AcceptUnix()
			if err != nil {
				return
			}
			go relay(client, behind, see)
		}
	}()
}

func relay(client *net.UnixConn, socket string, see func(Sent) bool) {
	defer func() { _ = client.Close() }()
	server, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return
	}
	go func() {
		pass(client, server, func([]byte) bool { return true })
		_ = client.Close()
	}()
	var pending []byte
	pass(server, client, func(b []byte) bool {
		pending = append(pending, b...)
		for len(pending) >= imsgHeader {
			n := int(binary.NativeEndian.Uint32(pending[4:]) &^ imsgFD)
			if n < imsgHeader || len(pending) < n {
				break
			}
			if binary.NativeEndian.Uint32(pending) == msgCommand && !see(command(client, pending[imsgHeader:n])) {
				return false
			}
			pending = pending[n:]
		}
		return true
	})
	_ = server.Close()
}

// The parts of tmux's client protocol that the relay reads.
const (
	imsgHeader = 16
	imsgFD     = 1 << 31 // in a message's length: a file descriptor comes with it
	msgCommand = 200
)

// pass copies from src to dst, file descriptors too, what check allows.
func pass(dst, src *net.UnixConn, check func([]byte) bool) {
	b, oob := make([]byte, 32<<10), make([]byte, 1024)
	for {
		n, on, _, _, err := src.ReadMsgUnix(b, oob)
		if err != nil || n == 0 {
			return
		}
		ok := check(b[:n])
		if ok {
			_, _, err = dst.WriteMsgUnix(b[:n], oob[:on], nil)
		}
		closeFDs(oob[:on])
		if !ok || err != nil {
			return
		}
	}
}

func closeFDs(oob []byte) {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return
	}
	for _, m := range msgs {
		fds, err := syscall.ParseUnixRights(&m)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			_ = syscall.Close(fd)
		}
	}
}

func command(client *net.UnixConn, data []byte) Sent {
	var c Sent
	for a := range bytes.SplitSeq(bytes.TrimSuffix(data[4:], []byte{0}), []byte{0}) {
		c.Args = append(c.Args, string(a))
	}
	raw, err := client.SyscallConn()
	if err != nil {
		return c
	}
	_ = raw.Control(func(fd uintptr) {
		if cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
			c.PID = int(cred.Pid)
		}
	})
	comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", c.PID)) // a process that is gone: no name
	if strings.HasPrefix(string(comm), "tmux") && !strings.HasPrefix(string(comm), "tmux-") {
		c.PID = parent(c.PID)
	}
	return c
}

func parent(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	_, rest, _ := strings.Cut(string(b), ") ")
	var state string
	var ppid int
	_, _ = fmt.Sscan(rest, &state, &ppid) // unreadable: 0
	return ppid
}
