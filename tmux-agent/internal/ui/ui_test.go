package ui_test

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

// Up and down step past the labels next to a row in one move, and do not
// move at the list's ends; each names the row it lands on by its key.
func TestPickLinesSteps(t *testing.T) {
	rows := []attention.PickRow{
		{Label: "proj-a", Target: "=proj-a:"},
		{Target: "=proj-a:1", Key: "%1"},
		{Label: "repo-x", Target: "=proj-a:"},
		{Label: "proj-b", Target: "=proj-b:"},
		{Target: "=proj-b:2", Key: "%2"},
		{Target: "=proj-b:3", Key: "%3"},
	}
	want := [][4]string{
		{"up", "", "down", ""},
		{"ignore", "%1", "down+down+down", "%2"},
		{"up", "", "down", ""},
		{"up", "", "down", ""},
		{"up+up+up", "%1", "down", "%3"},
		{"up", "%2", "ignore", "%3"},
	}
	for i, l := range ui.PickLines(rows, "") {
		f := strings.Split(l, "\t")
		if got := [4]string{f[5], f[6], f[7], f[8]}; got != want[i] {
			t.Errorf("row %d: %q, want %q", i, got, want[i])
		}
	}
}

func TestSendClosesConnection(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "uisend-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sock := filepath.Join(dir, "fzf.sock")
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}

	gotClose := make(chan bool, 1)
	gotBody := make(chan string, 1)
	idle := make(chan struct{}, 1)
	closed := make(chan struct{}, 1)

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			gotBody <- string(b)
			gotClose <- r.Close
			w.WriteHeader(http.StatusOK)
		}),
		ConnState: func(_ net.Conn, st http.ConnState) {
			switch st {
			case http.StateIdle:
				select {
				case idle <- struct{}{}:
				default:
				}
			case http.StateClosed:
				select {
				case closed <- struct{}{}:
				default:
				}
			}
		},
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	if err := ui.Reload(t.Context(), sock, "/bin/tmux-agent"); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	if body := <-gotBody; !strings.Contains(body, "reload-sync(") {
		t.Errorf("body = %q, want reload-sync action", body)
	}
	if !<-gotClose {
		t.Errorf("request did not ask to close the connection (keep-alive enabled)")
	}
	select {
	case <-closed:
	case <-idle:
		t.Errorf("connection went idle instead of closing after send")
	case <-time.After(2 * time.Second):
		t.Errorf("timed out waiting for connection to close")
	}
}
