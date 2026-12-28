package snapshot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/applog"
)

// DefaultKeep is how many snapshots Write keeps when keep is 0.
const DefaultKeep = 20

// KeepAll, passed as keep to Write, skips pruning old snapshots.
const KeepAll = -1

// logLimit is the size at which the log moves to log.old.
const logLimit = 256 << 10

// maxProtected is the cap on snapshots pinned against replacement and pruning.
const maxProtected = 3

// nameLayout names a snapshot file after its time, so that names sort by
// time.
const nameLayout = "20060102T150405.000000000Z"

// Store is tmux-revive's folder: the snapshots, one scrollback file per
// pane, and a log of restores and skipped saves. Scrollback can hold
// tokens and keys, so the folder is 0700 and every file 0600.
type Store struct {
	Dir string
}

// Entry is one snapshot file.
type Entry struct {
	Path string
	Time time.Time
}

func (s *Store) snapDir() string       { return filepath.Join(s.Dir, "snapshots") }
func (s *Store) scrollDir() string     { return filepath.Join(s.Dir, "scrollback") }
func (s *Store) protectedFile() string { return filepath.Join(s.Dir, "protected") }

// snapName returns the base filename of path if path lies directly inside
// s.snapDir(), normalizing both with filepath.Abs so relative paths match.
func (s *Store) snapName(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	absDir, err := filepath.Abs(s.snapDir())
	if err != nil {
		return "", false
	}
	if filepath.Dir(absPath) != absDir {
		return "", false
	}
	name := filepath.Base(absPath)
	if name == "" || name == "." || name == ".." {
		return "", false
	}
	return name, true
}

