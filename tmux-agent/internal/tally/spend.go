package tally

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/cells"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// Rates are dollars for a million tokens of each kind.
type Rates struct {
	Input, Write5m, Write1h, Read, Output float64
}

// Price is a model's list price; Long that of a call with a long context.
type Price struct {
	Rates
	Long Rates
}

// Prices tells a model's price; ok is false for one without.
type Prices func(agent, model string) (p Price, ok bool)

const million = 1e6

// cost is what an entry's tokens cost, by kind.
type cost struct {
	input, writes, reads, output float64
}

func (c cost) total() float64 { return c.input + c.writes + c.reads + c.output }

func (c cost) plus(o cost) cost {
	c.input += o.input
	c.writes += o.writes
	c.reads += o.reads
	c.output += o.output
	return c
}

func (r Rates) cost(t store.LongTokens) cost {
	return cost{
		input:  float64(t.Input) * r.Input / million,
		writes: (float64(t.CacheWrite1h)*r.Write1h + float64(t.CacheWrite-t.CacheWrite1h)*r.Write5m) / million,
		reads:  float64(t.CacheRead) * r.Read / million,
		output: float64(t.Output) * r.Output / million,
	}
}

// cost is what an entry's tokens cost, ok false for a model without a
// price. A main agent's cache writes of an unknown split count as an
// hour's: Claude Code's are, to 99.98 %.
func (p Prices) cost(e Entry) (c cost, ok bool) {
	price, ok := p(e.Agent, e.Model)
	if !ok {
		return cost{}, false
	}
	t := e.Tokens
	if e.Unsplit {
		t.CacheWrite1h = t.CacheWrite
	}
	c = price.Rates.cost(store.LongTokens{
		Input:        t.Input - t.Long.Input,
		CacheWrite:   t.CacheWrite - t.Long.CacheWrite,
		CacheWrite1h: t.CacheWrite1h - t.Long.CacheWrite1h,
		CacheRead:    t.CacheRead - t.Long.CacheRead,
		Output:       t.Output - t.Long.Output,
	})
	c = c.plus(price.Long.cost(t.Long))
	return c, true
}

// returned is what an idle return cost.
func (p Prices) returned(agent string, r store.IdleReturn) (usd float64, ok bool) {
	price, ok := p(agent, r.Model)
	if !ok {
		return 0, false
	}
	rates := price.Rates
	if r.Long {
		rates = price.Long
	}
	rate := rates.Write5m
	switch {
	case r.Input:
		rate = rates.Input
	case r.Hour:
		rate = rates.Write1h
	}
	return float64(r.Tokens) * rate / million, true
}

// Spender is a session with its subagents and the runs it started, and why
// it cost what it did. Calls and the contexts are its main agent's: nil
// when its tally does not have them.
type Spender struct {
	Key     string `json:"key"`
	Agent   string `json:"agent"`
	Session string `json:"session"`
	Path    string `json:"path"`
	Title   string `json:"title,omitempty"`
	store.Tokens
	Subagents int `json:"subagent_runs"`
	Runs      int `json:"runs"`

	USD      float64 `json:"usd"` // at list price, of the models with one
	Unpriced int64   `json:"unpriced_tokens"`
	Share    float64 `json:"share"` // of all the report's dollars
	// CacheHit is cache reads over all input, by tokens (Totals.CacheHit).
	CacheHit    *float64 `json:"cache_hit"`
	Calls       *int     `json:"calls"`
	ContextMean *int64   `json:"context_mean"`
	ContextP90  *int64   `json:"context_p90"`
	Parts       Parts    `json:"of_cost"`
	Idle        struct {
		Returns  int     `json:"returns"`
		Tokens   int64   `json:"tokens"`
		USD      float64 `json:"usd"`
		Unpriced int64   `json:"unpriced_tokens"`
	} `json:"idle"`

	runs map[string]bool
	cost cost
	subs float64 // dollars of its own subagents
	ran  float64 // dollars of its runs, with theirs
}

// Parts are shares of a spender's dollars. Input, reads, writes and output
// are all of it; subagents and runs are parts of it too, and a run's
// subagents count in runs.
type Parts struct {
	Input     float64 `json:"input"`
	Reads     float64 `json:"reads"`
	Writes    float64 `json:"writes"`
	Output    float64 `json:"output"`
	Subagents float64 `json:"subagents"`
	Runs      float64 `json:"runs"`
}

// SpenderReport is what `tokens spenders --json` prints.
type SpenderReport struct {
	Since    string       `json:"since,omitempty"` // RFC 3339; empty for all
	Rows     []Spender    `json:"rows"`
	Tokens   store.Tokens `json:"tokens"`
	USD      float64      `json:"usd"`
	Unpriced int64        `json:"unpriced_tokens"`
}

