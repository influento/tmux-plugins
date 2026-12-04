package tally

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// MoveCall is one main-agent model call of a session.
type MoveCall struct {
	At     time.Time
	Model  string
	Tokens store.Tokens
}

// MoveTurn is when a move's handoff prompt was typed and its answer came,
// from the move's own record.
type MoveTurn struct {
	Typed, Answered time.Time
}

// MoveData is what a report of moves reads: the handoff log, the calls of
// each session it names, and each moved session's handoff turn.
type MoveData struct {
	Log   []store.Handoff
	Calls map[string][]MoveCall // by session
	Turns map[string]MoveTurn   // by old session
	Names map[string]string     // by session: its name, as its transcript gives it
	Title func(session string) string
}

// cacheTTL is how long the cache of a session that moves when idle lasts:
// a move fires only for one that lasts an hour.
const cacheTTL = time.Hour

// Move is one move or skip of the handoff log, and what it cost against
// no move. A move pays when the pane's next prompt comes after the old
// session's cache went cold: the old context would have been written
// again, and the new session writes only its handoff. Before that, the old
// context would have been read, which costs less than the move. Dollars
// are at list price; Priced is false when a model has none or the handoff
// turn is not known.
type Move struct {
	At      time.Time         `json:"at"`
	What    store.HandoffWhat `json:"what"`
	Undone  bool              `json:"undone,omitempty"`
	Agent   string            `json:"agent"`
	Pane    string            `json:"pane"`
	Old     string            `json:"old"`
	New     string            `json:"new,omitempty"`
	Name    string            `json:"name,omitempty"` // the old session's
	Title   string            `json:"title,omitempty"`
	Trigger string            `json:"trigger,omitempty"`
	Why     string            `json:"why,omitempty"`
	From    string            `json:"from,omitempty"` // who sent the new session's first prompt
	Before  int64             `json:"context_before,omitempty"`
	After   int64             `json:"context_after,omitempty"`
	// LastCall is the old session's last call before the move began;
	// NextPrompt the pane's next prompt after it, nil for none yet; Gap the
	// minutes between them.
	LastCall   *time.Time `json:"last_call,omitempty"`
	NextPrompt *time.Time `json:"next_prompt,omitempty"`
	Gap        *float64   `json:"gap_minutes,omitempty"`
	// HandoffUSD is the handoff turn; NewWriteUSD the new session's first
	// cache write; NoMoveUSD what the old context would have cost at the
	// next prompt; NetUSD what the move saved, below 0 what it lost. A
	// move for a full context has neither: it pays by the smaller context
	// after it, which no single call shows.
	HandoffUSD  float64  `json:"handoff_usd"`
	NewWriteUSD float64  `json:"new_write_usd"`
	NoMoveUSD   *float64 `json:"no_move_usd,omitempty"`
	NetUSD      *float64 `json:"net_usd,omitempty"`
	Priced      bool     `json:"priced"`
}

// MoveReport lists the moves and skips since a time, the oldest first.
type MoveReport struct {
	Since string `json:"since,omitempty"` // RFC 3339; empty for all
	Moves []Move `json:"moves"`
}

