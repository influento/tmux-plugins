package scan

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

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
)

// reviewerRoles matches the roles of the agents that review for a tool:
// nobody goes on with a review that is over.
const reviewerRoles = "*reviewer"

// PastSessions are the sessions of every agent last used at or after
// since that can go on, the newest first: none that runs in a pane now, no
// run of one prompt, no reviewer's, and none without a prompt, or whose
// folder is gone. log names the windows of sessions whose transcript does
// not. An agent whose transcripts cannot be listed costs only its own
// sessions: the others' come with its error.
func (c *Config) PastSessions(ctx context.Context, since time.Time, log events.Log) ([]spec.PastSession, error) {
	// All that is slow starts at once: the log, the processes, and each
	// agent's list of transcripts.
	windows := sync.OnceValue(func() map[string]string { return c.lastWindows(log) })
	running := sync.OnceValues(func() (map[string]bool, error) { return c.RunningSessions(ctx) })
	kept := c.loadPast()
	places := c.newPlaces()
	agents := c.Registry.Agents()
	var (
		mu   sync.Mutex
		out  []spec.PastSession
		errs = make([]error, len(agents)+1) // each agent's, then the context's
		wg   sync.WaitGroup
		slot = make(chan struct{}, runtime.GOMAXPROCS(0))
	)
	wg.Go(func() { windows() })
	wg.Go(func() { _, _ = running() })
	for i, a := range agents {
		ur, ok := a.(spec.UsageReader)
		if !ok {
			continue
		}
		wg.Go(func() {
			files, err := ur.Transcripts(c.Getenv)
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
					p, ok := c.pastSession(ctx, a, sf, kept.read(a, sf.Transcript, fi), places, windows)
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
	slices.SortFunc(out, func(x, y spec.PastSession) int {
		return cmp.Or(y.At.Compare(x.At), cmp.Compare(x.Session, y.Session))
	})
	return out, err
}

// PastSession is one session that can go on, as PastSessions gives it.
func (c *Config) PastSession(ctx context.Context, a spec.Agent, session string, log events.Log) (p spec.PastSession, ok bool, err error) {
	if c.Store == nil {
		return p, false, nil
	}
	rec, ok, err := c.Store.Load(a.Name(), session)
	if err != nil || !ok {
		return p, false, err
	}
	p, ok = c.pastSession(ctx, a, spec.SessionFiles{Session: session, Transcript: rec.Transcript},
		func() (pastRead, error) { return readPast(a, rec.Transcript) }, c.newPlaces(),
		func() map[string]string { return c.lastWindows(log) })
	return p, ok, nil
}

// pastSession reads one session; ok is false for one that cannot go on,
// or that nobody would go on with.
func (c *Config) pastSession(ctx context.Context, a spec.Agent, sf spec.SessionFiles, read func() (pastRead, error), places *places, windows func() map[string]string) (p spec.PastSession, ok bool) {
	if !spec.CanResume(a, sf.Session) {
		return p, false
	}
	r, err := read()
	if err != nil {
		c.Logf("resume: %s: %v", sf.Transcript, err)
		return p, false
	}
	rec, _, err := c.Store.Load(a.Name(), sf.Session)
	if err != nil {
		c.Logf("resume: %v", err) // the transcript alone, then
	}
	if review, _ := path.Match(reviewerRoles, r.Role); review || r.First == "" || r.OneShot || rec.OneShot {
		return p, false
	}
	dir := cmp.Or(r.Dir, rec.Cwd)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return p, false
	}
	at := places.of(ctx, dir)
	p = spec.PastSession{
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
		p.ModelName, p.Effort = c.Registry.ModelParts(a.Name(), p.Model)
	}
	if g, ok := a.(spec.ContextGauge); ok && r.Used > 0 {
		if limit := places.limit(g, a.Name(), r.UsedModel, dir, c.Getenv); limit > 0 {
			p.Context = spec.Share(r.Used, limit)
		}
	}
	return p, true
}

// lastWindows are the windows the event log saw each session in last.
func (c *Config) lastWindows(log events.Log) map[string]string {
	lines, err := log.Read()
	if err != nil {
		c.Logf("resume: %v", err) // the records' titles, then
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

func (c *Config) newPlaces() *places {
	return &places{byDir: map[string]func() place{}, limits: map[[3]string]func() int64{}, home: c.Getenv("HOME")}
}

func (ps *places) limit(g spec.ContextGauge, agent, model, dir string, getenv func(string) string) int64 {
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
func (c *Config) RepoOf(ctx context.Context, dir string) string {
	return placeOf(ctx, dir, c.Getenv("HOME")).repo
}
