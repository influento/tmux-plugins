package attention

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// DefaultSkipSessions hides tmux-overlay's sessions when the global option
// @skip_sessions is unset. Set it to "" to list every session.
const DefaultSkipSessions = "ov-*"

// skipper returns a test for sessions the list, the pickers and the jump
// leave out: names matching a pattern in @skip_sessions (globs, space
// separated).
// Skipper reports the sessions @skip_sessions leaves out of the lists.
func (c *Core) Skipper(ctx context.Context) (func(session string) bool, error) {
	return c.skipper(ctx)
}

func (c *Core) skipper(ctx context.Context) (func(session string) bool, error) {
	v, ok, err := c.Tmux.Option(ctx, "-g", "", "@skip_sessions")
	if err != nil {
		return nil, err
	}
	if !ok {
		v = DefaultSkipSessions
	}
	patterns := strings.Fields(v)
	return func(session string) bool {
		for _, p := range patterns {
			if ok, _ := path.Match(p, session); ok {
				return true
			}
		}
		return false
	}, nil
}

// Row is one pane in the list behind the pickers and the jump key.
type Row struct {
	Rank    int     `json:"rank"`
	Pane    string  `json:"pane"`
	Glyph   string  `json:"glyph"`
	Window  string  `json:"window"`
	Target  string  `json:"target"` // session:window.pane
	Detail  string  `json:"detail"`
	Age     string  `json:"age"`              // "-" for none
	State   string  `json:"state,omitempty"`  // the flag; empty for idle
	At      int64   `json:"at,omitempty"`     // when the flag was set, unix seconds
	Command string  `json:"command"`          // the pane's command
	Session string  `json:"session"`          // the session's name
	Agent   string  `json:"agent,omitempty"`  // the agent the pane's launcher runs
	Title   string  `json:"-"`                // the pane title
	Gone    string  `json:"gone,omitempty"`   // what a sweep dropped
	Reason  string  `json:"reason,omitempty"` // the flag's reason
	Failed  bool    `json:"failed,omitempty"` // a done flag for a run that failed
	IsAgent bool    `json:"-"`                // the pane runs an agent
	IdleAge string  `json:"-"`                // an idle agent's time since its last flag was set; "" for none
	IdleAt  int64   `json:"-"`                // when that flag was set, unix seconds
	Labels  []Label `json:"labels,omitempty"` // what sources report about the pane
	// Subagents is how many subagents run beside the pane's agent.
	Subagents int `json:"subagents,omitempty"`
	// Nested are the agents that run below the pane's agent, by name,
	// one entry each (OptNested).
	Nested []string `json:"nested,omitempty"`
	// Context is how much of its context the pane's agent used, in
	// percent; 0 for unknown.
	Context int `json:"context,omitempty"`
	// ContextTokens is how many tokens that context holds
	// (OptContextTokens); 0 for unknown.
	ContextTokens int64 `json:"context_tokens,omitempty"`
	// Role is the role the pane's agent runs as (OptRole).
	Role string `json:"role,omitempty"`
	// Box is the box the pane's agent runs in (OptBox); "" for none.
	Box string `json:"box,omitempty"`
	// Procs are the non-agent processes currently running in Box.
	Procs []BoxProc `json:"procs,omitempty"`
	// Jobs are the active background jobs of the pane (native and managed).
	Jobs []PaneJob `json:"-"`
	// Cwd is the pane's folder (@agent_cwd, else pane_current_path).
	Cwd string `json:"-"`
	// Model is the pane's agent's model and effort (OptModel).
	Model string `json:"model,omitempty"`
	// ModelName is the model's short name and Effort its effort's level
	// (Core.ModelParts).
	ModelName string `json:"-"`
	Effort    int    `json:"-"`
	// HandoffAt is when the pane's armed handoff fires, unix seconds
	// (OptHandoffAt); 0 for none. HandoffIn is the time left to it.
	HandoffAt int64  `json:"handoff_at,omitempty"`
	HandoffIn string `json:"-"`
	// WarmSince and WarmUntil are the pane's idle session's Warm; 0 for
	// none. Cold: its cache went cold, for ColdWhy. WarmAge is the time
	// since, in seconds.
	WarmSince int64  `json:"warm_since,omitempty"`
	WarmUntil int64  `json:"warm_until,omitempty"`
	Cold      bool   `json:"cold,omitempty"`
	ColdWhy   string `json:"cold_why,omitempty"`
	WarmAge   int64  `json:"-"`
	// AgentState is the agent's own state (OptAgentState), and Asks the
	// turn's asks (OptAsks): send holds a prompt to an agent that waits
	// on the user with no asks, a permission prompt or a dialog.
	AgentState string `json:"agent_state,omitempty"`
	Asks       string `json:"asks,omitempty"`
	// Visible: the pane is on screen in a focused client, as Visible
	// tells.
	Visible bool `json:"visible"`
	// Move is the step of the move that takes the pane's agent to a new
	// session, in a word; "" for none under way.
	Move string `json:"move,omitempty"`
	// Runs are the nested runs that run as a role (OptNestedRoles).
	Runs []RoleRun `json:"runs,omitempty"`
	// Task is the task the pane is bound to (OptTask), and TaskTitle its
	// title.
	Task      string `json:"task,omitempty"`
	TaskTitle string `json:"task_title,omitempty"`
	// Owner is the window name of the pane whose agent owns the pane's
	// agent (OptOwner), and OwnerPane that pane; "" for none.
	Owner     string `json:"owner,omitempty"`
	OwnerPane string `json:"-"`
	// WindowID is tmux's id of the pane's window, SessionID of its
	// session; Linked: the window is in another session too (linked, or
	// in a group of sessions).
	WindowID  string `json:"-"`
	SessionID string `json:"-"`
	Linked    bool   `json:"-"`
	// PanelBefore: the panel is in the pane's window at a lower index,
	// which it took when it joined.
	PanelBefore bool `json:"-"`
}