func (s *Store) protectedNames() []string {
	b, err := os.ReadFile(s.protectedFile())
	if err != nil {
		return nil
	}
	var names []string
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(string(b), "\n") {
		name := strings.TrimSpace(line)
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

func (s *Store) protectedSet() map[string]bool {
	names := s.protectedNames()
	if len(names) == 0 {
		return nil
	}
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// Protected returns the paths of the protected snapshots, oldest first.
func (s *Store) Protected() []string {
	names := s.protectedNames()
	if len(names) == 0 {
		return nil
	}
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = filepath.Join(s.snapDir(), name)
	}
	return paths
}

// Protect pins a snapshot in this store so that later writes neither
// replace nor prune it. Up to maxProtected unique names are kept, newest
// last; entries whose files no longer exist are pruned before enforcing
// the cap. A path outside the store's snapshots folder is ignored.
func (s *Store) Protect(path string) error {
	name, ok := s.snapName(path)
	if !ok {
		return nil
	}
	var kept []string
	for _, existing := range s.protectedNames() {
		if existing == name || !exists(filepath.Join(s.snapDir(), existing)) {
			continue
		}
		kept = append(kept, existing)
	}
	kept = append(kept, name)
	if len(kept) > maxProtected {
		kept = kept[len(kept)-maxProtected:]
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return WriteAtomic(s.Dir, s.protectedFile(), []byte(strings.Join(kept, "\n")+"\n"))
}

// Unprotect removes path from the protected set if it is present.
func (s *Store) Unprotect(path string) error {
	name, ok := s.snapName(path)
	if !ok {
		return nil
	}
	names := s.protectedNames()
	idx := slices.Index(names, name)
	if idx < 0 {
		return nil
	}
	var kept []string
	for _, existing := range names {
		if existing == name || !exists(filepath.Join(s.snapDir(), existing)) {
			continue
		}
		kept = append(kept, existing)
	}
	if len(kept) == 0 {
		if err := os.Remove(s.protectedFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return WriteAtomic(s.Dir, s.protectedFile(), []byte(strings.Join(kept, "\n")+"\n"))
}

// Entries lists the snapshot files, oldest first.
func (s *Store) Entries() ([]Entry, error) {
	des, err := os.ReadDir(s.snapDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var es []Entry
	for _, de := range des {
		name, ok := strings.CutSuffix(de.Name(), ".json")
		if !ok || !de.Type().IsRegular() {
			continue
		}
		t, err := time.Parse(nameLayout, name)
		if err != nil {
			continue
		}
		es = append(es, Entry{Path: filepath.Join(s.snapDir(), de.Name()), Time: t})
	}
	slices.SortFunc(es, func(a, b Entry) int { return a.Time.Compare(b.Time) })
	return es, nil
}

// SnapshotPath resolves name to a snapshot file path: a bare file name
// is looked up in the store's snapshots folder; a path containing a
// separator is returned unchanged.
func (s *Store) SnapshotPath(name string) string {
	if !strings.ContainsRune(name, filepath.Separator) {
		return filepath.Join(s.snapDir(), name)
	}
	return name
}

// Load reads one snapshot file.
func (s *Store) Load(path string) (*Snapshot, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap Snapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if snap.Version != Version {
		return nil, fmt.Errorf("%s: format %d, want %d", filepath.Base(path), snap.Version, Version)
	}
	return &snap, nil
}

// Latest is the newest snapshot that can be read. ok is false when there
// is none.
func (s *Store) Latest() (snap *Snapshot, e Entry, ok bool, err error) {
	return s.newest(func(Entry) bool { return true })
}

// At is the newest snapshot taken at or before t.
func (s *Store) At(t time.Time) (snap *Snapshot, e Entry, ok bool, err error) {
	return s.newest(func(e Entry) bool { return !e.Time.After(t) })
}

// newest returns the newest readable snapshot whose entry passes keep. A
// file that cannot be read, such as one cut short by a crash, is passed
// over, with a line in the log: the caller then works from an older state,
// or from none.
func (s *Store) newest(keep func(Entry) bool) (*Snapshot, Entry, bool, error) {
	es, err := s.Entries()
	if err != nil {
		return nil, Entry{}, false, err
	}
	for i := len(es) - 1; i >= 0; i-- {
		if !keep(es[i]) {
			continue
		}
		snap, err := s.Load(es[i].Path)
		if err == nil {
			return snap, es[i], true, nil
		}
		// Load's error names the file.
		s.Logf(time.Now(), "snapshot skipped: %v", err)
	}
	return nil, Entry{}, false, nil
}

// Write saves snap as a new snapshot file, removes the file replace names
// (if not "" and not protected), and keeps the newest keep unprotected
// files (DefaultKeep when keep <= 0) plus any protected snapshots. The
// file appears whole or not at all. Once it is there the snapshot is
// saved: a removal that fails after that goes to the log, and the next
// Write tries again.
func (s *Store) Write(snap *Snapshot, replace string, keep int) (Entry, error) {
	dir := s.snapDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Entry{}, err
	}
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return Entry{}, err
	}
	es, err := s.Entries()
	if err != nil {
		return Entry{}, err
	}
	t := snap.Time.UTC()
	// Keep names strictly increasing across backward clock steps.
	if len(es) > 0 {
		if newest := es[len(es)-1].Time; !t.After(newest) {
			t = newest.Add(time.Nanosecond)
		}
	}
	if replace != "" {
		if name, ok := s.snapName(replace); ok && s.protectedSet()[name] {
			replace = ""
		}
	}
	path := filepath.Join(dir, t.Format(nameLayout)+".json")
	for exists(path) && path != replace {
		t = t.Add(time.Nanosecond)
		path = filepath.Join(dir, t.Format(nameLayout)+".json")
	}
	if err := WriteAtomic(dir, path, append(b, '\n')); err != nil {
		return Entry{}, err
	}
	var errs []error
	if replace != "" && replace != path {
		if err := os.Remove(replace); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	errs = append(errs, s.prune(keep))
	if err := errors.Join(errs...); err != nil {
		// errors.Join puts each error on a line of its own; the log has
		// one line per entry.
		s.Logf(snap.Time, "snapshot %s written, cleanup failed: %s", filepath.Base(path), strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	return Entry{Path: path, Time: t}, nil
}

func (s *Store) prune(keep int) error {
	if keep < 0 {
		return removeStaleTemps(s.snapDir())
	}
	if keep == 0 {
		keep = DefaultKeep
	}
	es, err := s.Entries()
	if err != nil {
		return err
	}
	protected := s.protectedSet()
	unprotected := make([]Entry, 0, len(es))
	for _, e := range es {
		if !protected[filepath.Base(e.Path)] {
			unprotected = append(unprotected, e)
		}
	}
	errs := []error{removeStaleTemps(s.snapDir())}
	for len(unprotected) > keep {
		if err := os.Remove(unprotected[0].Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
		unprotected = unprotected[1:]
	}
	return errors.Join(errs...)
}

// validID is a pane id safe as a file name.
var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ScrollbackPath is the scrollback file of the pane with this id.
func (s *Store) ScrollbackPath(id string) (string, error) {
	if !validID.MatchString(id) {
		return "", fmt.Errorf("invalid pane id %q", id)
	}
	return filepath.Join(s.scrollDir(), id+".txt"), nil
}

// WriteScrollback replaces the pane's scrollback file with data, unless it
// already holds exactly that. The new file lasts through a crash only once
// SyncScrollback ran: a capture writes many files, and a sync of the folder
// for each one doubles its time on the disk.
func (s *Store) WriteScrollback(id string, data []byte) (changed bool, err error) {
	path, err := s.ScrollbackPath(id)
	if err != nil {
		return false, err
	}
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(s.scrollDir(), 0o700); err != nil {
		return false, err
	}
	return true, replaceFile(s.scrollDir(), path, data)
}

// SyncScrollback makes the files WriteScrollback wrote last through a
// crash.
func (s *Store) SyncScrollback() error {
	return syncDir(s.scrollDir())
}

// PruneScrollback removes the scrollback files of panes that are neither
// live nor in a kept snapshot.
func (s *Store) PruneScrollback(live map[string]bool) error {
	keep, err := s.referenced()
	if err != nil {
		return err
	}
	des, err := os.ReadDir(s.scrollDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	errs := []error{removeStaleTemps(s.scrollDir())}
	for _, de := range des {
		id, ok := strings.CutSuffix(de.Name(), ".txt")
		if !ok || keep[id] || live[id] {
			continue
		}
		if err := os.Remove(filepath.Join(s.scrollDir(), de.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// referenced returns the pane ids in every snapshot kept.
func (s *Store) referenced() (map[string]bool, error) {
	es, err := s.Entries()
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, e := range es {
		snap, err := s.Load(e.Path)
		if err != nil {
			continue
		}
		for _, id := range paneIDs(snap) {
			ids[id] = true
		}
	}
	return ids, nil
}

// Logf appends a line to the log: restores, skipped saves, commands that
// could not be typed. It is where to look when something did not come
// back. Logging is best effort: a failure here never fails the caller.
func (s *Store) Logf(now time.Time, format string, args ...any) {
	applog.Append(filepath.Join(s.Dir, "log"), logLimit, now.Format(time.RFC3339)+" "+fmt.Sprintf(format, args...))
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// staleTemp is the age at which a temporary file is one a crash left
// behind: a write keeps its own for well under a second.
const staleTemp = time.Hour

// removeStaleTemps removes the temporary files that writes cut short by a
// crash left in dir.
func removeStaleTemps(dir string) error {
	des, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, de := range des {
		if !strings.HasPrefix(de.Name(), ".tmp-") {
			continue
		}
		fi, err := de.Info()
		if err != nil || time.Since(fi.ModTime()) < staleTemp {
			continue // gone already, or a write in progress
		}
		if err := os.Remove(filepath.Join(dir, de.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// WriteAtomic writes data to a temporary file in dir and renames it to
// path, so that a reader or a crash never sees half a file.
func WriteAtomic(dir, path string, data []byte) error {
	if err := replaceFile(dir, path, data); err != nil {
		return err
	}
	return syncDir(dir)
}

// replaceFile is WriteAtomic without the sync of dir, which a crash needs
// to keep the new name.
func replaceFile(dir, path string, data []byte) error {
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // gone after the rename; cleans up on failure
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
