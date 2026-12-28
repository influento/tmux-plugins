package agent

import (
	"encoding/binary"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
)

// changed waits for the file watch to report path; got reports another.
func changed(t *testing.T, w *fileWatch, path string) {
	t.Helper()
	select {
	case got := <-w.changes:
		if got != path {
			t.Fatalf("change of %q, want %q", got, path)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no change of %q", path)
	}
}

// drain takes what the file watch reports until it is quiet: one write
// can fire a watch more than once.
func drain(w *fileWatch) {
	for {
		select {
		case <-w.changes:
		case <-time.After(100 * time.Millisecond):
			return
		}
	}
}

// quiet checks the file watch reports nothing for a moment.
func quiet(t *testing.T, w *fileWatch) {
	t.Helper()
	select {
	case got := <-w.changes:
		t.Fatalf("change of %q, want none", got)
	case <-time.After(100 * time.Millisecond):
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A file watch reports writes to a file, entries of a folder that pass its
// filter, a file that comes after a set and a file put in place of one.
func TestFileWatch(t *testing.T) {
	dir := t.TempDir()
	file, folder := filepath.Join(dir, "t.jsonl"), filepath.Join(dir, "git")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := newFileWatch()
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	set := func() {
		w.set(map[string]func(string) bool{file: nil, folder: func(name string) bool { return name == "HEAD" }})
	}
	set()
	quiet(t, w)

	write(t, file, "one") // not there at the set: none
	quiet(t, w)
	set()
	write(t, file, "two")
	changed(t, w, file)
	drain(w)

	write(t, filepath.Join(folder, "index"), "x")
	quiet(t, w)
	write(t, filepath.Join(folder, "HEAD"), "ref: refs/heads/b")
	changed(t, w, folder)
	drain(w)

	// A rename into place, as git and editors write.
	write(t, file+".new", "three")
	if err := os.Rename(file+".new", file); err != nil {
		t.Fatal(err)
	}
	changed(t, w, file) // the old file's watch ends
	drain(w)
	set()
	write(t, file, "four")
	changed(t, w, file)

	w.set(nil)
	drain(w)
	write(t, file, "five")
	quiet(t, w)
}

// A set after the close, and a second close, do nothing: the descriptor's
// number can be another file watch's by then.
func TestFileWatchSetAfterClose(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.jsonl")
	write(t, file, "one")
	watch := func() *fileWatch {
		t.Helper()
		w, err := newFileWatch()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.close)
		w.set(map[string]func(string) bool{file: nil})
		return w
	}
	closed, other := watch(), watch()
	closed.close()
	closed.close()
	closed.fd = other.fd // as when the kernel gives the number out again

	closed.set(nil)
	quiet(t, other) // a removed watch reports its path once
	write(t, file, "two")
	changed(t, other, file)
}

// inotifyEvent is an event as the kernel writes it, with no name after it.
func inotifyEvent(ev syscall.InotifyEvent) []byte {
	var b []byte
	for _, field := range []uint32{uint32(ev.Wd), ev.Mask, ev.Cookie, ev.Len} {
		b = binary.NativeEndian.AppendUint32(b, field)
	}
	return b
}

// Events lost to a full kernel queue, or cut short in a read, could be of
// any watched path: the file watch reports every one, also when the
// watcher is behind on its changes.
func TestFileWatchLostEvents(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   syscall.InotifyEvent
	}{
		{"queue overflow", syscall.InotifyEvent{Wd: -1, Mask: syscall.IN_Q_OVERFLOW}},
		{"name past the read", syscall.InotifyEvent{Wd: 1, Mask: syscall.IN_CREATE, Len: 16}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file, folder := filepath.Join(dir, "t.jsonl"), filepath.Join(dir, "git")
			write(t, file, "one")
			if err := os.Mkdir(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			w, err := newFileWatch()
			if err != nil {
				t.Fatal(err)
			}
			defer w.close()
			w.set(map[string]func(string) bool{file: nil, folder: func(string) bool { return false }})
			for range cap(w.changes) {
				w.changes <- "earlier"
			}

			w.handle(inotifyEvent(tc.ev))
			got := map[string]bool{}
			for len(w.changes) > 0 {
				got[<-w.changes] = true
			}
			if !got[file] || !got[folder] {
				t.Errorf("reported %v, want %q and %q", got, file, folder)
			}
		})
	}
}

// An exit watch reports a process that ends, and one gone already; one
// taken out of the watch is not reported.
func TestExitWatch(t *testing.T) {
	start := func() *exec.Cmd {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd
	}
	exited := func(x *exitWatch, pid int) {
		t.Helper()
		select {
		case got := <-x.exited:
			if got != pid {
				t.Fatalf("exit of %d, want %d", got, pid)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no exit of %d", pid)
		}
	}
	x := newExitWatch()
	defer x.close()

	a, b := start(), start()
	x.set([]int{a.Process.Pid, b.Process.Pid})
	_ = a.Process.Kill()
	_ = a.Wait()
	exited(x, a.Process.Pid)

	x.set(nil)
	_ = b.Process.Kill()
	_ = b.Wait()
	select {
	case got := <-x.exited:
		t.Fatalf("exit of %d after it left the watch", got)
	case <-time.After(100 * time.Millisecond):
	}

	x.set([]int{b.Process.Pid}) // reaped: no such process
	exited(x, b.Process.Pid)
}

// A process whose pidfd cannot be opened is not reported while it lives,
// and is once it is gone. A thread stands in for it: pidfd_open refuses
// one that does not lead its process, with another error than ESRCH.
func TestExitWatchOpenFails(t *testing.T) {
	t.Parallel()
	tid, end := startThread(t)
	x := newExitWatch()
	defer x.close()

	x.set([]int{tid})
	select {
	case got := <-x.exited:
		t.Fatalf("exit of %d, which still runs", got)
	default: // set reports before it returns
	}

	end()
	select {
	case got := <-x.exited:
		if got != tid {
			t.Fatalf("exit of %d, want %d", got, tid)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no exit of %d", tid)
	}
}

// startThread starts a thread of the test process, not its first one,
// that lives until end.
func startThread(t *testing.T) (tid int, end func()) {
	t.Helper()
	tids, done := make(chan int), make(chan struct{})
	var run func()
	run = func() {
		// Never unlocked: the thread ends with its goroutine.
		runtime.LockOSThread()
		if id := syscall.Gettid(); id != os.Getpid() {
			tids <- id
		} else {
			go run() // on another thread, as this one is taken
		}
		<-done
	}
	go run()
	end = sync.OnceFunc(func() { close(done) })
	t.Cleanup(end)
	return <-tids, end
}

// A pane has one watcher: a second gets ErrWatched while the first lives,
// and the socket after it goes. Wakes reach the watcher.
func TestListenWakes(t *testing.T) {
	dir, err := os.MkdirTemp("", "tw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	getenv := func(k string) string {
		return map[string]string{"TMUX": "/s,4242,0", "XDG_RUNTIME_DIR": dir}[k]
	}
	e := &Env{Getenv: getenv, Pane: "%7"}
	path := watchSocket(getenv, "%7")
	if path != filepath.Join(dir, "tmux-agent", "watch-4242-7.sock") {
		t.Fatalf("socket %q", path)
	}
	if e.wake("%7", wakePing) {
		t.Fatal("a wake with no watcher was taken")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, path, "") // left by a watcher that crashed

	conn, release, err := listenWakes(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := listenWakes(path); !errors.Is(err, ErrWatched) {
		t.Fatalf("second watcher: %v, want ErrWatched", err)
	}
	if !e.wake("%7", wakeScan) {
		t.Fatal("the wake was not taken")
	}
	buf := make([]byte, 16)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != wakeScan {
		t.Fatalf("read %q, %v; want %q", buf[:n], err, wakeScan)
	}

	release()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket after release: %v", err)
	}
	if e.wake("%7", wakePing) {
		t.Error("a wake was taken after the watcher went")
	}
	_, release, err = listenWakes(path)
	if err != nil {
		t.Fatalf("watcher after the first went: %v", err)
	}
	release()
}

// A stopped watcher whose socket queue is full does not block wake.
func TestWakeFullQueueDoesNotBlock(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "tw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	getenv := func(k string) string {
		return map[string]string{"TMUX": "/s,4242,0", "XDG_RUNTIME_DIR": dir}[k]
	}
	e := &Env{Getenv: getenv, Pane: "%7"}
	path := watchSocket(getenv, "%7")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	_, release, err := listenWakes(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)

	// Fill the receiver's datagram queue without reading from it. Use a
	// fresh sender whenever one fills its own send buffer, stopping once a
	// fresh sender gets EAGAIN on its first non-blocking send.
	addr := &net.UnixAddr{Name: path, Net: "unixgram"}
	filled := false
	for range 64 {
		c, err := net.DialUnix("unixgram", nil, addr)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := c.SyscallConn()
		if err != nil {
			_ = c.Close()
			t.Fatal(err)
		}
		sent := 0
		var sendErr error
		if err := raw.Control(func(fd uintptr) {
			for range 100000 {
				if err := syscall.Sendto(int(fd), []byte("x"), syscall.MSG_DONTWAIT, nil); err != nil {
					sendErr = err
					return
				}
				sent++
			}
		}); err != nil {
			_ = c.Close()
			t.Fatal(err)
		}
		_ = c.Close()
		if sent == 0 && (errors.Is(sendErr, syscall.EAGAIN) || errors.Is(sendErr, syscall.EWOULDBLOCK)) {
			filled = true
			break
		}
	}
	if !filled {
		t.Fatal("could not fill receiver socket queue")
	}

	start := time.Now()
	if e.wake("%7", wakeLook) {
		t.Fatal("wake succeeded on a full socket queue")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("wake took %v on a full queue, want bounded by wakeWriteTimeout", elapsed)
	}
}