// RoleRun is a nested run that runs as a role, and when it started.
type RoleRun struct {
	Role  string `json:"role"`
	Start int64  `json:"start,omitempty"` // unix seconds; 0 for unknown
	Age   string `json:"-"`               // how long it runs; "" for unknown
}

// parseRuns reads OptNestedRoles, with each run's age at now.
func parseRuns(v string, now int64) []RoleRun {
	var out []RoleRun
	for _, f := range strings.Fields(v) {
		role, at, _ := strings.Cut(f, "@")
		r := RoleRun{Role: role}
		if start, err := strconv.ParseInt(at, 10, 64); err == nil && start > 0 {
			r.Start, r.Age = start, Humanize(max(now-start, 0))
		}
		out = append(out, r)
	}
	return out
}

// Repo is the repository of the pane's folder, from a label's token
// "repo" (the git label's); "" for none.
func (r Row) Repo() string {
	for _, l := range r.Labels {
		if v := l.Tokens["repo"]; v != "" {
			return v
		}
	}
	return ""
}

// Humanize renders an age in seconds as 5s, 3m, 2h or 4d.
func Humanize(s int64) string {
	switch {
	case s < 60:
		return strconv.FormatInt(s, 10) + "s"
	case s < 3600:
		return strconv.FormatInt(s/60, 10) + "m"
	case s < 86400:
		return strconv.FormatInt(s/3600, 10) + "h"
	}
	return strconv.FormatInt(s/86400, 10) + "d"
}

// floorShown is the largest time at or below s that Humanize shows as it shows
// s: a count down shows another value one second past it.
func floorShown(s int64) int64 {
	unit := int64(1)
	switch {
	case s >= 86400:
		unit = 86400
	case s >= 3600:
		unit = 3600
	case s >= 60:
		unit = 60
	}
	return s - s%unit
}

// AgeChange is how many seconds pass until Humanize shows another value
// for age.
func AgeChange(age int64) int64 {
	switch {
	case age < 60:
		return 1
	case age < 3600:
		return 60 - age%60
	case age < 86400:
		return 3600 - age%3600
	}
	return 86400 - age%86400
}

