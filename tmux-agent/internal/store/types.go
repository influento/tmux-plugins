package store

import (
	"encoding/json"
	"time"
)

// Reading is what an agent told of how much of its account's limits is
// used.
type Reading struct {
	At    time.Time `json:"at"`
	Agent string    `json:"agent"`
	// Group names the limits of an agent with more than one set (agy's
	// Gemini models, and its Claude and GPT models); "" for one set.
	Group    string `json:"group,omitempty"`
	Session  string `json:"session"`
	FiveHour *Limit `json:"five_hour,omitempty"`
	SevenDay *Limit `json:"seven_day,omitempty"`
}

// Limit is how much of a limit is used, and when it resets.
type Limit struct {
	Used   float64    `json:"used_percent"`
	Resets *time.Time `json:"resets_at,omitempty"`
}

// tells reports whether l tells what o does not; nil tells nothing.
func (l *Limit) tells(o *Limit) bool { return l != nil && (o == nil || !l.equal(o)) }

func (l *Limit) equal(o *Limit) bool {
	if l.Resets == nil || o.Resets == nil {
		return l.Used == o.Used && l.Resets == o.Resets
	}
	return l.Used == o.Used && l.Resets.Equal(*o.Resets)
}

// Handoff is a line about auto-handoff: what came of a move or a skip, or
// what came after a move made.
type Handoff struct {
	At   time.Time   `json:"at"`
	What HandoffWhat `json:"what"`
	// Agent and Pane are where it happened.
	Agent string `json:"agent,omitempty"`
	Pane  string `json:"pane"`
	// Old and New are the sessions; New is empty when none was made yet.
	Old     string `json:"old"`
	New     string `json:"new,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	// Before and After are the context in tokens, when the move (or the
	// skip) began and after the first turn of the new session.
	Before int64  `json:"context_before,omitempty"`
	After  int64  `json:"context_after,omitempty"`
	From   string `json:"from,omitempty"` // who sent the first prompt
	Why    string `json:"why,omitempty"`  // of a stop, a lost switch or a skip
}

// HandoffWhat is what a line of the handoff log is about.
type HandoffWhat string

// What a line of the handoff log is about.
const (
	HandoffMoved   HandoffWhat = "moved"
	HandoffStopped HandoffWhat = "stopped"
	HandoffLost    HandoffWhat = "lost" // a switch not seen; moved comes after it when it was late
	HandoffUndone  HandoffWhat = "undone"
	HandoffSkipped HandoffWhat = "skipped"
	HandoffPrompt  HandoffWhat = "prompt" // the new session's first
	HandoffTurn    HandoffWhat = "turn"   // the end of that prompt's turn
)

// What starts a move: the cache is about to go cold, or the context is
// full.
const (
	TriggerIdle = "idle"
	TriggerFull = "full"
)

// Mark is the user's note that something changed at a time.
type Mark struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Tokens are the tokens a subagent's model calls used, by kind.
type Tokens struct {
	Input      int64 `json:"input"`
	CacheWrite int64 `json:"cache_write"`
	CacheRead  int64 `json:"cache_read"`
	Output     int64 `json:"output"`
	// CacheWrite1h are the cache writes that last an hour; the others last
	// five minutes.
	CacheWrite1h int64 `json:"cache_write_1h,omitempty"`
	// Long are the tokens of the calls whose context has a price of its own.
	Long LongTokens `json:"long,omitzero"`
}

// LongTokens are Tokens' kinds without their own Long.
type LongTokens struct {
	Input        int64 `json:"input"`
	CacheWrite   int64 `json:"cache_write"`
	CacheWrite1h int64 `json:"cache_write_1h"`
	CacheRead    int64 `json:"cache_read"`
	Output       int64 `json:"output"`
}

// Context is all the input of one call.
func (t Tokens) Context() int64 { return t.Input + t.CacheWrite + t.CacheRead }

// AsLong counts a call's tokens as Long too.
func (t Tokens) AsLong() Tokens {
	t.Long = LongTokens{Input: t.Input, CacheWrite: t.CacheWrite, CacheWrite1h: t.CacheWrite1h, CacheRead: t.CacheRead, Output: t.Output}
	return t
}

// Total is all the tokens together.
func (t Tokens) Total() int64 { return t.Input + t.CacheWrite + t.CacheRead + t.Output }

// Plus is the sum of two counts.
func (t Tokens) Plus(o Tokens) Tokens {
	return Tokens{
		Input:      t.Input + o.Input,
		CacheWrite: t.CacheWrite + o.CacheWrite,
		CacheRead:  t.CacheRead + o.CacheRead,
		Output:     t.Output + o.Output,

		CacheWrite1h: t.CacheWrite1h + o.CacheWrite1h,
		Long: LongTokens{
			Input:        t.Long.Input + o.Long.Input,
			CacheWrite:   t.Long.CacheWrite + o.Long.CacheWrite,
			CacheWrite1h: t.Long.CacheWrite1h + o.Long.CacheWrite1h,
			CacheRead:    t.Long.CacheRead + o.Long.CacheRead,
			Output:       t.Long.Output + o.Long.Output,
		},
	}
}

// Usage is a session's token tally: what its main agent's model calls
// used, by hour, model and effort, read from its transcript so far. It
// outlives the transcript. Subagents' tokens are in their own records.
type Usage struct {
	Agent      string `json:"agent"`
	Session    string `json:"session_id"`
	Transcript string `json:"transcript,omitempty"`
	Cwd        string `json:"cwd,omitempty"`      // the folder the session started in
	OneShot    bool   `json:"one_shot,omitempty"` // a run of one prompt (claude -p)
	// Parent is the session whose agent started this one, as its process
	// tree told when it ran; ParentAgent that session's agent.
	Parent      string `json:"parent,omitempty"`
	ParentAgent string `json:"parent_agent,omitempty"`
	Title       string `json:"title,omitempty"` // the session's title
	TitleSure   bool   `json:"title_sure,omitempty"`
	// Scratchpads are the folders the agent made for the session's own
	// files, as its transcript names them: a run in one is the session's.
	Scratchpads []string `json:"scratchpads,omitempty"`
	// Offset is how far the transcript is read; Recent the ids of the last
	// model calls read, which a later line can repeat.
	Offset int64    `json:"offset"`
	Recent []string `json:"recent,omitempty"`
	// Hours maps an hour (UTC, HourKey) to each model's tokens, by the
	// effort it ran at ("" when the agent did not say).
	Hours map[string]map[string]map[string]Tokens `json:"by_hour,omitempty"`
	// Contexts maps an hour to the context of each call in it; Returns are
	// the idle returns; Last is the last call read.
	Contexts map[string][]int64 `json:"contexts,omitempty"`
	Returns  []IdleReturn       `json:"idle_returns,omitempty"`
	Last     *LastCall          `json:"last_call,omitempty"`
	// LastPing is the last warm ping read since Last; nil for none.
	LastPing *LastCall `json:"last_ping,omitempty"`
	// Gaps are the returns after MinGap or more, of an agent whose cache
	// lives for no time it tells (agent.CacheLifeUnknown).
	Gaps []GapReturn `json:"gap_returns,omitempty"`
	// Version is the reader's version that read the tally; a pass reads an
	// older one's transcript again from its start.
	Version int   `json:"version,omitempty"`
	Updated int64 `json:"updated,omitempty"`
}

// LastCall is when a call began, its context and its model.
type LastCall struct {
	At      time.Time `json:"at"`
	Context int64     `json:"context"`
	Model   string    `json:"model,omitempty"`
}

// MinGap is the shortest gap before a call that a GapReturn keeps.
const MinGap = 5 * time.Minute

// GapReturn is a call after a gap of MinGap or more, on the model of the
// call before and on its context, not compacted: what it read from the
// cache tells whether the cache lived through the gap.
type GapReturn struct {
	At        time.Time `json:"at"`
	Gap       int64     `json:"gap_seconds"`
	Context   int64     `json:"context"` // of the call before
	CacheRead int64     `json:"cache_read"`
	// Ping is a warm ping's call, its gap from the call before; Warmed a
	// return of the user's after pings, its gap from the user's last call.
	Ping   bool `json:"ping,omitempty"`
	Warmed bool `json:"warmed,omitempty"`
}

// IdleReturn is a call that came back to a session whose cache had gone
// cold, and wrote or read again what the session had.
type IdleReturn struct {
	At      time.Time `json:"at"`
	Gap     int64     `json:"gap_seconds"`
	Context int64     `json:"context"` // of the call before
	Tokens  int64     `json:"tokens"`  // written or read again
	Model   string    `json:"model"`
	Hour    bool      `json:"hour,omitempty"` // written for an hour
	// Input is a return that read the context again as plain input: its
	// agent wrote no cache (agy).
	Input bool `json:"input,omitempty"`
	Long  bool `json:"long,omitempty"` // see Tokens.Long
}

// UsageCalls is the first version of a tally that has the calls' contexts,
// the idle returns and which cache writes last an hour.
const UsageCalls = 2

// UnmarshalJSON reads a tally; a version-0 tally from before efforts
// holds its counts in hours with no effort.
func (u *Usage) UnmarshalJSON(data []byte) error {
	type usageFields Usage
	var f struct {
		usageFields
		Legacy map[string]map[string]Tokens `json:"hours,omitempty"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	*u = Usage(f.usageFields)
	if u.Version == 0 && len(f.Legacy) > 0 {
		u.Hours = nil
		for h, models := range f.Legacy {
			for m, tok := range models {
				t, err := time.Parse(HourLayout, h)
				if err != nil {
					continue
				}
				u.Add(t, m, "", tok)
			}
		}
	}
	return nil
}

// HourLayout is the layout of an hour key: the UTC hour a call began.
const HourLayout = "2006-01-02T15"

// HourKey is the key of the hour t falls in.
func HourKey(t time.Time) string { return t.UTC().Format(HourLayout) }

// Add counts tokens of a model at an effort at time t.
func (u *Usage) Add(t time.Time, model, effort string, tok Tokens) {
	if u.Hours == nil {
		u.Hours = map[string]map[string]map[string]Tokens{}
	}
	h := HourKey(t)
	if u.Hours[h] == nil {
		u.Hours[h] = map[string]map[string]Tokens{}
	}
	if u.Hours[h][model] == nil {
		u.Hours[h][model] = map[string]Tokens{}
	}
	u.Hours[h][model][effort] = u.Hours[h][model][effort].Plus(tok)
}

// AddContext notes the context of a call at time t.
func (u *Usage) AddContext(t time.Time, tokens int64) {
	if u.Contexts == nil {
		u.Contexts = map[string][]int64{}
	}
	h := HourKey(t)
	u.Contexts[h] = append(u.Contexts[h], tokens)
}
