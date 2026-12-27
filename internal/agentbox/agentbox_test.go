package agentbox

import (
	"bufio"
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
		{"non-numeric box name", "/user.slice/user-1000.slice/user@1000.service/agents.slice/agent-foo.scope", ""},
		{"zero pid box name", "/user.slice/user-1000.slice/user@1000.service/agents.slice/agent-0.scope", ""},
		{"empty pid box name", "/user.slice/user-1000.slice/user@1000.service/agents.slice/agent-.scope", ""},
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

func TestBoxName(t *testing.T) {
	t.Parallel()
	got := boxName(1234)
	if got != "agent-1234.scope" {
		t.Fatalf("boxName(1234) = %q, want %q", got, "agent-1234.scope")
	}
	if !Valid(got) {
		t.Errorf("Valid(%q) = false, want true", got)
	}
	if pid, ok := BoxPID(got); !ok || pid != 1234 {
		t.Errorf("BoxPID(%q) = (%d, %v), want (1234, true)", got, pid, ok)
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

func TestKillZombieLeaderTriggersForceKill(t *testing.T) {
	t.Parallel()
	slice := t.TempDir()
	box := "agent-78.scope"
	dir := filepath.Join(slice, box)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// A process in state Z still appears in cgroup.procs when its main thread
	// exited while non-leader threads remain alive. Kill must treat it as alive
	// and trigger the forced kill rather than returning nil early.
	cmd := exec.CommandContext(t.Context(), "true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Wait()
	})

	statPath := filepath.Join("/proc", strconv.Itoa(cmd.Process.Pid), "stat")
	deadline := time.Now().Add(time.Second)
	for {
		b, err := os.ReadFile(statPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), ") Z ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child did not enter Z state: %s", string(b))
		}
		time.Sleep(5 * time.Millisecond)
	}

	if !pidAlive(cmd.Process.Pid) {
		t.Fatalf("pidAlive(%d) = false for Z leader, want true", cmd.Process.Pid)
	}

	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	killPath := filepath.Join(dir, "cgroup.kill")
	if err := os.WriteFile(killPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := Kill(ctx, slice, box)
	if err == nil {
		t.Fatal("Kill succeeded while Z leader remained in cgroup.procs, want error")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Kill returned context.DeadlineExceeded, want survivor error: %v", err)
	}
	b, readErr := os.ReadFile(killPath)
	if readErr != nil || string(b) != "1" {
		t.Errorf("cgroup.kill = (%q, %v), want %q", string(b), readErr, "1")
	}
}

func TestKillEPERM(t *testing.T) {
	t.Parallel()
	if !errors.Is(syscall.Kill(1, 0), syscall.EPERM) {
		t.Skip("pid 1 is not EPERM in this environment")
	}
	slice := t.TempDir()
	box := "agent-79.scope"
	dir := filepath.Join(slice, box)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := Kill(ctx, slice, box)
	if !errors.Is(err, syscall.EPERM) {
		t.Fatalf("Kill(EPERM) = %v, want error wrapping EPERM", err)
	}
}

func startIgnoreSIGTERM(t *testing.T) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-c", `trap "" TERM; echo ready; exec sleep 60`)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("child readiness = (%q, %v), want ready", line, err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return cmd, done
}