// Moves reports each move, stop and skip of the log since a time. A move's
// prompt, turn and undo lines are its own; a lost switch is its stop, or
// its move when that came late.
func Moves(d MoveData, since time.Time, prices Prices) MoveReport {
	r := MoveReport{Moves: []Move{}}
	if !since.IsZero() {
		r.Since = since.Format(time.RFC3339)
	}
	type pair struct{ old, new string }
	prompt, turn, undone := map[pair]store.Handoff{}, map[pair]store.Handoff{}, map[pair]store.Handoff{}
	for _, h := range d.Log {
		switch h.What {
		case store.HandoffPrompt:
			prompt[pair{h.Old, h.New}] = h
		case store.HandoffTurn:
			turn[pair{h.Old, h.New}] = h
		case store.HandoffUndone:
			undone[pair{h.Old, h.New}] = h
		}
	}
	for _, h := range d.Log {
		if h.At.Before(since) || !slices.Contains([]store.HandoffWhat{store.HandoffMoved, store.HandoffStopped, store.HandoffSkipped}, h.What) {
			continue
		}
		m := Move{
			At: h.At, What: h.What, Agent: h.Agent, Pane: h.Pane, Old: h.Old, New: h.New,
			Trigger: h.Trigger, Why: h.Why, Before: h.Before, Priced: true,
		}
		m.Name = d.Names[h.Old]
		if d.Title != nil {
			m.Title = d.Title(h.Old)
		}
		p := pair{h.Old, h.New}
		old := d.Calls[h.Old]
		began := h.At
		t, turnKnown := d.Turns[h.Old]
		// The record is of the session's last move; an earlier stop's turn
		// is not known.
		turnKnown = turnKnown && !t.Typed.After(h.At) && h.At.Sub(t.Typed) < cacheTTL
		if h.What != store.HandoffSkipped && turnKnown {
			began = t.Typed
		}
		// Without the record of the turn, the last call before the log's
		// line can be the handoff turn's own: the last call is not known.
		var last *MoveCall
		if h.What == store.HandoffSkipped || turnKnown {
			last = lastBefore(old, began)
		}
		if last != nil {
			m.LastCall = &last.At
		}
		var next time.Time
		u, isUndone := undone[p]
		switch {
		case h.What == store.HandoffMoved && !isUndone:
			m.From, m.After = prompt[p].From, turn[p].After
			if pr, ok := prompt[p]; ok {
				next = pr.At
			} else if c := firstAfter(d.Calls[h.New], h.At); c != nil {
				next = c.At
			}
		case isUndone:
			m.Undone = true
			if c := firstAfter(old, u.At); c != nil {
				next = c.At
			}
		default:
			if c := firstAfter(old, h.At); c != nil {
				next = c.At
			}
		}
		if !next.IsZero() {
			m.NextPrompt = &next
			if last != nil {
				gap := next.Sub(last.At).Minutes()
				m.Gap = &gap
			}
		}
		if h.What != store.HandoffSkipped {
			m.cost(d, last, h, t, turnKnown, prices)
		}
		r.Moves = append(r.Moves, m)
	}
	return r
}

// cost prices a move or a stop. A stop and an undone move cost their
// handoff turn and whatever the new session wrote, against nothing: the
// pane goes on in the old session.
func (m *Move) cost(d MoveData, last *MoveCall, h store.Handoff, t MoveTurn, turnKnown bool, prices Prices) {
	if !turnKnown {
		m.Priced = false
		return
	}
	end := cmp.Or(t.Answered, h.At)
	for _, c := range d.Calls[h.Old] {
		if c.At.Before(t.Typed) || c.At.After(end) {
			continue
		}
		usd, ok := prices.call(m.Agent, c)
		m.HandoffUSD += usd
		m.Priced = m.Priced && ok
	}
	if first := firstAfter(d.Calls[h.New], h.At); first != nil && h.What == store.HandoffMoved {
		w := first.Tokens
		usd, ok := prices.call(m.Agent, MoveCall{Model: first.Model, Tokens: store.Tokens{
			CacheWrite: w.CacheWrite, CacheWrite1h: w.CacheWrite1h,
			Long: store.LongTokens{CacheWrite: w.Long.CacheWrite, CacheWrite1h: w.Long.CacheWrite1h},
		}})
		m.NewWriteUSD = usd
		m.Priced = m.Priced && ok
	}
	spent := m.HandoffUSD + m.NewWriteUSD
	switch {
	case h.What != store.HandoffMoved || m.Undone:
		net := -spent
		m.NetUSD = &net
	case m.Trigger != store.TriggerIdle:
	case last == nil || m.NextPrompt == nil:
		none, net := 0.0, -spent // no prompt yet
		m.NoMoveUSD, m.NetUSD = &none, &net
	default:
		ctx := last.Tokens.Context()
		t := store.Tokens{CacheRead: ctx}
		if m.NextPrompt.Sub(last.At) >= cacheTTL {
			t = store.Tokens{CacheWrite: ctx, CacheWrite1h: ctx}
		}
		if last.Tokens.Long != (store.LongTokens{}) {
			t = t.AsLong()
		}
		usd, ok := prices.call(m.Agent, MoveCall{Model: last.Model, Tokens: t})
		net := usd - spent
		m.NoMoveUSD, m.NetUSD = &usd, &net
		m.Priced = m.Priced && ok
	}
}

