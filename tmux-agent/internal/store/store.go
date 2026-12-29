// Package store keeps what tmux-agent must remember across a tmux restart:
// one record per agent session, keyed by the agent and its session id, so a
// resumed conversation finds its flag and its window title again.
//
// Live state stays in tmux options and goes with the server. The records
// live in <state>/sessions/<agent>/<id>.json, mode 0600 in 0700 folders,
// and each subagent of a session in <state>/sessions/<agent>/<id>/subagents/.
// A record is never deleted: an ended session is marked with how it ended.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Session is what is kept about one agent session.
type Session struct {
	Agent      string `json:"agent"`
	ID         string `json:"session_id"`
	Transcript string `json:"transcript,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	State      string `json:"state,omitempty"`    // the last flag; empty for idle
	Reason     string `json:"reason,omitempty"`   // the flag's reason
	Title      string `json:"title,omitempty"`    // the window title it set
	OneShot    bool   `json:"one_shot,omitempty"` // a run of one prompt, which never goes on
	Pane       string `json:"pane,omitempty"`     // the pane it last ran in
	Started    int64  `json:"started,omitempty"`
	TurnEnded  int64  `json:"turn_ended,omitempty"` // the last real turn's end, unix ms
	Updated    int64  `json:"updated,omitempty"`
	Ended      int64  `json:"ended,omitempty"`
	End        string `json:"end,omitempty"`  // how it ended: exited, killed, unknown
	Exit       string `json:"exit,omitempty"` // exit code, or the signal that killed it
	// Task is the open task the session's pane was bound to (Task.Key),
	// so a resume after a restart binds its new pane again.
	Task string `json:"task,omitempty"`
	// Owner is the session of the agent that owned the session's agent,
	// so a resume after a restart is owned again.
	Owner string `json:"owner,omitempty"`
	// Box is the systemd scope (agent-<pid>.scope) the session ran in.
	Box string `json:"box,omitempty"`
}

// Store is the folder that holds the records.
type Store struct {
	Dir string
	// Log receives warnings about damaged records skipped while reading;
	// none when nil.
	Log func(format string, args ...any)
}

func (s *Store) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

// StateDir is tmux-agent's folder under $XDG_STATE_HOME.
func StateDir(getenv func(string) string) string {
	if d := getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "tmux-agent")
	}
	return filepath.Join(getenv("HOME"), ".local", "state", "tmux-agent")
}

// RuntimeDir is tmux-agent's folder for locks: under $XDG_RUNTIME_DIR, else
// a per-user folder in the temp directory.
func RuntimeDir(getenv func(string) string) string {
	if d := getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(d) {
		return filepath.Join(d, "tmux-agent")
	}
	return filepath.Join(os.TempDir(), "tmux-agent-"+strconv.Itoa(os.Getuid()))
}

// validName is an agent name or a session id safe as a file name.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidName reports whether s can name a record.
func ValidName(s string) bool { return validName.MatchString(s) }

func (s *Store) path(agent, id string) (string, error) {
	if !ValidName(agent) || !ValidName(id) {
		return "", fmt.Errorf("store: invalid record name %q/%q", agent, id)
	}
	return filepath.Join(s.Dir, "sessions", agent, id+".json"), nil
}

// Load reads a record. ok is false when there is none.
func (s *Store) Load(agent, id string) (sess Session, ok bool, err error) {
	p, err := s.path(agent, id)
	if err != nil {
		return Session{}, false, err
	}
	ok, err = load(p, &sess)
	if err != nil || !ok {
		return Session{}, false, err
	}
	return sess, true, nil
}

// Update reads a record, or starts one, applies fn and writes it back. The
// caller holds the lock, so two updates never interleave.
func (s *Store) Update(agent, id string, fn func(*Session)) error {
	sess, _, err := s.Load(agent, id)
	if err != nil {
		if !IsDamagedJSON(err) {
			return err
		}
		sess = Session{} // a damaged record is replaced
	}
	sess.Agent, sess.ID = agent, id
	fn(&sess)
	sess.Updated = time.Now().Unix()
	return s.save(sess)
}

// save writes a record whole. The write is atomic: a reader sees the old
// record or the new one.
func (s *Store) save(sess Session) error {
	p, err := s.path(sess.Agent, sess.ID)
	if err != nil {
		return err
	}
	return writeJSON(p, sess)
}

// load reads the JSON file at p into v. ok is false when there is none.
func load(p string, v any) (ok bool, err error) {
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("store: %s: %w", p, err)
	}
	return true, nil
}

// IsDamagedJSON reports whether err came from unmarshaling a corrupt JSON
// record (malformed syntax or an unexpected JSON type).
func IsDamagedJSON(err error) bool {
	if _, ok := errors.AsType[*json.SyntaxError](err); ok {
		return true
	}
	_, ok := errors.AsType[*json.UnmarshalTypeError](err)
	return ok
}

// writeJSON writes v to p, indented, as writeFile does.
func writeJSON(p string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(p, data)
}

// tempPrefix starts the name of each temp file writeFile makes.
const tempPrefix = ".tmp-"

// staleTemp is the age at which a temp file is one a killed process left:
// a write keeps its own for well under a second.
const staleTemp = time.Hour

// RemoveStaleTemps removes the temp files that writes cut short left below
// the store's folder.
func (s *Store) RemoveStaleTemps() error {
	var errs []error
	keep := func(err error) {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		keep(err)
		return errors.Join(errs...)
	}
	keep(fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			keep(err)
			return nil // the other folders are still walked
		}
		if !d.Type().IsRegular() || !strings.HasPrefix(d.Name(), tempPrefix) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			keep(err)
			return nil
		}
		if time.Since(fi.ModTime()) >= staleTemp {
			keep(root.Remove(p))
		}
		return nil
	}))
	keep(root.Close())
	return errors.Join(errs...)
}

// writeFile writes data and a newline to p through a synced temp file and a
// rename, so a reader sees the old file or the new one and a crash leaves no
// empty record. Folders are made 0700, the file 0600.
func writeFile(p string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), tempPrefix+"*")
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), p); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return nil
}

// ReplaceFile writes data to path, mode 0600, through a temp file and a
// rename, with no fsync: for what may be lost in a crash. The temp file's name
// starts with a dot, which no draft's copy does.
func ReplaceFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name()) // the error to tell is err
	}
	return err
}