// Spenders adds up what each session cost, the most first. Of the options
// it takes Since and Path.
func Spenders(d Data, o Options, prices Prices) SpenderReport {
	r := SpenderReport{Rows: []Spender{}}
	if !o.Since.IsZero() {
		r.Since = o.Since.Format(time.RFC3339)
	}
	rows := map[string]*Spender{}
	for _, e := range d.Entries {
		if !o.keeps(e) {
			continue
		}
		id, g := groupOf(e, "session", o.Loc, false)
		row := rows[id]
		if row == nil {
			row = &Spender{Key: g.Key, Agent: g.Agent, Session: g.Session, Path: g.Path, Title: e.PTitle, runs: map[string]bool{}}
			rows[id] = row
		}
		row.count(e, prices)
	}
	for _, c := range d.Calls {
		id, _ := groupOf(c.Session, "session", o.Loc, false)
		if row := rows[id]; row != nil {
			row.calls(c, o.Since, prices)
		}
	}
	for _, row := range rows {
		r.Tokens = r.Tokens.Plus(row.Tokens)
		r.USD += row.USD
		r.Unpriced += row.Unpriced
	}
	for _, row := range rows {
		row.Runs = len(row.runs)
		row.Share = part(row.USD, r.USD)
		row.CacheHit = hitRate(row.Input, row.CacheWrite, row.CacheRead)
		row.Parts = Parts{
			Input: part(row.cost.input, row.USD), Reads: part(row.cost.reads, row.USD),
			Writes: part(row.cost.writes, row.USD), Output: part(row.cost.output, row.USD),
			Subagents: part(row.subs, row.USD), Runs: part(row.ran, row.USD),
		}
		r.Rows = append(r.Rows, *row)
	}
	slices.SortFunc(r.Rows, func(a, b Spender) int {
		return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(b.Total(), a.Total()), cmp.Compare(a.Key, b.Key))
	})
	return r
}

// count adds an entry of the session, its subagents or its runs.
func (s *Spender) count(e Entry, prices Prices) {
	s.Tokens = s.Tokens.Plus(e.Tokens)
	if e.Subagent {
		s.Subagents++
	}
	if e.IsRun() {
		s.runs[e.Session] = true
	}
	c, ok := prices.cost(e)
	if !ok {
		s.Unpriced += e.Tokens.Total()
		return
	}
	s.cost = s.cost.plus(c)
	s.USD += c.total()
	switch {
	case e.IsRun():
		s.ran += c.total()
	case e.Subagent:
		s.subs += c.total()
	}
}

// calls adds the calls since a time of the session or one of its runs: the
// idle returns of both, the contexts of the session alone.
func (s *Spender) calls(c Calls, since time.Time, prices Prices) {
	for _, r := range c.Returns {
		if hourOf(r.At).Before(since) {
			continue
		}
		s.Idle.Returns++
		s.Idle.Tokens += r.Tokens
		if usd, ok := prices.returned(c.Session.Agent, r); ok {
			s.Idle.USD += usd
		} else {
			s.Idle.Unpriced += r.Tokens
		}
	}
	if c.Session.IsRun() || !c.Known {
		return
	}
	n, mean, p90 := c.context(since)
	s.Calls, s.ContextMean, s.ContextP90 = &n, &mean, &p90
}

// context is the number of calls in the hours from since on, and the mean
// and the p90 of their contexts: 0 for none.
func (c Calls) context(since time.Time) (n int, mean, p90 int64) {
	var all []int64
	for hour, contexts := range c.Contexts {
		if !hour.Before(since) {
			all = append(all, contexts...)
		}
	}
	if len(all) == 0 {
		return 0, 0, 0
	}
	for _, x := range all {
		mean += x
	}
	return len(all), int64(math.Round(float64(mean) / float64(len(all)))), quantile(all, 0.9)
}

// hourOf is the start of the hour t is in. The tallies keep the tokens by
// hour, so a report from a time keeps an idle return when it keeps its hour.
func hourOf(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }

// part is the share of all that x is, 0 of nothing.
func part(x, all float64) float64 {
	if all == 0 {
		return 0
	}
	return x / all
}

// quantile is the nearest-rank quantile q of the values: the least that a
// share q of them are at or below. 0 for none.
func quantile[T cmp.Ordered](values []T, q float64) T {
	var zero T
	if len(values) == 0 {
		return zero
	}
	s := slices.Sorted(slices.Values(values))
	return s[max(0, int(math.Ceil(q*float64(len(s))))-1)]
}

