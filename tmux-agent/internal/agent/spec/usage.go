package spec

import (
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

// CacheLifeUnknown is a UsageReader whose agent's cache lives for no time
// it tells (agy: Google gives none, and drops caches early): its gap
// returns are kept in the tally, which measures it.
type CacheLifeUnknown interface {
	CacheLifeUnknown()
}
