package attention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OptLabels is the pane option that holds a pane's labels: a JSON list,
// one entry per source, in the order the sources first reported.
const OptLabels = "@labels"

// OptSubagents is the pane option that lists, by id and space-separated,
// the subagents that run beside the pane's agent. The agent layer keeps
// it; the panel shows how many.
const OptSubagents = "@agent_subagents"

// OptContext is the pane option that holds how much of its context the
// pane's agent used, in percent of its limit. The agent layer keeps it; the
// panel shows it before the age.
const OptContext = "@agent_context"

// OptContextTokens is the pane option that holds how many tokens the
// context of the pane's agent holds: the share's numerator. The agent layer
// keeps it with OptContext; the open row shows it in the model column.
const OptContextTokens = "@agent_context_tokens"

// OptModel is the pane option that holds the model of the pane's agent's
// last model call and its effort, as the agent's adapter names them. The
// agent layer keeps it; the panel shows its short name in the model column
// (Core.ModelParts) and the whole after the labels.
const OptModel = "@agent_model"

// OptAgentState is the pane option that holds the agent's own last
// state, kept when a flag is seen: a needs-you flag of a turn's question
// leaves it done.
const OptAgentState = "@agent_state"

// OptAsks is the pane option that holds the reason of the needs-you flag
// that the turn's end set from what the turn asks the user (the agent
// layer's asks.go): the agent idles, as at a done. While the turn is
// held, the reason its end will set.
const OptAsks = "@agent_asks"

// OptHandoffAt is the pane option that holds when the pane's armed
// handoff fires, unix seconds. The agent layer keeps it; the panel shows
// the time left first on the labels' line.
const OptHandoffAt = "@agent_handoff_at"

// handoffMark marks the time left to a pane's handoff.
const handoffMark = "↻ "

// OptWarm is the pane option that holds the cache state of the pane's idle
// session, a Warm. The agent layer keeps it, until the session's next
// prompt; the panel shows it.
const OptWarm = "@agent_warm"

// Warm is the cache state of an idle session: since when it is idle (its
// last real turn's end) and until when its cache is warm, unix seconds,
// and why it is not kept warm past that, in a word or two; "" while
// nothing said. OptWarm holds "SINCE UNTIL[ WHY]".
type Warm struct {
	Since, Until int64
	Why          string
}

// ParseWarm reads an OptWarm value; ok is false for none.
func ParseWarm(v string) (w Warm, ok bool) {
	f := strings.SplitN(v, " ", 3)
	if len(f) < 2 {
		return Warm{}, false
	}
	since, err1 := strconv.ParseInt(f[0], 10, 64)
	until, err2 := strconv.ParseInt(f[1], 10, 64)
	if err1 != nil || err2 != nil || since <= 0 {
		return Warm{}, false
	}
	w = Warm{Since: since, Until: until}
	if len(f) == 3 {
		w.Why = f[2]
	}
	return w, true
}

func (w Warm) String() string {
	return strings.TrimSpace(strconv.FormatInt(w.Since, 10) + " " + strconv.FormatInt(w.Until, 10) + " " + w.Why)
}

// OptMove is the pane option that names the record of the move that takes
// the pane's agent to a new session. The agent layer keeps it; the panel
// shows the move under the row's name while it goes on (Core.MoveStep).
const OptMove = "@agent_move"

// OptNested is the pane option that lists, by name and space-separated,
// the agent processes that run below the pane's agent without being its
// subagents: a script of claude -p runs it started, say. The agent layer
// keeps it; the panel shows how many, with each agent's mark.
const OptNested = "@agent_nested"

// OptBox is the pane option that names the box the pane's agent runs in
// (agentbox): the launcher's systemd scope, which holds every process the
// agent starts. Empty for an agent outside one.
const OptBox = "@agent_box"

// OptRole is the pane option that holds the role the pane's agent runs
// as: the agent type a tool started it with. The agent layer keeps it; the
// panel shows it in its role column.
const OptRole = "@agent_role"

// OptNestedRoles is the pane option that lists the nested runs (OptNested)
// that run as a role: role@start for each, start in unix seconds,
// space-separated. The panel shows a task's background role from it.
const OptNestedRoles = "@agent_nested_roles"

// OptTask binds a pane to an open task (source/id), and OptTaskTitle
// holds the task's title: the panel shows a task's windows as one row.
const (
	OptTask      = "@agent_task"
	OptTaskTitle = "@agent_task_title"
)

// OptOwner holds the pane whose agent started (or adopted) the pane's
// agent, and OptOwnerName that pane's window name, kept for when the pane
// is gone. The agent layer keeps them; the panel shows the agent under
// its owner.
const (
	OptOwner     = "@agent_owner"
	OptOwnerName = "@agent_owner_name"
)

// Label is what one source (a tool, or tmux-agent itself) says about a
// pane: a short text the panel shows on the row's second line, and tokens
// for tools to read. The core knows no source and no token.
type Label struct {
	Source string            `json:"source"`
	Text   string            `json:"text,omitempty"`
	Tokens map[string]string `json:"tokens,omitempty"`
	// Until is when the label goes, unix seconds; 0 for never.
	Until int64 `json:"until,omitempty"`
}

