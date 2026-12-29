package agent

import (
	"context"
	"fmt"
	"slices"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/proc"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/internal/shell"
)

// refuseWhy is what the model gets for a message in its own channel to an
// agent in a pane: the window's name, and the command that reaches it.
const refuseWhy = "`%s` is an agent in a tmux pane: use tmux-agent send %s instead (--wait gives its answer). " +
	"SendMessage to an agent in tmux is refused."

// readPeer is the window of the agent that a tool call sends to in the
// agent's own channel (peerWindow), "" for none: refusePeer refuses such a
// call. It lists the panes and reads every process, so the caller does not
// hold the lock.
func (e *Env) readPeer(ctx context.Context, a Agent, ev spec.Event) string {
	if _, ok := a.(spec.Peer); !ok || ev.PeerTo == "" || e.Reply == nil {
		return ""
	}
	window, err := e.peerWindow(ctx, ev.PeerTo)
	if err != nil {
		e.logf("hook %s: peer: %v", e.Pane, err) // the message goes through
	}
	return window
}

// refusePeer refuses a tool call that sends, in the agent's own channel, to
// the agent in window (readPeer): tmux-agent send reaches it. A message to
// any other address goes through.
func (e *Env) refusePeer(a Agent, ev spec.Event, window string) error {
	p, ok := a.(spec.Peer)
	if !ok || window == "" || e.replied {
		return nil
	}
	out, err := p.RefuseReply(ev, fmt.Sprintf(refuseWhy, window, shell.Quote(window)))
	if err != nil {
		return err
	}
	e.reply(out)
	e.debugf("hook %s: refused %s's message to %s", e.Pane, a.Name(), window)
	return nil
}

// peerWindow is the name of the window of the agent pane, not the
// caller's, whose agent process has the address to in its own channel;
// "" for none.
func (e *Env) peerWindow(ctx context.Context, to string) (string, error) {
	ps, err := e.AgentPanes(ctx)
	if err != nil {
		return "", err
	}
	var tree proc.Tree
	for _, p := range ps {
		a := e.Registry.Get(p.Agent)
		peer, isPeer := a.(spec.Peer)
		names, hasNames := a.(spec.ProcessNamer)
		if p.Pane == e.Pane || !isPeer || !hasNames || p.Pid == 0 {
			continue
		}
		if tree == nil {
			if tree = proc.ProcessTree(); tree == nil {
				return "", nil
			}
		}
		pid := proc.FirstAgentBelow(p.Pid, names.ProcessNames(), tree)
		if pid != 0 && slices.Contains(peer.PeerAddresses(pid, p.Session, e.getenv), to) {
			return p.WindowName, nil
		}
	}
	return "", nil
}
