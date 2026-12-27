package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// UsageReader reads what the model calls of an agent's sessions used, from
// its transcripts. Each session keeps a tally in the store, which a pass
// over the transcripts brings up to date (ScanUsage): it reads only what
// was written since the last pass.
type UsageReader interface {
	// Transcripts lists every session's transcript in the agent's files.
	Transcripts(getenv func(string) string) ([]SessionFiles, error)
	// ReadUsage reads the main agent's model calls in a transcript from
	// byte offset from up to its last whole line. recent are the ids of
	// the calls last read: a call whose id is among them was counted.
	ReadUsage(transcript string, from int64, recent []string) (UsageRead, error)
}

// UsageRead is what one read of a transcript found.
type UsageRead struct {
	Calls  []Call
	To     int64    // the offset after the last whole line read
	Recent []string // the ids of the last calls read, for the next read
	Cwd    string   // the first folder a line names
	// OneShot is true for a session that ran one prompt (claude -p), as
	// the line that names the folder tells.
	OneShot bool
	// Interactive is true when a line read is of an interactive process.
	Interactive bool
	// Name is the session's name as the last line read that names it
	// gives (the agent's own channel's name, its window's), "" for none.
	Name string
	// Scratchpads are the folders that lines read say the agent made for
	// the session's own files.
	Scratchpads []string
}

// RunOwner names the session a run belongs to from the run's folder: one
// the agent made for a session of its own (Claude Code's scratchpad), in
// which that session started the run. "" when the folder says none.
type RunOwner interface {
	RunOwner(cwd string) string
}

// Call is one model call, and the effort it ran at ("" when the agent
// does not say).
type Call struct {
	At            time.Time
	Model, Effort string
	Tokens        Tokens
	// Warm is a call of a warm ping's turn (Warmer), not the user's.
	Warm bool
}

// UsageVersion is the version of what a read of a transcript keeps. A
// tally an older version read is read again from its start: version 1
// keeps each call's effort, version 2 what store.UsageCalls says.
const UsageVersion = store.UsageCalls

// UsageVersioner is a UsageReader whose own reading has a version past
// UsageVersion: a tally an older version read is read again from its start.
type UsageVersioner interface {
	UsageVersion() int
}

func usageVersion(ur UsageReader) int {
	if v, ok := ur.(UsageVersioner); ok {
		return v.UsageVersion()
	}
	return UsageVersion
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
func idleReturn(last *store.LastCall, c Call) (store.IdleReturn, bool) {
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

// CacheLifeUnknown is a UsageReader whose agent's cache lives for no time
// it tells (agy: Google gives none, and drops caches early): its gap
// returns are kept in the tally, which measures it.
type CacheLifeUnknown interface {
	CacheLifeUnknown()
}

// gapReturn tells whether c is a return after store.GapMin or more to the
// context of last on its model.
func gapReturn(last *store.LastCall, c Call) (store.GapReturn, bool) {
	if last == nil || c.At.Sub(last.At) < store.GapMin || c.Model != last.Model ||
		float64(c.Tokens.Context()) < compactedShare*float64(last.Context) {
		return store.GapReturn{}, false
	}
	return store.GapReturn{At: c.At, Gap: int64(c.At.Sub(last.At).Seconds()), Context: last.Context, CacheRead: c.Tokens.CacheRead}, true
}

// ScanUsage brings the tally of every session in the agent's files up to
// date. It returns how many tallies changed.
func (e *Env) ScanUsage(ctx context.Context, a Agent, getenv func(string) string) (int, error) {
	ur, ok := a.(UsageReader)
	if !ok || e.Store == nil {
		return 0, nil
	}
	sessions, err := ur.Transcripts(getenv)
	if err != nil {
		return 0, err
	}
	changed := 0
	var errs []error
	for _, sf := range sessions {
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		ok, err := e.scanUsageOf(ctx, a, ur, sf)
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
func (e *Env) scanUsageOf(ctx context.Context, a Agent, ur UsageReader, sf SessionFiles) (bool, error) {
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
	u, err := e.loadUsage(a, sf.Session)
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
	if t, ok := a.(Titler); ok && !sure {
		if tt, s := t.Title(sf.Transcript); tt != "" {
			title, sure = tt, s
		}
	}
	unlock := e.lock(ctx)
	defer unlock()
	now, err := e.loadUsage(a, sf.Session)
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
	_, gaps := ur.(CacheLifeUnknown)
	for _, c := range read.Calls {
		now.Add(c.At, c.Model, c.Effort, c.Tokens)
		now.AddContext(c.At, c.Tokens.Context())
		call := &store.LastCall{At: c.At, Context: c.Tokens.Context(), Model: c.Model}
		if c.Warm {
			// A ping's gap is from the call before it; the user's return
			// after pings is still measured from the user's last call.
			before := now.Last
			if now.LastPing != nil {
				before = now.LastPing
			}
			if g, ok := gapReturn(before, c); ok && gaps {
				g.Ping = true
				now.Gaps = append(now.Gaps, g)
			}
			now.LastPing = call
			continue
		}
		if r, ok := idleReturn(now.Last, c); ok {
			now.Returns = append(now.Returns, r)
		}
		if g, ok := gapReturn(now.Last, c); ok && gaps {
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
			now.Cwd = e.sessionCwd(a, sf.Session)
		}
	}
	if read.Interactive {
		now.OneShot = false
	}
	return true, e.Store.SaveUsage(now)
}

// sessionCwd is the folder in a session's record, for a transcript that
// names none (agy's); "" without one, or with a damaged one.
func (e *Env) sessionCwd(a Agent, session string) string {
	s, ok, err := e.Store.Load(a.Name(), session)
	if err != nil || !ok {
		return ""
	}
	return s.Cwd
}

// isDamaged reports whether err is a record that is no JSON.
func isDamaged(err error) bool {
	_, bad := errors.AsType[*json.SyntaxError](err)
	return bad
}

// loadUsage reads a session's tally; a damaged one starts again.
func (e *Env) loadUsage(a Agent, session string) (store.Usage, error) {
	u, _, err := e.Store.LoadUsage(a.Name(), session)
	if isDamaged(err) {
		u, err = store.Usage{}, nil
	}
	if err != nil {
		return store.Usage{}, err
	}
	u.Agent, u.Session = a.Name(), session
	return u, nil
}
