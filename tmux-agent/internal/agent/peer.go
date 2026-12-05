package agent

import (
	"context"
	"fmt"
	"slices"

	"github.com/influento/tmux-plugins/internal/shell"
)

// refuseWhy is what the model gets for a message in its own channel to an
// agent in a pane: the window's name, and the command that reaches it.
const refuseWhy = "`%s` is an agent in a tmux pane: use tmux-agent send %s instead (--wait gives its answer). " +
	"SendMessage to an agent in tmux is refused."

// refusePeer refuses a tool call that sends, in the agent's own channel, to
// an agent in another pane: tmux-agent send reaches it. A message to any
// other address goes through. The caller holds the lock.
func (e *Env) refusePeer(ctx context.Context, a Agent, ev Event) error {
	p, ok := a.(Peer)
	if !ok || ev.PeerTo == "" || e.Reply == nil || e.replied {
		return nil
	}
	window, err := e.peerWindow(ctx, ev.PeerTo)
	if err != nil || window == "" {
		return err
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
	var tree map[int][]proc
	for _, p := range ps {
		peer, isPeer := e.Registry.Get(p.Agent).(Peer)
		names, hasNames := e.Registry.Get(p.Agent).(ProcessNamer)
		if p.Pane == e.Pane || !isPeer || !hasNames || p.Pid == 0 {
			continue
		}
		if tree == nil {
			if tree = processTree(); tree == nil {
				return "", nil
			}
		}
		pid := firstAgentBelow(p.Pid, names.ProcessNames(), tree)
		if pid != 0 && slices.Contains(peer.PeerAddresses(pid, p.Session, e.getenv), to) {
			return p.WindowName, nil
		}
	}
	return "", nil
}
