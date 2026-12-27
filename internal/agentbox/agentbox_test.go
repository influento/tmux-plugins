package agentbox

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInCgroup(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, file, want string }{
		{"a box", "/user.slice/user-1000.slice/user@1000.service/agents.slice/agent-42.scope", "agent-42.scope"},
		{"a cgroup below a box", "/user.slice/user-1000.slice/user@1000.service/agents.slice/agent-42.scope/sub", "agent-42.scope"},
		{"an app's scope", "/user.slice/user-1000.slice/user@1000.service/app.slice/app-foot.scope", ""},
		{"a scope named agent- elsewhere", "/user.slice/user-1000.slice/user@1000.service/app.slice/agent-1.scope", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := InCgroup(tt.file); got != tt.want {
				t.Errorf("InCgroup = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidAndBoxPID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		box     string
		wantPID int
		wantOK  bool
	}{
		{"valid", "agent-1234.scope", 1234, true},
		{"zero pid", "agent-0.scope", 0, false},
		{"negative pid", "agent--1.scope", 0, false},
		{"non-numeric", "agent-abc.scope", 0, false},
		{"path traversal", "../agent-1.scope", 0, false},
		{"wrong prefix", "tmux-shell-123.scope", 0, false},
		{"wrong suffix", "agent-123.service", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Valid(tt.box); got != tt.wantOK {
				t.Errorf("Valid(%q) = %v, want %v", tt.box, got, tt.wantOK)
			}
			pid, ok := BoxPID(tt.box)
			if pid != tt.wantPID || ok != tt.wantOK {
				t.Errorf("BoxPID(%q) = (%d, %v), want (%d, %v)", tt.box, pid, ok, tt.wantPID, tt.wantOK)
			}
		})
	}
}

func TestSliceDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	slice := filepath.Join(root, "user.slice/user-1000.slice/user@1000.service", Slice)
	if err := os.MkdirAll(slice, 0o755); err != nil {
		t.Fatal(err)
	}
	self := "/user.slice/user-1000.slice/user@1000.service/app.slice/tmux.service"
	if got := SliceDir(root, self); got != slice {
		t.Errorf("SliceDir = %q, want %q", got, slice)
	}
	if got := SliceDir(root, "/system.slice/sshd.service"); got != "" {
		t.Errorf("SliceDir outside user manager = %q, want empty", got)
	}
}

func TestListAndPIDs(t *testing.T) {
	t.Parallel()
	slice := t.TempDir()
	for _, name := range []string{"agent-10.scope", "agent-2.scope", "not-a-box.scope"} {
		if err := os.MkdirAll(filepath.Join(slice, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(slice, "agent-10.scope", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slice, "agent-10.scope", "cgroup.procs"), []byte("300\n100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slice, "agent-10.scope", "sub", "cgroup.procs"), []byte("200\n100\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := List(slice)
	if err != nil {
		t.Fatal(err)
	}
	wantBoxes := []string{"agent-10.scope", "agent-2.scope"}
	if !slices.Equal(got, wantBoxes) {
		t.Errorf("List = %v, want %v", got, wantBoxes)
	}

	pids, err := PIDs(slice, "agent-10.scope")
	if err != nil {
		t.Fatal(err)
	}
	wantPIDs := []int{100, 200, 300}
	if !slices.Equal(pids, wantPIDs) {
		t.Errorf("PIDs = %v, want %v", pids, wantPIDs)
	}

	missing, err := PIDs(slice, "agent-999.scope")
	if err != nil || len(missing) != 0 {
		t.Errorf("PIDs(missing) = (%v, %v), want (nil, nil)", missing, err)
	}
}

func TestMove(t *testing.T) {
	t.Parallel()
	slice := t.TempDir()
	dst := filepath.Join(slice, "agent-20.scope")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	procsPath := filepath.Join(dst, "cgroup.procs")
	if err := os.WriteFile(procsPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Move(slice, "agent-20.scope", []int{42}); err != nil {
		t.Fatalf("Move: %v", err)
	}
	b, err := os.ReadFile(procsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != "42" {
		t.Errorf("cgroup.procs = %q, want %q", string(b), "42")
	}

	if err := Move(slice, "agent-999.scope", []int{42}); err == nil {
		t.Error("Move to missing box succeeded, want error")
	}
}

func TestMoveFailsWhenTheBoxGoes(t *testing.T) {
	t.Parallel()
	slice := t.TempDir()
	dst := filepath.Join(slice, "agent-20.scope")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	// A FIFO holds Move inside its loop: it blocks until the test reads,
	// and more pids than a pipe takes (64 KiB) keep it from finishing first.
	procsPath := filepath.Join(dst, "cgroup.procs")
	if err := syscall.Mkfifo(procsPath, 0o600); err != nil {
		t.Fatal(err)
	}
	moved := make(chan error, 1)
	go func() { moved <- Move(slice, "agent-20.scope", slices.Repeat([]int{math.MaxInt}, 5000)) }()

	r, err := os.Open(procsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := os.Rename(dst, filepath.Join(slice, "gone")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Fatal(err)
	}
	if err := <-moved; !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Move = %v, want fs.ErrNotExist", err)
	}
}

func TestKill(t *testing.T) {
	t.Parallel()
	slice := t.TempDir()
	box := "agent-77.scope"
	dir := filepath.Join(slice, box)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), "sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
	})

	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := Kill(ctx, slice, box); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("child did not exit after Kill")
	}
}
