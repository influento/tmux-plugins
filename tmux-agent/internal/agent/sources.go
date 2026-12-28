package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"maps"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// The watcher's event sources: inotify for files, pidfds for processes,
// a datagram socket for the hooks. Each turns what it sees into a value
// on a channel, so the watcher waits in one select rather than polling
// these sources (short timers in watch.go handle screen-only states such
// as checkStartup, newChat and approvalCheck).

// fileMask is what a watched file or folder reports: writes, and entries
// that come, go or are renamed into place.
const fileMask = syscall.IN_MODIFY | syscall.IN_CLOSE_WRITE | syscall.IN_CREATE | syscall.IN_MOVED_TO |
	syscall.IN_DELETE | syscall.IN_DELETE_SELF | syscall.IN_MOVE_SELF

// fileWatch reports changes to a set of files and folders. A folder's
// entries pass a filter of its own.
type fileWatch struct {
	fd      int
	f       *os.File
	mu      sync.Mutex
	closed  bool           // fd's number may be another file's
	byPath  map[string]int // path → watch descriptor
	byWd    map[int]watched
	changes chan string // the path whose watch fired
}

type watched struct {
	path string
	keep func(name string) bool // nil: every entry
}

func newFileWatch() (*fileWatch, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if err != nil {
		return nil, err
	}
	w := &fileWatch{
		fd: fd, f: os.NewFile(uintptr(fd), "inotify"),
		byPath: map[string]int{}, byWd: map[int]watched{}, changes: make(chan string, 64),
	}
	go w.read()
	return w, nil
}

// set makes the watched paths exactly those given, with their filters. A
// path that does not exist yet is left out; a later set adds it. After a
// close it does nothing.
func (w *fileWatch) set(paths map[string]func(string) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	for path, wd := range w.byPath {
		if _, ok := paths[path]; !ok {
			_, _ = syscall.InotifyRmWatch(w.fd, uint32(wd&math.MaxUint32)) // gone already: nothing to remove
			delete(w.byPath, path)
			delete(w.byWd, wd)
		}
	}
	for path, keep := range paths {
		if path == "" {
			continue
		}
		wd, err := syscall.InotifyAddWatch(w.fd, path, fileMask)
		if err != nil {
			continue // not there yet
		}
		w.byPath[path] = wd
		w.byWd[wd] = watched{path: path, keep: keep}
	}
}

// read sends the path of each watch that fires and passes its filter,
// until the watch closes.
func (w *fileWatch) read() {
	buf := make([]byte, 64<<10)
	for {
		n, err := w.f.Read(buf)
		if err != nil {
			return // closed
		}
		w.handle(buf[:n])
	}
}

// handle reports the changes in buf, the events of one read.
func (w *fileWatch) handle(buf []byte) {
	for off := 0; off+syscall.SizeofInotifyEvent <= len(buf); {
		// Field by field: Go pads syscall.InotifyEvent past the header's
		// size, so a cast would reach over the end of buf.
		wd := int(binary.NativeEndian.Uint32(buf[off:]))
		mask := binary.NativeEndian.Uint32(buf[off+4:])
		size := int(binary.NativeEndian.Uint32(buf[off+12:]))
		start := off + syscall.SizeofInotifyEvent
		off = start + size
		if mask&syscall.IN_Q_OVERFLOW != 0 || off > len(buf) {
			w.reportAll()
			continue
		}
		name := strings.TrimRight(string(buf[start:off]), "\x00")
		w.mu.Lock()
		wt, ok := w.byWd[wd]
		if ok && mask&syscall.IN_IGNORED != 0 {
			// The file went: a later set watches what takes its place.
			delete(w.byWd, wd)
			delete(w.byPath, wt.path)
		}
		w.mu.Unlock()
		if !ok || (name != "" && wt.keep != nil && !wt.keep(name)) {
			continue
		}
		select {
		case w.changes <- wt.path:
		default: // the watcher has changes to look at already
		}
	}
}

// reportAll reports every watched path, for events that were lost. On a
// full channel it takes the place of older changes: the watcher acts on
// which path changed, so none may be left out.
func (w *fileWatch) reportAll() {
	w.mu.Lock()
	paths := slices.Collect(maps.Keys(w.byPath))
	w.mu.Unlock()
	for _, path := range paths {
		for sent := false; !sent; {
			select {
			case w.changes <- path:
				sent = true
			default:
				select {
				case <-w.changes:
				default: // the watcher took one meanwhile
				}
			}
		}
	}
}

func (w *fileWatch) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.closed = true
	_ = w.f.Close()
}

// WatchFolder sends on changes when an entry of dir that keep passes is
// written, made, renamed into place or removed, until stop; one value can
// stand for several changes.
func WatchFolder(dir string, keep func(name string) bool) (changes <-chan string, stop func(), err error) {
	w, err := newFileWatch()
	if err != nil {
		return nil, nil, err
	}
	w.set(map[string]func(string) bool{dir: keep})
	w.mu.Lock()
	_, ok := w.byPath[dir]
	w.mu.Unlock()
	if !ok {
		w.close()
		return nil, nil, &os.PathError{Op: "watch", Path: dir, Err: syscall.ENOENT}
	}
	return w.changes, w.close, nil
}

// exitWatch reports when processes end, through pidfds: a pidfd turns
// readable when its process exits.
type exitWatch struct {
	mu     sync.Mutex
	want   map[int]bool // the processes to watch
	files  map[int]*os.File
	again  *time.Timer // opens the pidfds that failed; nil for none
	exited chan int
}

func newExitWatch() *exitWatch {
	return &exitWatch{files: map[int]*os.File{}, exited: make(chan int, 16)}
}