// Shown is the label's text, else its tokens' values in name order.
func (l Label) Shown() string {
	if l.Text != "" {
		return l.Text
	}
	var vals []string
	for _, k := range slices.Sorted(maps.Keys(l.Tokens)) {
		vals = append(vals, l.Tokens[k])
	}
	return strings.Join(vals, " ")
}

// Limits of a label.
const (
	MaxLabelText  = 64
	maxLabelValue = 64
	maxTokens     = 16
)

var labelName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ErrBadLabel is a label the core refuses.
var ErrBadLabel = errors.New("bad label")

// Valid checks a label's names and lengths. Text and values must hold no
// control characters: they go on one line.
func (l Label) Valid() error {
	if !labelName.MatchString(l.Source) {
		return fmt.Errorf("%w: source %q: use a-z, 0-9, _ and -, up to 32", ErrBadLabel, l.Source)
	}
	if err := labelText("text", l.Text, MaxLabelText); err != nil {
		return err
	}
	if len(l.Tokens) > maxTokens {
		return fmt.Errorf("%w: more than %d tokens", ErrBadLabel, maxTokens)
	}
	for k, v := range l.Tokens {
		if !labelName.MatchString(k) {
			return fmt.Errorf("%w: token %q: use a-z, 0-9, _ and -, up to 32", ErrBadLabel, k)
		}
		if err := labelText("token "+k, v, maxLabelValue); err != nil {
			return err
		}
	}
	return nil
}

func labelText(what, s string, n int) error {
	if utf8.RuneCountInString(s) > n {
		return fmt.Errorf("%w: %s longer than %d characters", ErrBadLabel, what, n)
	}
	if strings.ContainsFunc(s, unicode.IsControl) || !utf8.ValidString(s) {
		return fmt.Errorf("%w: %s holds a control character", ErrBadLabel, what)
	}
	return nil
}

// empty reports whether the label says nothing: reporting it clears the
// source's label.
func (l Label) empty() bool { return l.Text == "" && len(l.Tokens) == 0 }

// ParseLabels reads a pane's @labels and leaves out the labels past their
// time. A garbled value reads as none.
func ParseLabels(raw string, now int64) []Label {
	if raw == "" {
		return nil
	}
	var ls []Label
	if err := json.Unmarshal([]byte(raw), &ls); err != nil {
		return nil
	}
	return slices.DeleteFunc(ls, func(l Label) bool { return l.Until != 0 && l.Until <= now })
}

// withLabel is labels with l in place of its source's label, or after the
// others when the source is new; an empty l removes it.
func withLabel(labels []Label, l Label) []Label {
	i := slices.IndexFunc(labels, func(o Label) bool { return o.Source == l.Source })
	switch {
	case l.empty() && i >= 0:
		return slices.Delete(labels, i, i+1)
	case l.empty():
		return labels
	case i >= 0:
		labels[i] = l
		return labels
	}
	return append(labels, l)
}

// Report sets the pane's label from l.Source to l, or clears it when l has
// neither text nor tokens. It writes only when the labels change. The
// caller holds the lock: two reports would race on the one option.
func (c *Core) Report(ctx context.Context, pane string, l Label) error {
	if err := l.Valid(); err != nil {
		return err
	}
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{"+OptLabels+"}"+sep+c.ChangedGuard+sep+c.EventFormat)
	if err != nil {
		return err
	}
	f := split(out, 3) // the last, EventFormat's, can hold sep
	raw := f[0]
	if HasLabel(raw, l, c.now().Unix()) {
		return nil
	}
	labels := ParseLabels(raw, c.now().Unix())
	var was Label
	if i := slices.IndexFunc(labels, func(o Label) bool { return o.Source == l.Source }); i >= 0 {
		was = labels[i]
	}
	labels = withLabel(labels, l)
	args := []string{"set-option", "-pu", "-t", pane, OptLabels}
	if len(labels) > 0 {
		b, err := json.Marshal(labels)
		if err != nil {
			return err
		}
		args = []string{"set-option", "-p", "-t", pane, OptLabels, string(b)}
	}
	if _, err := c.Tmux.Run(ctx, args...); err != nil {
		return err
	}
	if c.ChangedGuard == "" || f[1] != "" {
		c.changed(ctx)
	}
	if c.OnLabel != nil && (was.Text != l.Text || !maps.Equal(was.Tokens, l.Tokens)) {
		c.OnLabel(LabelChange{Pane: pane, From: was, To: l, Info: f[2]})
	}
	return nil
}

// LabelChange is a change of what a pane's label from one source says,
// for Core.OnLabel: From or To is empty (no text, no tokens) when there
// was none, or is none now.
type LabelChange struct {
	Pane     string
	From, To Label
	// Info is what Core.EventFormat gave for the pane.
	Info string
}

// HasLabel reports whether Report would leave labels raw (an OptLabels
// value) as they are at now: l is in them as it is, or is empty and its
// source is not, and none of them is past its time.
func HasLabel(raw string, l Label, now int64) bool {
	old := ParseLabels(raw, now)
	expired := len(old) < len(ParseLabels(raw, 0))
	return !expired && slices.EqualFunc(old, withLabel(slices.Clone(old), l), sameLabel)
}

func sameLabel(a, b Label) bool {
	return a.Source == b.Source && a.Text == b.Text && a.Until == b.Until && maps.Equal(a.Tokens, b.Tokens)
}
