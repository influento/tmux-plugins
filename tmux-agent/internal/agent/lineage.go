package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/files"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// A run an agent starts (claude -p from a script the agent ran) knows no
// parent; only the process tree tells, and only while both run. So every
// hook leaves a note: its agent process (pid and start time, which tell it
// from a later process with the same pid) runs this session. A hook of a
// run reads the note of the agent process above its own, and records that
// session as the run's parent in the run's token tally. A run of a run
// finds its parent the same way.

// procLineage is the nearest agent process above the calling process and
// the nearest agent process above that one, each as pid-start; "" for
// none.
func procLineage(names []string, server int) (self, parent string) {
	return lineageFrom(os.Getppid(), names, server)
}

// lineageFrom is procLineage from process pid up.
func lineageFrom(pid int, names []string, server int) (self, parent string) {
	pid = proc.NearestAgentPid(pid, names, server)
	if pid <= 0 {
		return "", ""
	}
	p, err := proc.ReadProc(pid)
	if err != nil {
		return "", ""
	}
	self = procKey(p)
	if up := proc.NearestAgentPid(p.PPID, names, server); up > 0 {
		if q, err := proc.ReadProc(up); err == nil {
			parent = procKey(q)
		}
	}
	return self, parent
}

// procKey names a process for its note.
func procKey(p proc.Proc) string {
	if p.Start == "" {
		return ""
	}
	return strconv.Itoa(p.PID) + "-" + p.Start
}

func (e *Env) lineage(names []string) (self, parent string) {
	if e.NotesDir == "" || len(names) == 0 {
		return "", ""
	}
	if e.Lineage != nil {
		return e.Lineage(names)
	}
	return procLineage(names, e.server())
}

// noteSession notes that agent process self runs session.
func (e *Env) noteSession(a Agent, session, self string) {
	if self == "" || session == "" || strings.ContainsAny(session, "/\n ") {
		return
	}
	p := filepath.Join(e.NotesDir, self)
	note := a.Name() + " " + session
	if data, err := os.ReadFile(p); err == nil && string(data) == note {
		return
	}
	if err := os.MkdirAll(e.NotesDir, 0o700); err != nil {
		e.logf("note %s: %v", self, err)
		return
	}
	if err := files.Write(p, []byte(note)); err != nil {
		e.logf("note %s: %v", self, err)
	}
}

// noteParent records, in the token tally of a run's session, the session
// that agent process parent runs, unless the tally has a parent already.
func (e *Env) noteParent(ctx context.Context, a Agent, session, parent string) {
	if e.Store == nil || session == "" || parent == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(e.NotesDir, parent))
	if err != nil {
		return // the parent's agent left no note: no hook of it ran yet
	}
	pAgent, pSession, ok := strings.Cut(string(data), " ")
	if !ok || pSession == session {
		return
	}
	u, _, err := e.Store.LoadUsage(a.Name(), session)
	if err != nil && !store.IsDamagedJSON(err) {
		e.logf("parent of %s: %v", session, err)
		return
	}
	if u.Parent != "" {
		return
	}
	defer e.lock(ctx)()
	if u, err = e.loadUsage(a, session); err != nil {
		e.logf("parent of %s: %v", session, err)
		return
	}
	if u.Parent != "" {
		return
	}
	u.Parent, u.ParentAgent = pSession, pAgent
	if err := e.Store.SaveUsage(u); err != nil {
		e.logf("parent of %s: %v", session, err)
	}
}

func (e *Env) loadUsage(a Agent, session string) (store.Usage, error) {
	return e.Scan().LoadUsage(a, session)
}

// PruneNotes removes the notes of agent processes that no longer run.
func PruneNotes(dir string) error {
	des, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, de := range des {
		key := de.Name()
		if rest, ok := strings.CutPrefix(key, "."); ok {
			if k, _, ok := strings.Cut(rest, "."); ok {
				key = k
			}
		}
		pid, start, _ := strings.Cut(key, "-")
		if n, err := strconv.Atoi(pid); err == nil {
			if p, err := proc.ReadProc(n); err == nil && p.Start == start {
				continue // it runs: its note, or a write in flight
			}
		}
		if err := os.Remove(filepath.Join(dir, de.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
