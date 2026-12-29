package scan

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// fillFrom puts what the agent's files tell about a subagent into its
// record. The files are surer than the hooks, so their values win; the
// record is complete once the files say how the subagent ended.
func fillFrom(r *store.Subagent, f spec.Subagent) {
	r.Type = cmp.Or(f.Type, r.Type)
	r.Description = cmp.Or(f.Description, r.Description)
	r.Prompt = cmp.Or(f.Prompt, r.Prompt)
	r.Result = cmp.Or(f.Result, r.Result)
	r.Model = cmp.Or(f.Model, r.Model)
	r.Effort = cmp.Or(f.Effort, r.Effort)
	r.Transcript = cmp.Or(f.Transcript, r.Transcript)
	if f.Depth != 0 {
		r.Depth = f.Depth
	}
	if !f.Started.IsZero() {
		r.Started = f.Started.Unix()
	}
	if !f.Ended.IsZero() {
		r.Ended = f.Ended.Unix()
	}
	if f.Tokens != nil {
		t := *f.Tokens
		r.Tokens = &t
	}
	if f.Size != 0 {
		r.Size = f.Size
	}
	r.Outcome = string(f.Outcome)
	r.Complete = f.Outcome != ""
	r.Version = SubagentVersion
}

// SubagentVersion is the version of what a fill keeps. A complete record
// an older version filled is filled again while its files last: version 1
// keeps the effort, version 2 the size, the hour-long
// cache writes and the long contexts, and leaves out of a fork the call of
// its parent.
const SubagentVersion = 2

// ScanSubagents fills the records of a session's subagents from the
// agent's files: each whose record is not complete and whose files say it
// ended. ids, when given, limits the read to those; for them it waits up
// to wait for files that still show them running, since a hook comes a
// moment before the files say how it ended. It returns how many records
// it completed.
func (c *Config) ScanSubagents(ctx context.Context, a spec.Agent, sf spec.SessionFiles, ids []string, wait time.Duration) (int, error) {
	sr, ok := a.(spec.SubagentReader)
	if !ok || c.Store == nil || !store.ValidName(sf.Session) {
		return 0, nil
	}
	if len(ids) == 0 {
		var err error
		if ids, err = sr.SubagentIDs(sf.Transcript); err != nil {
			return 0, err
		}
	}
	deadline := c.Now().Add(wait)
	filled := 0
	var errs []error
	for _, id := range ids {
		if !store.ValidName(id) {
			continue
		}
		rec, ok, err := c.Store.LoadSubagent(a.Name(), sf.Session, id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if ok && rec.Complete && rec.Version == SubagentVersion && !grew(sr, sf.Transcript, rec) {
			continue
		}
		f, err := readEnded(ctx, sr, sf.Transcript, id, deadline, c.Now)
		if err == nil && f.Elsewhere != "" {
			continue // its record is in the session where it started
		}
		if ok && rec.Complete && rec.Version != SubagentVersion && (err != nil || f.Outcome == "") {
			// An older version's record that its files cannot fill again
			// stays as it is: one try, not one each pass.
			unlock := c.Lock(ctx)
			err = errors.Join(err, c.Store.UpdateSubagent(a.Name(), sf.Session, id, func(r *store.Subagent) { r.Version = SubagentVersion }))
			unlock()
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if f.Outcome == "" {
			continue // it still runs: a later pass reads it
		}
		unlock := c.Lock(ctx)
		err = c.Store.UpdateSubagent(a.Name(), sf.Session, id, func(r *store.Subagent) { fillFrom(r, f) })
		unlock()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		filled++
	}
	return filled, errors.Join(errs...)
}

// grew reports whether a complete record's files hold more than it was
// filled from. Files that are gone hold nothing more.
func grew(sr spec.SubagentReader, transcript string, rec store.Subagent) bool {
	n, err := sr.SubagentSize(transcript, rec.ID)
	return err == nil && n != 0 && n != rec.Size
}

// endedPoll is how often readEnded reads files that still show a subagent
// running.
const endedPoll = 200 * time.Millisecond

// readEnded reads a subagent from the agent's files, again every so often
// until they say it ended or the deadline passes.
func readEnded(ctx context.Context, sr spec.SubagentReader, transcript, id string, deadline time.Time, now func() time.Time) (spec.Subagent, error) {
	for {
		f, err := sr.ReadSubagent(transcript, id)
		if err != nil || f.Outcome != "" || f.Elsewhere != "" || !now().Before(deadline) {
			return f, err
		}
		select {
		case <-ctx.Done():
			return f, ctx.Err()
		case <-time.After(endedPoll):
		}
	}
}

// ScanAllSubagents is the pass over every session in the agent's files:
// it fills the records of their ended subagents that are not complete,
// those from before tmux-agent kept records among them.
func (c *Config) ScanAllSubagents(ctx context.Context, a spec.Agent) (int, error) {
	sr, ok := a.(spec.SubagentReader)
	if !ok {
		return 0, nil
	}
	sessions, err := sr.SubagentSessions(c.Getenv)
	if err != nil {
		return 0, err
	}
	filled := 0
	var errs []error
	for _, sf := range sessions {
		if err := ctx.Err(); err != nil {
			return filled, err
		}
		n, err := c.ScanSubagents(ctx, a, sf, nil, 0)
		filled += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	return filled, errors.Join(errs...)
}
