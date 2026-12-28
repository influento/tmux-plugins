package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
)

// PastSession is a session that can go on: what the resume popup shows
// and searches. "" and 0 are unknown.
type PastSession struct {
	Agent   string `json:"agent"`
	Session string `json:"session"`
	Window  string `json:"window,omitempty"` // the name of the window it last ran in
	// OwnName: Window is a name the user or a caller gave, which the launcher
	// cannot know; one that a run gave is in the session's record.
	OwnName bool `json:"-"`
	// Repo is the repository of Dir, the folder it resumes in (a worktree's
	// is its main checkout's name); outside git the folder itself, from ~.
	Repo   string `json:"repo"`
	Branch string `json:"branch,omitempty"`
	Dir    string `json:"dir"`
	Model  string `json:"model,omitempty"`
	// ModelName is the model's short name, and Effort its effort's level.
	ModelName string `json:"-"`
	Effort    int    `json:"-"`
	Context   int    `json:"context,omitempty"` // the share of its context used, in percent
	// The first and the last prompt, and the last turn's answer.
	First  string    `json:"first_prompt"`
	Last   string    `json:"last_prompt"`
	Answer string    `json:"last_answer,omitempty"`
	At     time.Time `json:"at"` // of the last prompt or answer
}

// reviewerRoles matches the roles of the agents that review for a tool:
// nobody goes on with a review that is over.
const reviewerRoles = "*reviewer"

// PastSessions are the sessions of every agent last used at or after
// since that can go on, the newest first: none that runs in a pane now, no
// run of one prompt, no reviewer's, and none without a prompt, or whose
// folder is gone. log names the windows of sessions whose transcript does
// not. An agent whose transcripts cannot be listed costs only its own
// sessions: the others' come with its error.
func (e *Env) PastSessions(ctx context.Context, since time.Time, log events.Log) ([]PastSession, error) {
	// All that is slow starts at once: the log, the processes, and each
	// agent's list of transcripts.
	windows := sync.OnceValue(func() map[string]string { return e.lastWindows(log) })
	running := sync.OnceValues(func() (map[string]bool, error) { return e.runningSessions(ctx) })
	kept := e.loadPast()
	places := &places{byDir: map[string]func() place{}, limits: map[[3]string]func() int64{}, home: e.getenv("HOME")}
	agents := e.Registry.Agents()
	var (
		mu   sync.Mutex
		out  []PastSession
		errs = make([]error, len(agents)+1) // each agent's, then the context's
		wg   sync.WaitGroup
		slot = make(chan struct{}, runtime.GOMAXPROCS(0))
	)
	wg.Go(func() { windows() })
	wg.Go(func() { _, _ = running() })
	for i, a := range agents {
		ur, ok := a.(UsageReader)
		if !ok {
			continue
		}
		wg.Go(func() {
			files, err := ur.Transcripts(e.getenv)
			runs, rerr := running()
			if rerr != nil {
				return // the whole list's error, below
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s: %w", a.Name(), err)
				return
			}
			for _, sf := range files {
				// A transcript is written at each prompt and answer, so one
				// not written since has none.
				fi, err := os.Stat(sf.Transcript)
				if err != nil || fi.ModTime().Before(since) || runs[sf.Session] {
					continue
				}
				// The slot comes before the goroutine: a week of transcripts
				// is no goroutine each.
				select {
				case slot <- struct{}{}:
				case <-ctx.Done():
					return
				}
				wg.Go(func() {
					defer func() { <-slot }()
					if ctx.Err() != nil {
						return
					}
					p, ok := e.pastSession(ctx, a, sf, kept.read(a, sf.Transcript, fi), places, windows)
					if !ok || p.At.Before(since) {
						return
					}
					mu.Lock()
					defer mu.Unlock()
					out = append(out, p)
				})
			}
		})
	}
	wg.Wait()
	// Without the running sessions the list would offer one that runs.
	if _, err := running(); err != nil {
		return nil, err
	}
	errs[len(agents)] = ctx.Err()
	err := errors.Join(errs...)
	kept.save(err == nil)
	slices.SortFunc(out, func(x, y PastSession) int {
		return cmp.Or(y.At.Compare(x.At), cmp.Compare(x.Session, y.Session))
	})
	return out, err
}