// sysPidfdOpen is pidfd_open(2), the same number on amd64 and arm64.
const sysPidfdOpen = 434

// pidfdRetry is how long after a pidfd that could not be opened (no free
// file descriptor, no memory) the next try comes.
const pidfdRetry = 250 * time.Millisecond

// set makes the watched processes exactly pids. One already gone is
// reported at once.
func (x *exitWatch) set(pids []int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.want = map[int]bool{}
	for _, pid := range pids {
		x.want[pid] = true
	}
	for pid, f := range x.files {
		if !x.want[pid] {
			_ = f.Close() // ends its wait
			delete(x.files, pid)
		}
	}
	x.open()
}

// open opens the pidfds that are missing, and tries again later while one
// fails for another reason than that its process is gone. The caller holds
// the lock.
func (x *exitWatch) open() {
	if x.again != nil {
		x.again.Stop()
		x.again = nil
	}
	failed := false
	for pid := range x.want {
		if _, ok := x.files[pid]; ok || pid <= 0 {
			continue
		}
		fd, _, errno := syscall.Syscall(sysPidfdOpen, uintptr(pid), 0, 0)
		if errno == syscall.ESRCH {
			delete(x.want, pid) // no retry reports it again
			x.report(pid)
			continue
		}
		if errno != 0 {
			failed = true
			continue
		}
		if err := syscall.SetNonblock(int(fd), true); err != nil {
			_ = syscall.Close(int(fd))
			continue
		}
		f := os.NewFile(fd, "pidfd")
		x.files[pid] = f
		go x.wait(pid, f)
	}
	if failed {
		x.again = time.AfterFunc(pidfdRetry, func() {
			x.mu.Lock()
			defer x.mu.Unlock()
			x.open()
		})
	}
}

// wait reports pid once its pidfd turns readable; a close ends the wait
// without a report.
func (x *exitWatch) wait(pid int, f *os.File) {
	rc, err := f.SyscallConn()
	if err != nil {
		return
	}
	// The poller is edge-triggered and forgets a readiness that came
	// before the wait, so each try asks the pidfd itself.
	if err := rc.Read(readable); err == nil {
		x.report(pid)
	}
}

// readable reports whether fd can be read now, without waiting.
func readable(fd uintptr) bool {
	p := struct {
		fd              int32
		events, revents int16
	}{fd: int32(fd & math.MaxInt32), events: pollIn}
	var now syscall.Timespec
	n, _, errno := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&p)), 1, uintptr(unsafe.Pointer(&now)), 0, 0, 0)
	return errno == 0 && n == 1 && p.revents&pollIn != 0
}

const pollIn = 0x1 // POLLIN

func (x *exitWatch) report(pid int) {
	select {
	case x.exited <- pid:
	default: // the watcher looks at every process again anyway
	}
}

func (x *exitWatch) close() { x.set(nil) }

// WaitExit returns once process pid exited, or ctx ended.
func WaitExit(ctx context.Context, pid int) {
	x := newExitWatch()
	defer x.close()
	x.set([]int{pid})
	select {
	case <-x.exited:
	case <-ctx.Done():
	}
}

// Wakes are what a hook tells a pane's watcher, one word per datagram.
const (
	wakePing = "ping" // only: is a watcher there?
	wakeScan = "scan" // something the watcher follows may have changed
	wakeLook = "look" // the pane changed: look, without the runs
)

// watchSocket is where the watcher of pane on the tmux server in $TMUX
// listens; "" outside tmux. The server's pid keeps two servers' panes
// apart.
func watchSocket(getenv func(string) string, pane string) string {
	server := strings.Split(getenv("TMUX"), ",")
	if pane == "" || len(server) < 2 || server[1] == "" {
		return ""
	}
	return filepath.Join(store.RuntimeDir(getenv), "watch-"+server[1]+"-"+strings.TrimPrefix(pane, "%")+".sock")
}

// wakeWriteTimeout bounds a wake datagram write so a stopped watcher
// whose socket queue is full cannot block a hook or a caller holding the lock.
const wakeWriteTimeout = 100 * time.Millisecond

// wake sends word to the watcher of pane and reports whether one took it.
func (e *Env) wake(pane, word string) bool {
	path := watchSocket(e.getenv, pane)
	if path == "" {
		return false
	}
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return false
	}
	defer func() { _ = c.Close() }()
	if err := c.SetWriteDeadline(time.Now().Add(wakeWriteTimeout)); err != nil {
		return false
	}
	_, err = c.Write([]byte(word))
	return err == nil
}

// ErrWatched is a pane that has a live watcher already.
var ErrWatched = errors.New("the pane has a watcher")

// listenWakes takes the pane's watch socket for as long as the watcher
// lives: a lock next to it makes the watcher the pane's only one
// (ErrWatched otherwise), and a socket left by one that is gone is
// replaced. release removes the socket and lets the lock go.
func listenWakes(path string) (conn *net.UnixConn, release func(), err error) {
	unlock, ok, err := lockfile.TryLock(path + ".lock")
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, ErrWatched
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		unlock()
		return nil, nil, err
	}
	conn, err = net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return conn, func() {
		_ = conn.Close()
		_ = os.Remove(path)
		unlock()
	}, nil
}

// server is the pid of the tmux server the calling process runs under,
// from $TMUX (socket,pid,session); 0 outside tmux. Every pane's first
// process is its child.
func (e *Env) server() int {
	f := strings.Split(e.getenv("TMUX"), ",")
	if len(f) < 2 {
		return 0
	}
	return atoi(f[1])
}
