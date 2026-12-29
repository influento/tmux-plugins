package agent

import (
	"context"
	"strconv"
	"sync"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/git"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// GitSource is the label source of a pane's branch and worktree.
const GitSource = "git"

// headOf reads a folder's checkout: Env.Git, else git.
func (e *Env) headOf(ctx context.Context, dir string) (git.Head, error) {
	if e.Git != nil {
		return e.Git(ctx, dir)
	}
	return git.HeadOf(ctx, dir)
}

// readsHead reports whether ev reads its folder's checkout whether or not
// the folder changed: the agent may have switched branches.
func readsHead(ev spec.Event) bool {
	return ev.Cwd != "" && ev.By == "" && (ev.Kind == spec.SessionStart || ev.Kind == spec.TurnEnd)
}

// readAhead starts to read the checkout of dir, for a caller that has yet
// to take the lock: git status takes longer than the rest of a hook's work,
// and the hooks of agents that end together would each wait for the
// others'. The function it returns waits for what was read.
func (e *Env) readAhead(ctx context.Context, dir string) func() (git.Head, error) {
	read := sync.OnceValues(func() (git.Head, error) { return e.headOf(ctx, dir) })
	go func() { _, _ = read() }()
	return read
}

// checkout reads the checkout of an agent whose folder is cwd: that folder's,
// or, when git cannot read it, that of the folder the agent process runs in:
// a shell of the agent's that leaves the checkout does not take it along.
func (e *Env) checkout(ctx context.Context, cwd string, start func() string) (git.Head, error) {
	return e.checkoutOf(ctx, cwd, nil, start)
}

// checkoutOf is checkout for a folder whose git head can be read ahead.
func (e *Env) checkoutOf(ctx context.Context, cwd string, read func() (git.Head, error), start func() string) (git.Head, error) {
	if read == nil {
		read = func() (git.Head, error) { return e.headOf(ctx, cwd) }
	}
	h, err := read()
	if err == nil {
		return h, nil
	}
	if dir := start(); dir != "" && dir != cwd {
		return e.headOf(ctx, dir)
	}
	return h, err
}

// gitLabelOf is the git label of the agent's checkout: empty without one.
func (e *Env) gitLabelOf(ctx context.Context, cwd string, start func() string) attention.Label {
	if h, err := e.checkout(ctx, cwd, start); err == nil {
		return gitLabel(h)
	}
	return attention.Label{Source: GitSource}
}

// agentFolder is the folder the agent process below panePid runs in; "" when
// none runs.
func (e *Env) agentFolder(panePid int) string {
	if pid := proc.FirstAgentBelow(panePid, e.Registry.ProcessNames(), proc.ProcessTree()); pid > 0 {
		return startFolder(pid)
	}
	return ""
}

// refresh keeps what the pane shows of its agent current, after the
// event: the git label (place), then the context share (gauge). The caller
// holds the lock.
func (e *Env) refresh(ctx context.Context, a Agent, ev spec.Event, l live, session string, head func() (git.Head, error)) error {
	if err := e.place(ctx, a, ev, l, session, head); err != nil {
		return err
	}
	if ev.Kind == spec.TurnEnd && ev.By == "" && l.role == "" {
		// An agent that started before tmux-agent read roles.
		if role := e.roleOf(a); role != "" {
			if err := e.paneOpts(ctx, map[string]string{attention.OptRole: role}); err != nil {
				return err
			}
		}
	}
	return e.gauge(ctx, a, ev, l, session)
}

// place keeps the pane's transcript, folder and git label current. The
// label is read at a session start, at a turn end (the agent may have
// switched branches) and whenever the folder changes; no checkout (or git
// too slow) clears it. Only the agent's own events count. The caller holds
// the lock.
func (e *Env) place(ctx context.Context, a Agent, ev spec.Event, l live, session string, head func() (git.Head, error)) error {
	if ev.Cwd == "" || ev.By != "" {
		// A subagent's folder is its own, such as a worktree it was given.
		return nil
	}
	opts := map[string]string{}
	if ev.Transcript != "" && ev.Transcript != l.transcript {
		// The agent moved it, as Claude Code does to the project of a
		// worktree it enters (EnterWorktree, 2.1.332).
		opts[optTranscript] = ev.Transcript
	}
	moved := ev.Cwd != l.cwd
	if moved {
		opts[optCwd] = ev.Cwd
	}
	if len(opts) > 0 {
		if err := e.paneOpts(ctx, opts); err != nil {
			return err
		}
		e.remember(a, session, func(s *store.Session) {
			setStr(&s.Transcript, opts[optTranscript])
			setStr(&s.Cwd, opts[optCwd])
		})
	}
	if !moved && !readsHead(ev) {
		return nil
	}
	label := attention.Label{Source: GitSource}
	if h, err := e.checkoutOf(ctx, ev.Cwd, head, func() string { return e.agentFolder(l.panePid) }); err == nil {
		label = gitLabel(h)
	}
	if attention.HasLabel(l.labels, label, e.now().Unix()) {
		return nil
	}
	return e.Core.Report(ctx, e.Pane, label)
}

// gitLabel is how the panel shows a checkout: ⎇ and the branch, then wt
// for a linked worktree, ↑ and ↓ the commits ahead of and behind its base,
// and * for uncommitted changes. Tokens give the same to tools.
func gitLabel(h git.Head) attention.Label {
	branch := h.Branch
	if utf8.RuneCountInString(branch) > 48 {
		branch = string([]rune(branch)[:47]) + "…"
	}
	l := attention.Label{Source: GitSource, Text: "⎇ " + branch, Tokens: map[string]string{"branch": branch}}
	if h.Detached {
		l.Tokens["detached"] = "1"
	}
	if h.Worktree {
		l.Text += " wt"
		l.Tokens["worktree"] = "1"
	}
	if h.Ahead > 0 {
		l.Text += " ↑" + strconv.Itoa(h.Ahead)
		l.Tokens["ahead"] = strconv.Itoa(h.Ahead)
	}
	if h.Behind > 0 {
		l.Text += " ↓" + strconv.Itoa(h.Behind)
		l.Tokens["behind"] = strconv.Itoa(h.Behind)
	}
	if h.Dirty {
		l.Text += " *"
		l.Tokens["dirty"] = "1"
	}
	if h.Repo != "" {
		l.Tokens["repo"] = h.Repo
	}
	return l
}

// dropSessionLabels clears the pane's git and jobs labels: its agent's
// session is over.
func (e *Env) dropSessionLabels(ctx context.Context, pane string) error {
	if err := e.Core.Report(ctx, pane, attention.Label{Source: GitSource}); err != nil {
		return err
	}
	return e.Core.Report(ctx, pane, jobsLabel(e.managedJobCount(pane)))
}

// Report sets a label of pane under the lock, for a tool's report.
func (e *Env) Report(ctx context.Context, pane string, l attention.Label) error {
	defer e.lock(ctx)()
	return e.Core.Report(ctx, pane, l)
}
