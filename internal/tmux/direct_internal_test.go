package tmux

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"strings"
	"testing"
)

type fakeConn struct {
	net.Conn
	r bytes.Reader
	w bytes.Buffer
}

func (c *fakeConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *fakeConn) Write(p []byte) (int, error) { return c.w.Write(p) }

func appendWriteMsg(b []byte, stream uint32, payload string) []byte {
	data := binary.NativeEndian.AppendUint32(nil, stream)
	data = append(data, payload...)
	return appendMsg(b, msgWrite, data)
}

func TestConverseReusesBuffer(t *testing.T) {
	ctx := context.Background()

	// Varying payload sizes (max-sized chunk followed by smaller stdout/stderr
	// chunks and an empty-payload exit) must not leak trailing bytes across messages.
	big := strings.Repeat("A", maxMsg-msgHeader-4)
	small := "bc"
	errText := "warn"

	var wire []byte
	openData := binary.NativeEndian.AppendUint32(nil, 1)
	openData = binary.NativeEndian.AppendUint32(openData, 1)
	wire = appendMsg(wire, msgWriteOpen, openData)
	wire = appendWriteMsg(wire, 1, big)
	wire = appendWriteMsg(wire, 1, small)
	wire = appendWriteMsg(wire, streamErr, errText)
	wire = appendWriteMsg(wire, 1, "")
	wire = appendMsg(wire, msgExit, nil)

	conn := &fakeConn{}
	conn.r.Reset(wire)
	gotOut, gotErr, err := converse(ctx, conn)
	if err != nil {
		t.Fatalf("converse() error = %v", err)
	}
	if gotOut != big+small {
		t.Errorf("stdout len = %d, want %d", len(gotOut), len(big)+len(small))
	}
	if gotErr != errText {
		t.Errorf("stderr = %q, want %q", gotErr, errText)
	}
	if conn.w.Len() == 0 {
		t.Error("expected msgWriteReady reply for msgWriteOpen")
	}

	// Many msgWrite chunks must not allocate a new slice per message.
	const chunks = 100
	chunk := strings.Repeat("x", 1024)
	var many []byte
	for range chunks {
		many = appendWriteMsg(many, 1, chunk)
	}
	many = appendMsg(many, msgExit, binary.NativeEndian.AppendUint32(nil, 0))

	allocs := testing.AllocsPerRun(5, func() {
		conn.r.Reset(many)
		out, _, err := converse(ctx, conn)
		if err != nil {
			t.Fatalf("converse() error = %v", err)
		}
		if len(out) != chunks*len(chunk) {
			t.Fatalf("stdout len = %d, want %d", len(out), chunks*len(chunk))
		}
	})
	if allocs >= chunks {
		t.Errorf("converse allocated %.0f times for %d messages; want buffer reuse", allocs, chunks)
	}
}
