package tmux

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"slices"
	"strings"
	"time"
)

// A tmux command is a message to the server's socket, and running the tmux
// program to send it costs more than all else a plugin's short run does.
// direct sends it itself, as tmux's client.c does for a client with no
// terminal. Where it cannot (no socket named, no server there, another
// protocol version), nothing has run yet, and the tmux program does it.

// protocolVersion is tmux's PROTOCOL_VERSION (tmux-protocol.h), the same
// since tmux 2.1. A server with another one says so and runs nothing.
const protocolVersion = 8

// The messages of tmux-protocol.h that a client with no terminal needs.
const (
	msgVersion           = 12
	msgIdentifyTerm      = 101
	msgIdentifyTTYName   = 102
	msgIdentifyEnviron   = 105
	msgIdentifyDone      = 106
	msgIdentifyClientPID = 107
	msgIdentifyCwd       = 108
	msgIdentifyLongFlags = 111
	msgCommand           = 200
	msgExit              = 203
	msgReady             = 207
	msgShutdown          = 210
	msgReadOpen          = 300
	msgReadDone          = 302
	msgWriteOpen         = 303
	msgWrite             = 304
	msgWriteReady        = 305
)

const (
	msgHeader = 16    // type, length with the header, version, pid: 4 bytes each
	maxMsg    = 16384 // MAX_IMSGSIZE, the header included
	// clientUTF8 is CLIENT_UTF8: without it tmux replaces what is not ASCII.
	clientUTF8 = 0x10000
	streamErr  = 2 // the server's number for the client's stderr
	errBadFD   = 9 // EBADF
)

// fileCommands are the commands, and their aliases, for which the server
// has the client open a file. An argument that only looks like one costs a
// run of the tmux program.
var fileCommands = []string{"source-file", "source", "load-buffer", "loadb", "save-buffer", "saveb"}

// errNotDirect says that the command did not run, and the tmux program
// must run it.
var errNotDirect = errors.New("no direct connection to the tmux server")

// exitError is the error of a tmux command that ended with a code not 0.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func (e exitError) ExitCode() int { return int(e) }

// direct runs args, as argv gives them, on the server at the client's
// socket. err is errNotDirect when nothing ran.
func (c *Client) direct(ctx context.Context, args []string) (stdout, stderr string, err error) {
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	inTmux := getenv(env, "TMUX")
	socket := c.Socket
	if socket == "" {
		socket, _, _ = strings.Cut(inTmux, ",")
	}
	if socket == "" || len(args) == 0 {
		return "", "", errNotDirect
	}
	size := 4
	for _, a := range args {
		if strings.ContainsRune(a, 0) || slices.Contains(fileCommands, a) {
			return "", "", errNotDirect
		}
		size += len(a) + 1
	}
	if msgHeader+size > maxMsg {
		return "", "command too long", exitError(1)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", errNotDirect
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	out := identify(env, inTmux != "")
	cmd := appendInt(nil, len(args))
	for _, a := range args {
		cmd = append(append(cmd, a...), 0)
	}
	out = appendMsg(out, msgCommand, cmd)
	if _, err := conn.Write(out); err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		// The command is the last message, and did not arrive whole: the
		// server went, or refused this user or the protocol version.
		return "", "", errNotDirect
	}
	return converse(ctx, conn)
}

// identify is the messages that tell the server about a client with no
// terminal.
func identify(env []string, inTmux bool) []byte {
	var flags uint64
	if inTmux || localeUTF8(env) {
		flags |= clientUTF8
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "/"
		if home := getenv(env, "HOME"); home != "" {
			cwd = home
		}
	}
	out := appendMsg(nil, msgIdentifyLongFlags, binary.NativeEndian.AppendUint64(nil, flags))
	out = appendMsg(out, msgIdentifyTerm, []byte(getenv(env, "TERM")+"\x00"))
	out = appendMsg(out, msgIdentifyTTYName, []byte{0})
	out = appendMsg(out, msgIdentifyCwd, []byte(cwd+"\x00"))
	out = appendMsg(out, msgIdentifyClientPID, appendInt(nil, os.Getpid()))
	for _, kv := range env {
		if len(kv)+1 <= maxMsg-msgHeader {
			out = appendMsg(out, msgIdentifyEnviron, []byte(kv+"\x00"))
		}
	}
	return appendMsg(out, msgIdentifyDone, nil)
}