// TimeLeft is how long it is until something s seconds ahead, in the two
// largest units that count: 1d 5h, 5h 45m, 25m; "" for a time that came. A
// minute under way counts whole, so the last one shows 1m.
func TimeLeft(s int64) string {
	if s <= 0 {
		return ""
	}
	m := (s + 59) / 60
	big, small, units := m/60, m%60, "hm"
	if m >= 24*60 {
		big, small, units = m/(24*60), m%(24*60)/60, "dh"
	}
	switch {
	case big == 0:
		return fmt.Sprintf("%dm", small)
	case small == 0:
		return fmt.Sprintf("%d%c", big, units[0])
	}
	return fmt.Sprintf("%d%c %d%c", big, units[0], small, units[1])
}

// timeLeftChange is how many seconds pass until TimeLeft shows another
// value for s, which is ahead.
func timeLeftChange(s int64) int64 {
	m := (s + 59) / 60
	if m >= 24*60 {
		m -= m % 60 // the hour shows until its last minute is over
	}
	return s - (m-1)*60
}

// NextChange is when, in unix seconds, what the rows show changes with no
// event to tell: an age moves on, or a label's time ends. ok is false when
// nothing will. now is the time the rows were read at.
func NextChange(rows []Row, now int64) (at int64, ok bool) {
	take := func(t int64) {
		if t > now && (!ok || t < at) {
			at, ok = t, true
		}
	}
	for _, r := range rows {
		switch {
		case State(r.State) != Idle && r.At != 0:
			take(now + AgeChange(now-r.At))
		case r.IdleAge != "":
			take(now + AgeChange(now-r.IdleAt))
		}
		if r.HandoffAt > now {
			left := r.HandoffAt - now
			take(min(r.HandoffAt, now+left-floorShown(left)+1))
		}
		if r.WarmSince != 0 && !r.Cold {
			take(now + AgeChange(r.WarmAge))
			take(r.WarmUntil)
		}
		for _, l := range r.Labels {
			if l.Until != 0 {
				take(l.Until)
			}
		}
		for _, run := range r.Runs {
			if run.Start != 0 {
				take(now + AgeChange(now-run.Start))
			}
		}
		for _, j := range r.Jobs {
			if j.Started > 0 {
				take(now + AgeChange(max(now-j.Started, 0)))
			}
		}
	}
	return at, ok
}

// isAgent reports whether a pane's command is an agent: one the core was
// told about, or the one the pane's launcher runs.
func (c *Core) isAgent(cmd, launched string) bool {
	return cmd != "" && (cmd == launched || slices.Contains(c.Agents, cmd))
}

// List returns every pane outside the skipped sessions: flagged panes by
// rank, oldest first; then idle agents and panes whose flag a sweep dropped;
// then everything else. It sweeps first.
func (c *Core) List(ctx context.Context) ([]Row, error) {
	rows, _, err := c.list(ctx)
	return rows, err
}