func TestKillFallbackSIGKILL(t *testing.T) {
	t.Parallel()
	slice := t.TempDir()
	box := "agent-80.scope"
	dir := filepath.Join(slice, box)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd, done := startIgnoreSIGTERM(t)
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := Kill(ctx, slice, box); err != nil {
		t.Fatalf("Kill(fallback SIGKILL): %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("child did not exit after fallback SIGKILL")
	}
}

func TestKillVerifiesAfterCgroupKill(t *testing.T) {
	t.Parallel()
	slice := t.TempDir()
	box := "agent-81.scope"
	dir := filepath.Join(slice, box)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd, _ := startIgnoreSIGTERM(t)
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A plain file lets writeCgroupKill succeed without killing the process,
	// exercising the post-cgroup.kill verification failure path.
	killPath := filepath.Join(dir, "cgroup.kill")
	if err := os.WriteFile(killPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := Kill(ctx, slice, box)
	if err == nil {
		t.Fatal("Kill succeeded with survivor after cgroup.kill, want error")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Kill returned context.DeadlineExceeded, want survivor error: %v", err)
	}
	b, readErr := os.ReadFile(killPath)
	if readErr != nil || string(b) != "1" {
		t.Errorf("cgroup.kill = (%q, %v), want %q", string(b), readErr, "1")
	}
}

// stubBusctl puts a busctl first on PATH that runs the shell command move,
// with the process's cgroup file as $CGROUP, and answers with a job as
// systemd does. It returns the proc folder and that file.
func stubBusctl(t *testing.T, pid int, move string) (proc, cgroup string) {
	t.Helper()
	proc, bin := t.TempDir(), t.TempDir()
	cgroup = filepath.Join(proc, strconv.Itoa(pid), "cgroup")
	if err := os.Mkdir(filepath.Dir(cgroup), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cgroup, []byte("0::/app.slice/tmux.scope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\n" + move + "\necho 'o \"/org/freedesktop/systemd1/job/1\"'\n"
	if err := os.WriteFile(filepath.Join(bin, "busctl"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CGROUP", cgroup)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return proc, cgroup
}

func TestCreateFailsWhenTheProcessIsGone(t *testing.T) {
	proc, _ := stubBusctl(t, 42, `rm "$CGROUP"`)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, _, err := Create(ctx, proc, 42); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Create = %v, want fs.ErrNotExist", err)
	}
}

func TestCreateSeesAMoveAsTheContextEnds(t *testing.T) {
	// The FIFO holds Create inside its look at the cgroup, which gives the
	// old one, while the process moves and the context ends.
	proc, cgroup := stubBusctl(t, 42, `rm "$CGROUP" && mkfifo "$CGROUP.fifo" && ln -s "$CGROUP.fifo" "$CGROUP"`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		name, from string
		err        error
	}
	created := make(chan result, 1)
	go func() {
		name, from, err := Create(ctx, proc, 42)
		created <- result{name, from, err}
	}()

	moved := cgroup + ".moved"
	if err := os.WriteFile(moved, []byte("0::/agents.slice/agent-42.scope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var w *os.File
	for w == nil {
		var err error
		w, err = os.OpenFile(cgroup+".fifo", os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENXIO) {
			t.Fatal(err)
		}
		select {
		case r := <-created:
			t.Fatalf("Create ended before its look: %+v", r)
		case <-time.After(time.Millisecond):
		}
	}
	if err := os.Rename(moved, cgroup); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := w.WriteString("0::/app.slice/tmux.scope\n"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	want := result{name: "agent-42.scope", from: "/app.slice/tmux.scope"}
	if got := <-created; got != want {
		t.Errorf("Create = %+v, want %+v", got, want)
	}
}

func TestLeaveReturnsToALiveCgroup(t *testing.T) {
	proc, _ := stubBusctl(t, 42, "exit 1")
	root := t.TempDir()
	from := "/app.slice/tmux.scope"
	procs := filepath.Join(root, from, "cgroup.procs")
	if err := os.MkdirAll(filepath.Dir(procs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(procs, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Leave(t.Context(), proc, root, from, 42); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	b, err := os.ReadFile(procs)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "42" {
		t.Errorf("cgroup.procs = %q, want %q", b, "42")
	}
}

func TestLeaveMakesAScopeWhenTheCgroupIsGone(t *testing.T) {
	proc, cgroup := stubBusctl(t, 42, `case "$*" in
*" tmux-shell-42.scope "*" Slice s app.slice "*) echo "0::/app.slice/tmux-shell-42.scope" > "$CGROUP" ;;
*) exit 1 ;;
esac`)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := Leave(ctx, proc, t.TempDir(), "/app.slice/tmux.scope", 42); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	b, err := os.ReadFile(cgroup)
	if err != nil {
		t.Fatal(err)
	}
	if want := "0::/app.slice/tmux-shell-42.scope\n"; string(b) != want {
		t.Errorf("cgroup = %q, want %q", b, want)
	}
}
