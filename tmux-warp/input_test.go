package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A server that is gone is an error, not a prompt the user has yet to
// answer: warp must not wait out the input timeout.
func TestReadOptionValueReportsDeadServer(t *testing.T) {
	t.Setenv("TMUX", t.TempDir()+"/gone,1,0")
	t.Setenv("TMUX_PANE", "%0")
	ctx, cancel := context.WithTimeout(context.Background(), inputTimeout)
	defer cancel()
	if v, ok, err := readOptionValue(ctx, "%0", optQuery, nil); err == nil {
		t.Fatalf("readOptionValue on a dead server = %q, %v, nil; want an error", v, ok)
	}
}

// A server that takes connections and never answers must not hold a read
// past the input deadline: the wait ends there, as a timeout.
// Not parallel: it points the process's TMUX at its own socket.
func TestReadOptionValueStopsAtDeadlineOnHungServer(t *testing.T) {
	// A unix socket path must fit in 108 bytes, and t.TempDir paths do not.
	dir, err := os.MkdirTemp("", "warp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "hung")
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })

	t.Setenv("TMUX", socket+",1,0")
	t.Setenv("TMUX_PANE", "%0")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if v, ok, err := readOptionValue(ctx, "%0", optQuery, nil); err != nil || ok {
		t.Fatalf("readOptionValue on a hung server = %q, %v, %v; want \"\", false, nil at the deadline", v, ok, err)
	}
}