// list is List, and the time its ages count to, unix seconds.
func (c *Core) list(ctx context.Context) ([]Row, int64, error) {
	dropped, err := c.Sweep(ctx)
	if err != nil {
		return nil, 0, err
	}
	if dropped {
		if err := c.Status(ctx); err != nil {
			return nil, 0, err
		}
	}
	skip, err := c.skipper(ctx)
	if err != nil {
		return nil, 0, err
	}
	cols := []string{
		"#{session_name}", "#{window_index}.#{pane_index}", "#{pane_id}", "#{window_name}",
		"#{@attention}", "#{@attention_reason}", "#{@attention_at}", "#{pane_current_command}",
		"#{@attention_gone}", "#{@agent}", "#{pane_title}", "#{@attention_failed}", "#{" + OptIdleAt + "}",
		"#{" + OptLabels + "}", "#{" + sidebar.OptClient + "}", "#{" + OptSubagents + "}",
		"#{" + OptNested + "}", "#{" + OptContext + "}",
		"#{" + OptRole + "}", "#{" + OptNestedRoles + "}", "#{" + OptTask + "}", "#{" + OptTaskTitle + "}",
		"#{window_id}", "#{session_id}", "#{window_linked}", "#{" + OptModel + "}",
		"#{" + OptOwner + "}", "#{" + OptOwnerName + "}", "#{" + OptHandoffAt + "}",
		"#{" + OptMove + "}", "#{" + OptContextTokens + "}", "#{" + OptWarm + "}",
		"#{" + OptBox + "}", "#{@agent_cwd}", "#{pane_current_path}",
		"#{window_active}#{pane_active}", "#{" + OptAgentState + "}", "#{" + OptAsks + "}",
	}
	out, err := c.Tmux.Output(ctx, "list-panes", "-a", "-F", strings.Join(cols, sep))
	if err != nil {
		return nil, 0, err
	}
	focused, err := c.focusedSessions(ctx)
	if err != nil {
		return nil, 0, err
	}
	now := c.now().Unix()
	fields := len(cols)
	windowOf := map[string]string{}
	panelAt := map[string]int{} // by window id: the panel's pane index
	paneIndex := func(f []string) int {
		_, p, _ := strings.Cut(f[1], ".")
		i, _ := strconv.Atoi(p) // tmux prints numbers
		return i
	}
	for _, l := range lines(out) {
		f := split(l, fields)
		windowOf[f[2]] = f[3]
		if f[14] != "" {
			panelAt[f[22]] = paneIndex(f)
		}
	}
	var rows []Row
	for _, l := range lines(out) {
		f := split(l, fields)
		if skip(f[0]) || f[14] != "" { // the panel is no row of its own
			continue
		}
		r := Row{
			Session: f[0], Target: f[0] + ":" + f[1], Pane: f[2], Window: f[3],
			State: f[4], Reason: f[5], Command: f[7], Gone: f[8], Agent: f[9], Title: f[10],
			Failed: f[4] == string(Done) && f[11] == "1",
			Labels: ParseLabels(f[13], now), Subagents: len(strings.Fields(f[15])),
			Nested: strings.Fields(f[16]),
			Role:   f[18], Runs: parseRuns(f[19], now), Task: f[20], TaskTitle: f[21],
			WindowID: f[22], SessionID: f[23], Linked: f[24] == "1",
			Model: f[25], Box: f[32], Cwd: cmp.Or(f[33], f[34]),
		}
		if at, ok := panelAt[f[22]]; ok && at < paneIndex(f) {
			r.PanelBefore = true
		}
		r.At, _ = strconv.ParseInt(f[6], 10, 64) // unset or garbled: no age
		r.Context, _ = strconv.Atoi(f[17])       // unset or garbled: unknown
		r.ContextTokens, _ = strconv.ParseInt(f[30], 10, 64)
		r.IsAgent = c.isAgent(r.Command, r.Agent)
		r.Visible = f[35] == onScreen && focused[r.SessionID]
		if r.IsAgent {
			r.AgentState, r.Asks = f[36], f[37]
		}
		if r.IsAgent && f[26] != "" { // a pane where no agent runs has none yet, or none now
			r.OwnerPane, r.Owner = f[26], cmp.Or(windowOf[f[26]], f[27])
		}
		if at, err := strconv.ParseInt(f[28], 10, 64); err == nil && r.IsAgent && at > now {
			r.HandoffAt, r.HandoffIn = at, Humanize(at-now)
		}
		if w, ok := ParseWarm(f[31]); ok && r.IsAgent {
			r.WarmSince, r.WarmUntil, r.WarmAge = w.Since, w.Until, max(now-w.Since, 0)
			if now >= w.Until {
				r.Cold, r.ColdWhy = true, w.Why
			}
		}
		if r.Model != "" && c.ModelParts != nil {
			r.ModelName, r.Effort = c.ModelParts(r.Agent, r.Model)
		}
		if f[29] != "" && c.MoveStep != nil {
			r.Move = c.MoveStep(f[29])
		}
		describe(&r, now, r.IsAgent)
		if at, err := strconv.ParseInt(f[12], 10, 64); err == nil && r.IsAgent && r.State == "" && at > 0 {
			r.IdleAge, r.IdleAt = Humanize(max(now-at, 0)), at
		}
		rows = append(rows, r)
	}
	if c.Boxes != nil {
		live, _ := c.Boxes(ctx, now)
		for i := range rows {
			if rows[i].Box != "" {
				rows[i].Procs = live[rows[i].Box]
			}
		}
	}
	if c.Jobs != nil {
		byPane := c.Jobs(ctx, now)
		for i := range rows {
			if js := byPane[rows[i].Pane]; len(js) > 0 {
				rows[i].Jobs = js
			}
		}
	}
	SortRows(rows)
	return rows, now, nil
}

