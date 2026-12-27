package gate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/influento/tmux-plugins/internal/lockfile"
)

func join(t *testing.T, d Dir, id string) {
	t.Helper()
	l, err := d.Join(Job{ID: id, Kind: Heavy, State: Running})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.Leave)
}

// A live job whose file or lock cannot be read hides no other job.
func TestJobsSkipsUnread(t *testing.T) {
	t.Parallel()
	d := Dir{Path: t.TempDir()}
	for _, id := range []string{"a", "b-corrupt", "c-lock", "d"} {
		join(t, d, id)
	}
	if err := os.WriteFile(d.file("b-corrupt", ".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(d.file("c-lock", ".lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", d.file("c-lock", ".lock")); err != nil { // a lock is never opened through one
		t.Fatal(err)
	}
	jobs, unread, err := d.Jobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].ID != "a" || jobs[1].ID != "d" {
		t.Errorf("jobs %+v, want a and d", jobs)
	}
	if len(unread) != 2 || unread[0].ID != "b-corrupt" || unread[1].ID != "c-lock" {
		t.Errorf("unread %+v, want b-corrupt and c-lock", unread)
	}
}

// Only an old, free lock with no job file goes: a new one may be a job's
// that joins, and gate.lock is every decision's.
func TestJobsRemovesOrphanLocks(t *testing.T) {
	t.Parallel()
	d := Dir{Path: t.TempDir()}
	old := time.Now().Add(-2 * orphanAge)
	for name, mtime := range map[string]time.Time{
		"orphan.lock": old, "held.lock": old, lockName: old, "new.lock": time.Now(),
	} {
		path := filepath.Join(d.Path, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	unlock, ok, err := lockfile.TryLock(d.file("held", ".lock"))
	if err != nil || !ok {
		t.Fatalf("lock held.lock: %v, %v", ok, err)
	}
	defer unlock()
	if _, _, err := d.Jobs(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"orphan.lock": false, "held.lock": true, lockName: true, "new.lock": true} {
		_, err := os.Stat(filepath.Join(d.Path, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if got := err == nil; got != want {
			t.Errorf("%s is there: %v, want %v", name, got, want)
		}
	}
}
