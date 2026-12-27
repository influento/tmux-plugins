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
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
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

// A control character in what a row shows (a process's arguments, a
// schedule's text) shifts no field and ends no row; the row's own colours
// and lines stay.
func TestPickLinesControlCharacters(t *testing.T) {
	row := attention.PickRow{
		Target:  "=proj-a:1",
		Text:    "\x1b[38;2;1;2;3mname\x1b[0m",
		Kill:    "kill-1",
		Key:     "%1",
		Open:    true,
		Details: []string{"▣ awk -F\t x", "a\x00b\rc\x1b]d\u009be"},
	}
	f := strings.Split(ui.PickLines([]attention.PickRow{row}, "")[0], "\t")
	if len(f) != 11 {
		t.Fatalf("%d fields, want 11: %q", len(f), f)
	}
	if f[3] != "kill-1" || f[9] != "%1" {
		t.Errorf("kill %q, key %q, want kill-1, %%1", f[3], f[9])
	}
	lines := strings.Split(f[2], "\n")
	if len(lines) != 3 {
		t.Fatalf("%d lines, want 3: %q", len(lines), lines)
	}
	if lines[0] != row.Text {
		t.Errorf("line one %q, want %q", lines[0], row.Text)
	}
	for i, want := range []string{"▣ awk -F  x", "a b c ]d e"} {
		if got := strings.TrimSpace(ui.StripANSI(lines[i+1])); got != want {
			t.Errorf("detail %d: %q, want %q", i, got, want)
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

func TestRowWidthFallback(t *testing.T) {
	t.Parallel()
	want := sidebar.DefaultWidth - 1

	if got := ui.RowWidth(strings.NewReader("")); got != want {
		t.Errorf("non-file reader: got %d, want %d", got, want)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	if got := ui.RowWidth(r); got != want {
		t.Errorf("non-terminal file: got %d, want %d", got, want)
	}
}