// describe fills a row's rank, glyph, detail and age.
func describe(r *Row, now int64, agent bool) {
	st := State(r.State)
	r.Glyph = st.Glyph()
	if r.Failed {
		r.Glyph = FailedGlyph
	}
	r.Age = "-"
	switch {
	case st != Idle:
		r.Rank = st.Rank()
		r.Detail = cmp.Or(r.Reason, r.State)
		if r.At != 0 {
			r.Age = Humanize(now - r.At)
		}
	case r.Gone != "":
		r.Rank, r.Detail = 3, "flag dropped · "+r.Gone
	case agent:
		r.Rank, r.Detail = 3, "idle · "+trimSpinner(r.Title)
	default:
		r.Rank, r.Detail = 4, r.Command
	}
}

// trimSpinner drops the status glyph an agent puts before its pane title
// ("✳ fix the tests").
func trimSpinner(title string) string {
	r, n := utf8.DecodeRuneInString(title)
	if n > 0 && !unicode.IsLetter(r) && !unicode.IsDigit(r) && strings.HasPrefix(title[n:], " ") {
		return title[n+1:]
	}
	return title
}

// SortRows orders rows by rank, then oldest flag first, then target.
func SortRows(rows []Row) {
	slices.SortStableFunc(rows, func(a, b Row) int {
		return cmp.Or(cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.At, b.At), strings.Compare(a.Target, b.Target))
	})
}

// SessionRow is one row of the session picker.
type SessionRow struct {
	Session string
	Display string // the session's name and its windows, with colour escapes
	Rank    int    // the best rank among its windows
}

// Window is one window as the session picker shows it.
type Window struct {
	Session string
	Name    string
	State   State
	Failed  bool // its done flag is for a run that failed
}

// ansiFg is a true-colour foreground escape for a #rrggbb colour, nothing
// for a named one.
func ansiFg(colour string) string {
	h := strings.TrimPrefix(colour, "#")
	if len(h) != 6 {
		return ""
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", v>>16, v>>8&0xff, v&0xff)
}

// truncRunes cuts s to n characters.
func truncRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// RenderSessionRows lays out the picker: one row per session in the given
// order, its windows in aligned columns, each with its flag glyph before the
// name. Flagged sessions come first by their best rank.
func RenderSessionRows(sessions []string, windows []Window, col Colours) []SessionRow {
	const nameWidth = 16
	type cell struct{ mark, name string }
	cells := map[string][]cell{}
	rank := map[string]int{}
	for _, s := range sessions {
		rank[s] = 9
	}
	var widths []int
	marks := map[State]string{
		NeedsYou: ansiFg(col.NeedsYou) + "? \x1b[0m",
		Done:     ansiFg(col.Done) + "✓ \x1b[0m",
		Working:  ansiFg(col.Working) + "● \x1b[0m",
	}
	for _, w := range windows {
		if _, ok := rank[w.Session]; !ok {
			continue
		}
		name := truncRunes(w.Name, nameWidth)
		mark, ok := marks[w.State]
		if !ok {
			mark = "  "
		}
		if w.State == Done && w.Failed {
			mark = ansiFg(col.Failed) + FailedGlyph + " \x1b[0m"
		}
		rank[w.Session] = min(rank[w.Session], w.State.Rank())
		i := len(cells[w.Session])
		cells[w.Session] = append(cells[w.Session], cell{mark, name})
		if i == len(widths) {
			widths = append(widths, 0)
		}
		widths[i] = max(widths[i], utf8.RuneCountInString(name))
	}
	rows := make([]SessionRow, 0, len(sessions))
	for _, s := range sessions {
		var b strings.Builder
		cs := cells[s]
		for i, c := range cs {
			b.WriteString(c.mark + c.name)
			if i < len(cs)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c.name)+3))
			}
		}
		head := truncRunes(s, 14)
		head += strings.Repeat(" ", 14-utf8.RuneCountInString(head))
		rows = append(rows, SessionRow{Session: s, Display: head + " " + b.String(), Rank: rank[s]})
	}
	slices.SortStableFunc(rows, func(a, b SessionRow) int { return cmp.Compare(a.Rank, b.Rank) })
	return rows
}