// WriteJSON prints the report as JSON.
func (r SpenderReport) WriteJSON(w io.Writer) error { return writeIndented(w, r) }

func writeIndented(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// WriteTable prints the first top rows (all for 0) and the total.
func (r SpenderReport) WriteTable(w io.Writer, top int) error {
	rows := [][]string{{"session", "cost", "share", "calls", "ctx", "p90", "hit", "reads", "writes", "output", "subag", "runs", "idle", "idle cost"}}
	n := shownOf(len(r.Rows), top)
	for _, s := range r.Rows[:n] {
		rows = append(rows, []string{
			cut(s.Key, maxKey), dollars(s.USD, s.Unpriced), share(s.Share), orUnknown(s.Calls, strconv.Itoa),
			orUnknown(s.ContextMean, Count), orUnknown(s.ContextP90, Count), percent(s.CacheHit),
			share(s.Parts.Reads), share(s.Parts.Writes), share(s.Parts.Output), share(s.Parts.Subagents), share(s.Parts.Runs),
			number(s.Idle.Returns), dollars(s.Idle.USD, s.Idle.Unpriced),
		})
	}
	rows = append(rows, moreRow(len(r.Rows)-n), []string{"total", dollars(r.USD, r.Unpriced)})
	return writeColumns(w, rows)
}

// IdleRow is the idle returns of a day or a session.
type IdleRow struct {
	Key     string  `json:"key"`
	Session string  `json:"session,omitempty"`
	Returns int     `json:"returns"`
	Tokens  int64   `json:"tokens"`
	USD     float64 `json:"usd"` // at list price, of the models with one
	// Unpriced are the tokens of the models without.
	Unpriced int64 `json:"unpriced_tokens"`
	// Share is the part of the row's dollars in all the day or session
	// cost, with its subagents.
	Share float64 `json:"share"`
	P50   float64 `json:"usd_p50"` // of one return
	P90   float64 `json:"usd_p90"`
	P99   float64 `json:"usd_p99"`
	Worst float64 `json:"usd_max"`

	order string
	each  []float64
	spent float64 // dollars of all the group
}

// Idle is one idle return.
type Idle struct {
	Agent   string  `json:"agent"`
	Session string  `json:"session"`
	Key     string  `json:"key"`
	USD     float64 `json:"usd"`
	Priced  bool    `json:"priced"`
	store.IdleReturn
}

// IdleReport is what `tokens idle --json` prints.
type IdleReport struct {
	By      string    `json:"by"`
	Since   string    `json:"since,omitempty"` // RFC 3339; empty for all
	Rows    []IdleRow `json:"rows"`
	Total   IdleRow   `json:"total"`
	Returns []Idle    `json:"returns"` // the dearest first
}

// IdleBys are the groupings of idle returns.
var IdleBys = []string{"day", "session"}

// IdleReturns adds up the idle returns by o.By: days in order, sessions
// the most dollars first. A session is its own, a run too. Of the options
// it takes Since, By and Loc.
func IdleReturns(d Data, o Options, prices Prices) IdleReport {
	r := IdleReport{By: o.By, Rows: []IdleRow{}, Returns: []Idle{}, Total: IdleRow{Key: "total"}}
	if !o.Since.IsZero() {
		r.Since = o.Since.Format(time.RFC3339)
	}
	rows := map[string]*IdleRow{}
	row := func(e Entry) *IdleRow {
		id, g := groupOf(e, o.By, o.Loc, true)
		if rows[id] == nil {
			rows[id] = &IdleRow{Key: g.Key, Session: g.Session, order: g.order}
		}
		return rows[id]
	}
	for _, e := range d.Entries {
		if e.At.Before(o.Since) {
			continue
		}
		if c, ok := prices.cost(e); ok {
			row(e).spent += c.total()
			r.Total.spent += c.total()
		}
	}
	for _, c := range d.Calls {
		for _, ret := range c.Returns {
			if hourOf(ret.At).Before(o.Since) {
				continue
			}
			e := c.Session
			e.At = ret.At
			_, g := groupOf(e, "session", o.Loc, true)
			i := Idle{Agent: e.Agent, Session: e.Session, Key: g.Key, IdleReturn: ret}
			i.USD, i.Priced = prices.returned(e.Agent, ret)
			r.Returns = append(r.Returns, i)
			row(e).add(i)
			r.Total.add(i)
		}
	}
	for _, row := range rows {
		if row.Returns > 0 {
			row.finish()
			r.Rows = append(r.Rows, *row)
		}
	}
	r.Total.finish()
	slices.SortFunc(r.Rows, func(a, b IdleRow) int {
		if o.By == "day" {
			return cmp.Compare(a.order, b.order)
		}
		return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(a.Key, b.Key))
	})
	slices.SortFunc(r.Returns, func(a, b Idle) int { return cmp.Or(cmp.Compare(b.USD, a.USD), a.At.Compare(b.At)) })
	return r
}

