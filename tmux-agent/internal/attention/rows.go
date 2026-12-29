package attention

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/cells"
)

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
	for f := range strings.FieldsSeq(v) {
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
		for _, pr := range r.Procs {
			if pr.Started > 0 {
				take(now + AgeChange(max(now-pr.Started, 0)))
			}
		}
	}
	return at, ok
}

// The fields of list's line of a pane, by their place in it.
const (
	listSession = iota
	listIndex
	listPane
	listWindow
	listState
	listReason
	listAt
	listCommand
	listGone
	listAgent
	listTitle
	listFailed
	listIdleAt
	listLabels
	listPanel
	listSubagents
	listNested
	listContext
	listRole
	listNestedRoles
	listTask
	listTaskTitle
	listWindowID
	listSessionID
	listLinked
	listModel
	listOwner
	listOwnerName
	listHandoffAt
	listMove
	listContextTokens
	listWarm
	listBox
	listAgentCwd
	listPaneCwd
	listOnScreen
	listAgentState
	listAsks
	listFields // how many there are
)

// onScreen is #{window_active}#{pane_active} of the pane its session
// shows.
const onScreen = "11"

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
		r.Rank, r.Detail = rankIdleAgent, "flag dropped · "+r.Gone
	case agent:
		r.Rank, r.Detail = rankIdleAgent, "idle · "+trimSpinner(r.Title)
	default:
		r.Rank, r.Detail = rankPlainPane, r.Command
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

// RenderSessionRows lays out the picker: one row per session in the given
// order, its windows in aligned columns, each with its flag glyph before the
// name. Flagged sessions come first by their best rank.
func RenderSessionRows(sessions []string, windows []Window, col Colours) []SessionRow {
	const nameWidth = 16
	type cell struct{ mark, name string }
	bySession := map[string][]cell{}
	rank := map[string]int{}
	for _, s := range sessions {
		rank[s] = rankNone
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
		name := cells.Cut(w.Name, nameWidth)
		mark, ok := marks[w.State]
		if !ok {
			mark = "  "
		}
		if w.State == Done && w.Failed {
			mark = ansiFg(col.Failed) + FailedGlyph + " \x1b[0m"
		}
		rank[w.Session] = min(rank[w.Session], w.State.Rank())
		i := len(bySession[w.Session])
		bySession[w.Session] = append(bySession[w.Session], cell{mark, name})
		if i == len(widths) {
			widths = append(widths, 0)
		}
		widths[i] = max(widths[i], cells.Width(name))
	}
	rows := make([]SessionRow, 0, len(sessions))
	for _, s := range sessions {
		var b strings.Builder
		cs := bySession[s]
		for i, c := range cs {
			b.WriteString(c.mark + c.name)
			if i < len(cs)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-cells.Width(c.name)+3))
			}
		}
		head := cells.Cut(s, 14)
		head += strings.Repeat(" ", 14-cells.Width(head))
		rows = append(rows, SessionRow{Session: s, Display: head + " " + b.String(), Rank: rank[s]})
	}
	slices.SortStableFunc(rows, func(a, b SessionRow) int { return cmp.Compare(a.Rank, b.Rank) })
	return rows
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

// listEnv is what parseListRows needs besides list's lines.
type listEnv struct {
	now     int64                     // unix seconds
	skip    func(session string) bool // the sessions to leave out
	focused map[string]bool           // the ids of the sessions a focused client shows
	isAgent func(cmd, launched string) bool
	// Core.ModelParts and Core.MoveStep; nil for none.
	modelParts func(agent, model string) (name string, level int)
	moveStep   func(record string) string
}

// parseListRows reads list's lines, one per pane, in tmux's order.
func parseListRows(out string, env listEnv) []Row {
	windowOf := map[string]string{}
	panelAt := map[string]int{} // by window id: the panel's pane index
	paneIndex := func(f []string) int {
		_, p, _ := strings.Cut(f[listIndex], ".")
		i, _ := strconv.Atoi(p) // tmux prints numbers
		return i
	}
	for _, l := range lines(out) {
		f := split(l, listFields)
		windowOf[f[listPane]] = f[listWindow]
		if f[listPanel] != "" {
			panelAt[f[listWindowID]] = paneIndex(f)
		}
	}
	var rows []Row
	for _, l := range lines(out) {
		f := split(l, listFields)
		if env.skip(f[listSession]) || f[listPanel] != "" { // the panel is no row of its own
			continue
		}
		r := Row{
			Session: f[listSession], Target: f[listSession] + ":" + f[listIndex], Pane: f[listPane], Window: f[listWindow],
			State: f[listState], Reason: f[listReason], Command: f[listCommand], Gone: f[listGone], Agent: f[listAgent], Title: f[listTitle],
			Failed: f[listState] == string(Done) && f[listFailed] == "1",
			Labels: ParseLabels(f[listLabels], env.now), Subagents: len(strings.Fields(f[listSubagents])),
			Nested: strings.Fields(f[listNested]),
			Role:   f[listRole], Runs: parseRuns(f[listNestedRoles], env.now), Task: f[listTask], TaskTitle: f[listTaskTitle],
			WindowID: f[listWindowID], SessionID: f[listSessionID], Linked: f[listLinked] == "1",
			Model: f[listModel], Box: f[listBox], Cwd: cmp.Or(f[listAgentCwd], f[listPaneCwd]),
		}
		if at, ok := panelAt[f[listWindowID]]; ok && at < paneIndex(f) {
			r.PanelBefore = true
		}
		r.At, _ = strconv.ParseInt(f[listAt], 10, 64) // unset or garbled: no age
		r.Context, _ = strconv.Atoi(f[listContext])   // unset or garbled: unknown
		r.ContextTokens, _ = strconv.ParseInt(f[listContextTokens], 10, 64)
		r.IsAgent = env.isAgent(r.Command, r.Agent)
		r.Visible = f[listOnScreen] == onScreen && env.focused[r.SessionID]
		if r.IsAgent {
			r.AgentState, r.Asks = f[listAgentState], f[listAsks]
		}
		if r.IsAgent && f[listOwner] != "" { // a pane where no agent runs has none yet, or none now
			r.OwnerPane, r.Owner = f[listOwner], cmp.Or(windowOf[f[listOwner]], f[listOwnerName])
		}
		if at, err := strconv.ParseInt(f[listHandoffAt], 10, 64); err == nil && r.IsAgent && at > env.now {
			r.HandoffAt, r.HandoffIn = at, Humanize(at-env.now)
		}
		if w, ok := ParseWarm(f[listWarm]); ok && r.IsAgent {
			r.WarmSince, r.WarmUntil, r.WarmAge = w.Since, w.Until, max(env.now-w.Since, 0)
			if env.now >= w.Until {
				r.Cold, r.ColdWhy = true, w.Why
			}
		}
		if r.Model != "" && env.modelParts != nil {
			r.ModelName, r.Effort = env.modelParts(r.Agent, r.Model)
		}
		if f[listMove] != "" && env.moveStep != nil {
			r.Move = env.moveStep(f[listMove])
		}
		describe(&r, env.now, r.IsAgent)
		if at, err := strconv.ParseInt(f[listIdleAt], 10, 64); err == nil && r.IsAgent && r.State == "" && at > 0 {
			r.IdleAge, r.IdleAt = Humanize(max(env.now-at, 0)), at
		}
		rows = append(rows, r)
	}
	return rows
}

// matchAnyPattern reports whether session matches one of the globs.
func matchAnyPattern(patterns []string, session string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, session); ok {
			return true
		}
	}
	return false
}
