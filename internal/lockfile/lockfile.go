// Package lockfile takes exclusive locks on files with flock(2). A lock
// goes with the process, so a holder that crashed never blocks the next.
package lockfile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// pollEvery is how often Lock tries again while another process holds the
// lock.
const pollEvery = 5 * time.Millisecond

// Lock takes the lock in the file at path, waiting until ctx ends.
func Lock(ctx context.Context, path string) (unlock func(), err error) {
	f, err := LockFile(ctx, path)
	if err != nil {
		return nil, err
	}
	return func() { release(f) }, nil
}

// LockFile is Lock for a holder that hands the lock on to a process it
// starts: it returns the open file that holds the lock, which goes to the
// child as one of exec.Cmd.ExtraFiles, where Inherit takes it. The lock is
// free once both have closed the file.
func LockFile(ctx context.Context, path string) (*os.File, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	var tick *time.Ticker // made at the first wait: most locks are free
	for {
		ok, err := try(f)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if ok {
			return f, nil
		}
		if tick == nil {
			tick = time.NewTicker(pollEvery)
			defer tick.Stop()
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, ctx.Err())
		case <-tick.C:
		}
	}
}

// Inherit takes the lock in the file at path from the parent process,
// which took it with LockFile and passed its file on as fd. It fails when
// fd is not that file, or when another process holds the lock. It marks fd
// close-on-exec, as open does.
func Inherit(fd uintptr, path string) (unlock func(), err error) {
	// Checked before fd becomes a file: closing one would close whatever
	// else the process has open there.
	var got syscall.Stat_t
	if err := syscall.Fstat(int(fd), &got); err != nil {
		return nil, fmt.Errorf("lock %s: inherited file %d: %w", path, fd, err)
	}
	want, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if st, ok := want.Sys().(*syscall.Stat_t); !ok || st.Dev != got.Dev || st.Ino != got.Ino {
		return nil, fmt.Errorf("lock %s: inherited file %d is another file", path, fd)
	}
	syscall.CloseOnExec(int(fd))
	f := os.NewFile(fd, path)
	// The parent's lock is on the open file both share: taking it again
	// changes nothing, and fails if the file came without it.
	ok, err := try(f)
	if err == nil && !ok {
		err = errors.New("another process holds it")
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: inherited file %d: %w", path, fd, err)
	}
	return func() { release(f) }, nil
}

// TryLock takes the lock in the file at path if it is free. ok is false
// when another process holds it.
func TryLock(path string) (unlock func(), ok bool, err error) {
	f, err := open(path)
	if err != nil {
		return nil, false, err
	}
	ok, err = try(f)
	if err != nil || !ok {
		_ = f.Close()
		if err != nil {
			err = fmt.Errorf("lock %s: %w", path, err)
		}
		return nil, false, err
	}
	return func() { release(f) }, true, nil
}

// release drops the flock before closing f. Closing alone leaves the lock
// held while another goroutine's forked child has not yet called execve and
// still shares the open file description.
func release(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

// try takes the lock on f without waiting. ok is false when another
// process holds it.
func try(f *os.File) (ok bool, err error) {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return false, nil
		}
		return false, err
	}
}

// open opens a lock file, 0600 in a 0700 folder, and never through a
// symlink. Go opens it close-on-exec, so a process started while the lock
// is held, such as a tmux server, never inherits it and holds it for good.
func open(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
}
