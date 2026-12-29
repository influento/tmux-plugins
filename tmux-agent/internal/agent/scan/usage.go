package scan

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

func usageVersion(ur spec.UsageReader) int {
	if v, ok := ur.(spec.UsageVersioner); ok {
		return v.UsageVersion()
	}
	return spec.UsageVersion
}

// A call is an idle return when it came over idleGap after the one before,
// and wrote again (or, with no cache writes, read again as plain input) at
// least idleShare and idleTokens of the context that one had. A context
// below compactedShare of it was compacted, or cleared.
const (
	idleGap        = time.Hour
	idleShare      = 0.1
	idleTokens     = 5000
	compactedShare = 0.7
)

// idleReturn tells whether c came back to a cold cache after last.
func idleReturn(last *store.LastCall, c spec.Call) (store.IdleReturn, bool) {
	if last == nil || c.At.Sub(last.At) <= idleGap {
		return store.IdleReturn{}, false
	}
	had, now := float64(last.Context), c.Tokens.Context()
	input := c.Tokens.CacheWrite == 0
	again := min(last.Context-c.Tokens.CacheRead, c.Tokens.CacheWrite)
	if input {
		again = min(last.Context-c.Tokens.CacheRead, c.Tokens.Input)
	}
	if float64(now) < compactedShare*had || float64(again) < idleShare*had || again < idleTokens {
		return store.IdleReturn{}, false
	}
	return store.IdleReturn{
		At: c.At, Gap: int64(c.At.Sub(last.At).Seconds()), Context: last.Context, Tokens: again, Model: c.Model,
		Hour: !input && 2*c.Tokens.CacheWrite1h >= c.Tokens.CacheWrite, Input: input, Long: c.Tokens.Long != store.LongTokens{},
	}, true
}

// gapReturn tells whether c is a return after store.MinGap or more to the
// context of last on its model.
func gapReturn(last *store.LastCall, c spec.Call) (store.GapReturn, bool) {
	if last == nil || c.At.Sub(last.At) < store.MinGap || c.Model != last.Model ||
		float64(c.Tokens.Context()) < compactedShare*float64(last.Context) {
		return store.GapReturn{}, false
	}
	return store.GapReturn{At: c.At, Gap: int64(c.At.Sub(last.At).Seconds()), Context: last.Context, CacheRead: c.Tokens.CacheRead}, true
}

// ScanUsage brings the tally of every session in the agent's files up to
// date. It returns how many tallies changed.
func (c *Config) ScanUsage(ctx context.Context, a spec.Agent) (int, error) {
	ur, ok := a.(spec.UsageReader)
	if !ok || c.Store == nil {
		return 0, nil
	}
	sessions, err := ur.Transcripts(c.Getenv)
	if err != nil {
		return 0, err
	}
	changed := 0
	var errs []error
	for _, sf := range sessions {
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		ok, err := c.scanUsageOf(ctx, a, ur, sf)
		if err != nil {
			errs = append(errs, err)
		}
		if ok {
			changed++
		}
	}
	return changed, errors.Join(errs...)
}

// scanUsageOf reads what a session's transcript gained since its tally's
// last read. The read runs without the lock, since a first one can take
// long; the tally is written under the lock, and only when no other pass
// moved it meanwhile.
func (c *Config) scanUsageOf(ctx context.Context, a spec.Agent, ur spec.UsageReader, sf spec.SessionFiles) (bool, error) {
	if !store.ValidName(sf.Session) {
		return false, nil
	}
	fi, err := os.Stat(sf.Transcript)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil // the tally keeps what it read
	}
	if err != nil {
		return false, err
	}
	u, err := c.LoadUsage(a, sf.Session)
	if err != nil {
		return false, err
	}
	version := usageVersion(ur)
	if fi.Size() == u.Offset && u.Version == version {
		return false, nil
	}
	from := u.Offset
	if fi.Size() < from || u.Version != version {
		from = 0 // a transcript written anew, or read by an older version, is read anew
	}
	recent := u.Recent
	if from == 0 {
		recent = nil
	}
	read, err := ur.ReadUsage(sf.Transcript, from, recent)
	if err != nil {
		return false, err
	}
	if read.To == from {
		return false, nil // only a line still being written: the next pass reads it
	}
	title, sure := u.Title, u.TitleSure
	if t, ok := a.(spec.Titler); ok && !sure {
		if tt, s := t.Title(sf.Transcript); tt != "" {
			title, sure = tt, s
		}
	}
	unlock := c.Lock(ctx)
	defer unlock()
	now, err := c.LoadUsage(a, sf.Session)
	if err != nil {
		return false, err
	}
	if now.Offset != u.Offset || now.Version != u.Version {
		return false, nil // another pass moved it: its read stands
	}
	if from == 0 {
		now.Hours, now.Contexts, now.Returns, now.Last, now.Gaps, now.LastPing = nil, nil, nil, nil, nil, nil
		now.Scratchpads = nil
	}
	_, gaps := ur.(spec.CacheLifeUnknown)
	for _, one := range read.Calls {
		now.Add(one.At, one.Model, one.Effort, one.Tokens)
		now.AddContext(one.At, one.Tokens.Context())
		call := &store.LastCall{At: one.At, Context: one.Tokens.Context(), Model: one.Model}
		if one.Warm {
			// A ping's gap is from the call before it; the user's return
			// after pings is still measured from the user's last call.
			before := now.Last
			if now.LastPing != nil {
				before = now.LastPing
			}
			if g, ok := gapReturn(before, one); ok && gaps {
				g.Ping = true
				now.Gaps = append(now.Gaps, g)
			}
			now.LastPing = call
			continue
		}
		if r, ok := idleReturn(now.Last, one); ok {
			now.Returns = append(now.Returns, r)
		}
		if g, ok := gapReturn(now.Last, one); ok && gaps {
			g.Warmed = now.LastPing != nil
			now.Gaps = append(now.Gaps, g)
		}
		now.Last, now.LastPing = call, nil
	}
	for _, pad := range read.Scratchpads {
		if !slices.Contains(now.Scratchpads, pad) {
			now.Scratchpads = append(now.Scratchpads, pad)
		}
	}
	now.Version = version
	now.Transcript, now.Offset, now.Recent = sf.Transcript, read.To, read.Recent
	now.Title, now.TitleSure = title, sure
	if now.Cwd == "" || from == 0 {
		now.Cwd, now.OneShot = read.Cwd, read.OneShot
		if now.Cwd == "" {
			now.Cwd = c.sessionCwd(a, sf.Session)
		}
	}
	if read.Interactive {
		now.OneShot = false
	}
	return true, c.Store.SaveUsage(now)
}

// sessionCwd is the folder in a session's record, for a transcript that
// names none (agy's); "" without one, or with a damaged one.
func (c *Config) sessionCwd(a spec.Agent, session string) string {
	s, ok, err := c.Store.Load(a.Name(), session)
	if err != nil || !ok {
		return ""
	}
	return s.Cwd
}

// LoadUsage reads a session's tally; a damaged one starts again.
func (c *Config) LoadUsage(a spec.Agent, session string) (store.Usage, error) {
	u, _, err := c.Store.LoadUsage(a.Name(), session)
	if store.IsDamagedJSON(err) {
		u, err = store.Usage{}, nil
	}
	if err != nil {
		return store.Usage{}, err
	}
	u.Agent, u.Session = a.Name(), session
	return u, nil
}