func (r *IdleRow) add(i Idle) {
	r.Returns++
	r.Tokens += i.Tokens
	if !i.Priced {
		r.Unpriced += i.Tokens
		return
	}
	r.USD += i.USD
	r.each = append(r.each, i.USD)
}

func (r *IdleRow) finish() {
	r.Share = part(r.USD, r.spent)
	r.P50, r.P90, r.P99 = quantile(r.each, 0.5), quantile(r.each, 0.9), quantile(r.each, 0.99)
	if len(r.each) > 0 {
		r.Worst = slices.Max(r.each)
	}
}

// WriteJSON prints the report as JSON.
func (r IdleReport) WriteJSON(w io.Writer) error { return writeIndented(w, r) }

// WriteTable prints the first top rows (all for 0), the total, and the
// dearest top returns.
func (r IdleReport) WriteTable(w io.Writer, top int) error {
	rows := [][]string{{r.By, "returns", "tokens", "cost", "share", "p50", "p90", "p99", "worst"}}
	line := func(i IdleRow) []string {
		return []string{
			cut(i.Key, maxKey), number(i.Returns), Count(i.Tokens), dollars(i.USD, i.Unpriced), share(i.Share),
			dollars(i.P50, 0), dollars(i.P90, 0), dollars(i.P99, 0), dollars(i.Worst, 0),
		}
	}
	n := shownOf(len(r.Rows), top)
	for _, i := range r.Rows[:n] {
		rows = append(rows, line(i))
	}
	rows = append(rows, moreRow(len(r.Rows)-n), line(r.Total))
	if err := writeColumns(w, rows); err != nil || len(r.Returns) == 0 {
		return err
	}
	if _, err := io.WriteString(w, "\n"); err != nil {
		return err
	}
	rows = [][]string{{"session", "return", "gap", "context", "tokens", "cost"}}
	n = shownOf(len(r.Returns), top)
	for _, i := range r.Returns[:n] {
		unpriced := int64(0)
		if !i.Priced {
			unpriced = i.Tokens
		}
		rows = append(rows, []string{
			cut(i.Key, maxKey), i.At.Local().Format("Jan 02 15:04"), hours(i.Gap), Count(i.Context), Count(i.Tokens), dollars(i.USD, unpriced),
		})
	}
	return writeColumns(w, append(rows, moreRow(len(r.Returns)-n)))
}

// shownOf is how many of n rows the first top are (all for 0).
func shownOf(n, top int) int {
	if top > 0 {
		return min(n, top)
	}
	return n
}

// moreRow says how many rows are left out, nil for none.
func moreRow(n int) []string {
	if n == 0 {
		return nil
	}
	return []string{fmt.Sprintf("… %d more", n)}
}

// dollars shows an amount, ? for tokens without a price.
func dollars(usd float64, unpriced int64) string {
	switch {
	case unpriced == 0:
		return fmt.Sprintf("$%.2f", usd)
	case usd == 0:
		return "?"
	}
	return fmt.Sprintf("$%.2f+?", usd)
}

func share(x float64) string { return fmt.Sprintf("%.1f%%", 100*x) }

// hours shows seconds as hours.
func hours(seconds int64) string { return fmt.Sprintf("%.1fh", float64(seconds)/3600) }

// orUnknown shows a value, ? for none.
func orUnknown[T any](v *T, show func(T) string) string {
	if v == nil {
		return "?"
	}
	return show(*v)
}

// writeColumns prints rows in columns, the first to the left and the
// others to the right.
func writeColumns(w io.Writer, rows [][]string) error {
	return writeAligned(w, 1, rows)
}

// writeAligned prints rows in columns, the first left ones to the left and
// the others to the right. A nil row is left out; a row of one cell is as
// wide as it is.
func writeAligned(w io.Writer, left int, rows [][]string) error {
	var widths []int
	for _, row := range rows {
		for i, c := range row {
			if len(row) == 1 {
				break
			}
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], cells.Width(c))
		}
	}
	var b strings.Builder
	for _, row := range rows {
		if row == nil {
			continue
		}
		var line strings.Builder
		for i, c := range row {
			if len(row) == 1 {
				line.WriteString(c)
				break
			}
			space := strings.Repeat(" ", widths[i]-cells.Width(c))
			switch {
			case i == 0:
				line.WriteString(c + space)
			case i < left:
				line.WriteString("  " + c + space)
			default:
				line.WriteString("  " + space + c)
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " ") + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}