// pastSession reads one session; ok is false for one that cannot go on,
// or that nobody would go on with.
func (e *Env) pastSession(ctx context.Context, a Agent, sf SessionFiles, read func() (pastRead, error), places *places, windows func() map[string]string) (p PastSession, ok bool) {
	if _, can := ReviveCommand(a, sf.Session); !can {
		return p, false
	}
	r, err := read()
	if err != nil {
		e.logf("resume: %s: %v", sf.Transcript, err)
		return p, false
	}
	rec, _, err := e.Store.Load(a.Name(), sf.Session)
	if err != nil {
		e.logf("resume: %v", err) // the transcript alone, then
	}
	if review, _ := path.Match(reviewerRoles, r.Role); review || r.First == "" || r.OneShot || rec.OneShot {
		return p, false
	}
	dir := cmp.Or(r.Dir, rec.Cwd)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return p, false
	}
	at := places.of(ctx, dir)
	p = PastSession{
		Agent: a.Name(), Session: sf.Session, Dir: dir, Repo: at.repo,
		Branch: cmp.Or(r.Branch, at.branch), Window: r.Name,
		First: r.First, Last: r.Last, Answer: r.Answer, At: r.At,
	}
	if p.Window == "" {
		p.Window = cmp.Or(windows()[sf.Session], rec.Title)
	}
	p.OwnName = p.Window != "" && p.Window != rec.Title
	if r.Model != "" {
		p.Model = r.Model
		p.ModelName, p.Effort = e.Registry.ModelParts(a.Name(), p.Model)
	}
	if g, ok := a.(ContextGauge); ok && r.Used > 0 {
		if limit := places.limit(g, a.Name(), r.UsedModel, dir, e.getenv); limit > 0 {
			p.Context = shareOf(r.Used, limit)
		}
	}
	return p, true
}

// runningSessions are the sessions that an agent process runs in a pane
// now. A pane keeps the session of a run that was killed, for a resume.
func (e *Env) runningSessions(ctx context.Context) (map[string]bool, error) {
	panes, err := e.AgentPanes(ctx)
	if err != nil {
		return nil, err
	}
	names, tree := e.Registry.ProcessNames(), processTree()
	out := map[string]bool{}
	for _, p := range panes {
		if p.Session != "" && firstAgentBelow(p.Pid, names, tree) != 0 {
			out[p.Session] = true
		}
	}
	return out, nil
}

// lastWindows are the windows the event log saw each session in last.
func (e *Env) lastWindows(log events.Log) map[string]string {
	lines, err := log.Read()
	if err != nil {
		e.logf("resume: %v", err) // the records' titles, then
	}
	out := map[string]string{}
	for _, l := range lines {
		if l.Session != "" && l.Window != "" {
			out[l.Session] = l.Window
		}
	}
	return out
}

// place is the repository and the branch of a folder.
type place struct{ repo, branch string }

// places reads each folder's place once.
type places struct {
	mu    sync.Mutex
	byDir map[string]func() place
	home  string
	// limits are the context limits by agent, model and folder.
	limits map[[3]string]func() int64
}

func (ps *places) limit(g ContextGauge, agent, model, dir string, getenv func(string) string) int64 {
	key := [3]string{agent, model, dir}
	ps.mu.Lock()
	read, ok := ps.limits[key]
	if !ok {
		read = sync.OnceValue(func() int64 { return g.ContextLimit(model, dir, dir, 0, getenv) })
		ps.limits[key] = read
	}
	ps.mu.Unlock()
	return read()
}

func (ps *places) of(ctx context.Context, dir string) place {
	ps.mu.Lock()
	read, ok := ps.byDir[dir]
	if !ok {
		read = sync.OnceValue(func() place { return placeOf(ctx, dir, ps.home) })
		ps.byDir[dir] = read
	}
	ps.mu.Unlock()
	return read()
}

func placeOf(ctx context.Context, dir, home string) place {
	if h, err := git.BranchOf(ctx, dir); err == nil && h.Repo != "" {
		return place{h.Repo, h.Branch}
	}
	dir = filepath.Clean(dir)
	if rest, ok := strings.CutPrefix(dir, home); home != "" && ok && (rest == "" || rest[0] == '/') {
		dir = "~" + rest
	}
	return place{repo: dir}
}

// RepoOf names the repository of dir as PastSession.Repo does.
func (e *Env) RepoOf(ctx context.Context, dir string) string {
	return placeOf(ctx, dir, e.getenv("HOME")).repo
}