// SessionRows returns the session picker's rows, skipped sessions left out.
// It sweeps first.
func (c *Core) SessionRows(ctx context.Context) ([]SessionRow, error) {
	dropped, err := c.Sweep(ctx)
	if err != nil {
		return nil, err
	}
	if dropped {
		if err := c.Status(ctx); err != nil {
			return nil, err
		}
	}
	skip, err := c.skipper(ctx)
	if err != nil {
		return nil, err
	}
	out, err := c.Tmux.Output(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return nil, err
	}
	var sessions []string
	for _, s := range lines(out) {
		if !skip(s) {
			sessions = append(sessions, s)
		}
	}
	out, err = c.Tmux.Output(ctx, "list-windows", "-a", "-F",
		"#{session_name}"+sep+"#{window_name}"+sep+"#{@attention_win}"+sep+"#{@attention_win_failed}")
	if err != nil {
		return nil, err
	}
	var windows []Window
	for _, l := range lines(out) {
		f := split(l, 4)
		windows = append(windows, Window{Session: f[0], Name: f[1], State: State(f[2]), Failed: f[3] == "1"})
	}
	return RenderSessionRows(sessions, windows, c.colours(ctx)), nil
}

// QueryWords splits a search query into its words.
func QueryWords(query string) []string { return strings.Fields(query) }

// lowerRunes is s in lower case, rune for rune.
func lowerRunes(s string) []rune {
	runes := []rune(s)
	for i, r := range runes {
		runes[i] = unicode.ToLower(r)
	}
	return runes
}

// MatchesAll reports whether s holds each of words, case aside.
func MatchesAll(s string, words []string) bool {
	text := lowerRunes(s)
	for _, w := range words {
		if matchAt(text, lowerRunes(w), 0) < 0 {
			return false
		}
	}
	return true
}

// matchAt returns the first index at or after from where word starts in
// text, or -1.
func matchAt(text, word []rune, from int) int {
	for i := from; i+len(word) <= len(text); i++ {
		if slices.Equal(text[i:i+len(word)], word) {
			return i
		}
	}
	return -1
}

// highlight underlines each place a word matches in s, case aside.
func highlight(s string, words []string) string {
	if s == "" || len(words) == 0 {
		return s
	}
	return underline([]rune(s), Matched(s, words))
}

// Matched marks each rune of s that a match of one of words covers.
func Matched(s string, words []string) []bool {
	lower := lowerRunes(s)
	marked := make([]bool, len(lower))
	for _, w := range words {
		word := lowerRunes(w)
		for i := matchAt(lower, word, 0); i >= 0; i = matchAt(lower, word, i+len(word)) {
			for j := range word {
				marked[i+j] = true
			}
		}
	}
	return marked
}

// underline is runes with each marked run underlined.
func underline(runes []rune, marked []bool) string {
	var b strings.Builder
	on := false
	for i, r := range runes {
		if marked[i] != on {
			on = marked[i]
			if on {
				b.WriteString("\x1b[4m")
			} else {
				b.WriteString("\x1b[24m")
			}
		}
		b.WriteRune(r)
	}
	if on {
		b.WriteString("\x1b[24m")
	}
	return b.String()
}
