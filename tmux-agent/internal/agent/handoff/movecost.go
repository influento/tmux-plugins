package handoff

import (
	"path/filepath"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/tally"
)

// MoveData reads what a report of an agent's moves needs (tally.Moves):
// the handoff log, the model calls of each session it names, and each
// move's handoff turn from its record. A session whose transcript is gone
// has no calls.
func (e *Env) MoveData(a spec.Agent) (tally.MoveData, error) {
	d := tally.MoveData{Calls: map[string][]tally.MoveCall{}, Turns: map[string]tally.MoveTurn{}, Names: map[string]string{}}
	if e.Store == nil {
		return d, nil
	}
	log, err := e.Store.Handoffs()
	if err != nil {
		return d, err
	}
	ur, ok := a.(spec.UsageReader)
	if !ok {
		return d, nil
	}
	named := map[string]bool{}
	for _, h := range log {
		if h.Agent != a.Name() {
			continue
		}
		d.Log = append(d.Log, h)
		if h.Old != "" {
			named[h.Old] = true
		}
		if h.New != "" {
			named[h.New] = true
		}
	}
	files, err := ur.Transcripts(e.Getenv)
	if err != nil {
		return d, err
	}
	for _, f := range files {
		if !named[f.Session] {
			continue
		}
		read, err := ur.ReadUsage(f.Transcript, 0, nil)
		if err != nil {
			e.Logf("tokens moves: %s: %v", f.Session, err)
			continue
		}
		if read.Name != "" {
			d.Names[f.Session] = read.Name
		}
		for _, c := range read.Calls {
			d.Calls[f.Session] = append(d.Calls[f.Session], tally.MoveCall{At: c.At, Model: c.Model, Tokens: c.Tokens})
		}
	}
	for s := range named {
		if m, ok := readMove(filepath.Join(e.dirOf(s), moveFile)); ok && m.Old == s && m.Typed > 0 {
			t := tally.MoveTurn{Typed: time.UnixMilli(m.Typed)}
			if m.Answered > 0 {
				t.Answered = time.UnixMilli(m.Answered)
			}
			d.Turns[s] = t
		}
	}
	return d, nil
}