// call is what one call cost; ok is false for a model without a price.
func (p Prices) call(agent string, c MoveCall) (usd float64, ok bool) {
	k, ok := p.cost(Entry{Agent: agent, Model: c.Model, Tokens: c.Tokens})
	return k.total(), ok
}

// lastBefore is the last call before t, nil for none.
func lastBefore(calls []MoveCall, t time.Time) *MoveCall {
	var last *MoveCall
	for i := range calls {
		if calls[i].At.Before(t) {
			last = &calls[i]
		}
	}
	return last
}

// firstAfter is the first call after t, nil for none.
func firstAfter(calls []MoveCall, t time.Time) *MoveCall {
	for i := range calls {
		if calls[i].At.After(t) {
			return &calls[i]
		}
	}
	return nil
}

func (r MoveReport) WriteJSON(w io.Writer) error { return writeIndented(w, r) }

// digits are the numbers in a skip's reason, which one line of the table
// counts as one reason.
var digits = regexp.MustCompile(`[0-9][0-9.]*`)

// WriteTable prints the last top moves, stops and undone moves (all for
// 0), the net of the idle ones and the cost of the full ones, then the
// skips, one line per reason.
func (r MoveReport) WriteTable(w io.Writer, top int) error {
	var moves []Move
	skips := map[string]int{}
	var idleNet, fullCost float64
	var unpricedIdle, unpricedFull int64
	for _, m := range r.Moves {
		if m.What == store.HandoffSkipped {
			skips[m.Trigger+"\x00"+digits.ReplaceAllString(m.Why, "#")]++
			continue
		}
		moves = append(moves, m)
		switch {
		case !m.Priced && m.Trigger == store.TriggerIdle:
			unpricedIdle++
		case !m.Priced:
			unpricedFull++
		case m.Trigger == store.TriggerIdle:
			idleNet += *m.NetUSD
		default:
			fullCost += m.HandoffUSD + m.NewWriteUSD
		}
	}
	rows := [][]string{{"at", "session", "what", "trigger", "gap", "handoff", "new write", "no move", "net"}}
	n := shownOf(len(moves), top)
	rows = append(rows, moreRow(len(moves)-n))
	for _, m := range moves[len(moves)-n:] {
		what := string(m.What)
		if m.Undone {
			what = "undone"
		}
		usd := func(v *float64) string {
			switch {
			case v == nil:
				return "–"
			case !m.Priced:
				return "?"
			}
			return signed(*v)
		}
		gap := "–"
		if m.Gap != nil {
			gap = fmt.Sprintf("%.0fm", *m.Gap)
		}
		rows = append(rows, []string{
			m.At.Local().Format("01-02 15:04"), cut(cmp.Or(m.Name, shortID(m.Old)), maxName), what, m.Trigger, gap,
			usd(&m.HandoffUSD), usd(&m.NewWriteUSD), usd(m.NoMoveUSD), usd(m.NetUSD),
		})
	}
	rows = append(rows,
		[]string{"idle net", "", "", "", "", "", "", "", dollars(idleNet, unpricedIdle)},
		[]string{"full cost", "", "", "", "", "", "", "", dollars(fullCost, unpricedFull)})
	if err := writeColumns(w, rows); err != nil || len(skips) == 0 {
		return err
	}
	if _, err := io.WriteString(w, "\n"); err != nil {
		return err
	}
	keys := slices.Collect(maps.Keys(skips))
	slices.SortFunc(keys, func(x, y string) int { return cmp.Or(skips[y]-skips[x], strings.Compare(x, y)) })
	rows = [][]string{{"skipped", "trigger", "times"}}
	for _, k := range keys {
		trigger, why, _ := strings.Cut(k, "\x00")
		rows = append(rows, []string{why, trigger, number(skips[k])})
	}
	return writeColumns(w, rows)
}

// maxName is how much of a session's name a row of moves shows.
const maxName = 30

// signed shows dollars with their sign before the $.
func signed(usd float64) string {
	if usd <= -0.005 {
		return fmt.Sprintf("-$%.2f", -usd)
	}
	return fmt.Sprintf("$%.2f", max(usd, 0))
}