// converse takes what the server sends until the command ended.
func converse(ctx context.Context, conn net.Conn) (stdout, stderr string, err error) {
	var o, e bytes.Buffer
	head := make([]byte, msgHeader)
	for {
		if _, err := io.ReadFull(conn, head); err != nil {
			return o.String(), or(e.String(), "server exited unexpectedly"), lost(ctx)
		}
		n := int(binary.NativeEndian.Uint32(head[4:]))
		if n < msgHeader || n > maxMsg {
			return o.String(), e.String(), fmt.Errorf("a message of %d bytes from the server", n)
		}
		data := make([]byte, n-msgHeader)
		if _, err := io.ReadFull(conn, data); err != nil {
			return o.String(), or(e.String(), "server exited unexpectedly"), lost(ctx)
		}
		switch kind := binary.NativeEndian.Uint32(head); kind {
		case msgVersion:
			return "", "", errNotDirect
		case msgWriteOpen, msgReadOpen:
			// The server sends a stream's data once the client is ready for
			// it. There is no stdin to read, and fileCommands do not come here.
			if len(data) < 8 {
				return o.String(), e.String(), errors.New("a short message from the server")
			}
			answer, status := uint32(msgWriteReady), uint32(0)
			if kind == msgReadOpen {
				answer, status = msgReadDone, errBadFD
			} else if fd := binary.NativeEndian.Uint32(data[4:]); fd != 1 && fd != 2 {
				status = errBadFD
			}
			reply := binary.NativeEndian.AppendUint32(slices.Clone(data[:4]), status)
			if _, err := conn.Write(appendMsg(nil, answer, reply)); err != nil {
				return o.String(), or(e.String(), "server exited unexpectedly"), lost(ctx)
			}
		case msgWrite:
			if len(data) < 4 {
				return o.String(), e.String(), errors.New("a short message from the server")
			}
			if binary.NativeEndian.Uint32(data) == streamErr {
				e.Write(data[4:])
			} else {
				o.Write(data[4:])
			}
		case msgExit, msgShutdown:
			var code int32
			if len(data) >= 4 {
				if _, err := binary.Decode(data, binary.NativeEndian, &code); err != nil {
					return o.String(), e.String(), err
				}
			}
			if len(data) > 4 {
				e.Write(bytes.TrimRight(data[4:], "\x00"))
			}
			if code != 0 {
				return o.String(), e.String(), exitError(code)
			}
			return o.String(), e.String(), nil
		case msgReady:
			return o.String(), "open terminal failed: not a terminal", exitError(1)
		}
	}
}

// lost is the error of a connection that ended before the command did:
// the context's, when that ended it.
func lost(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return exitError(1)
}

// appendInt appends n as a C int: a count, a length up to maxMsg or a pid,
// none of them negative or past an int32.
func appendInt(b []byte, n int) []byte {
	if n < 0 || n > math.MaxInt32 {
		n = 0
	}
	return binary.NativeEndian.AppendUint32(b, uint32(n))
}

func appendMsg(b []byte, kind uint32, data []byte) []byte {
	b = binary.NativeEndian.AppendUint32(b, kind)
	b = appendInt(b, msgHeader+len(data))
	b = binary.NativeEndian.AppendUint32(b, protocolVersion)
	b = appendInt(b, os.Getpid())
	return append(b, data...)
}

// localeUTF8 reports whether tmux reads env's locale as UTF-8.
func localeUTF8(env []string) bool {
	v := ""
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v = getenv(env, k); v != "" {
			break
		}
	}
	v = strings.ToUpper(v)
	return strings.Contains(v, "UTF-8") || strings.Contains(v, "UTF8")
}

// getenv is the value of k in env, whose last entry for k counts.
func getenv(env []string, k string) string {
	for _, kv := range slices.Backward(env) {
		if name, v, ok := strings.Cut(kv, "="); ok && name == k {
			return v
		}
	}
	return ""
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
