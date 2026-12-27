package claude

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

// Named is the name --name (or -n) gives the session; "" for none.
func (Claude) Named(args []string) string {
	name := ""
	for i, a := range args {
		switch {
		case a == "--":
			return name
		case a == "--name" || a == "-n":
			if i+1 < len(args) {
				name = args[i+1]
			}
		case strings.HasPrefix(a, "--name="):
			name = strings.TrimPrefix(a, "--name=")
		}
	}
	return name
}

// WithName drops each name args give and starts the session under name.
func (Claude) WithName(args []string, name string) []string {
	out := make([]string, 0, len(args)+2)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			out = append(out, args[i:]...)
			i = len(args)
		case a == "--name" || a == "-n":
			i++ // and its value
		case strings.HasPrefix(a, "--name="):
		default:
			out = append(out, a)
		}
	}
	at := slices.Index(out, "--")
	if at < 0 {
		return append(out, "--name", name)
	}
	return slices.Insert(out, at, "--name", name)
}

// RenameInput is Claude Code's /rename, which takes the rest of the line,
// spaces too.
func (Claude) RenameInput(name string) string { return "/rename " + name }

var (
	sgr = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
	// dim is text drawn faint: the placeholder an empty input box shows
	// (`Try "fix typecheck errors"`).
	dim = regexp.MustCompile(`\x1b\[2m[^\x1b]*`)
)

const (
	promptMark = "❯"
	ruleChar   = '─'
	// vim mode's modes in which typed text is not text: a rename typed in
	// would run as vim commands.
	vimNormal = "-- NORMAL --"
	vimVisual = "-- VISUAL"
)

// Ready: the process's file says idle, or no status yet (a session that
// has run no turn), and the input box is empty.
func (c Claude) Ready(pid int, session, screen string, getenv func(string) string) bool {
	f, ok := c.process(pid, session, getenv)
	if !ok || (f.Status != "" && !slices.Contains(idleStatuses, f.Status)) {
		return false
	}
	raw, text, ok := inputBox(screen)
	return ok && inputEmpty(raw, text)
}

// inputBox finds Claude Code's input box: the lines between two rules, the
// upper one with the session's name in it, the first of them starting with
// ❯ at column 0. raw are its lines as drawn, text as read, the ❯ left out.
// ok is false without one, or in a vim mode in which keys are no text.
func inputBox(screen string) (raw, text []string, ok bool) {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	plain := make([]string, len(lines))
	for i, l := range lines {
		// Only the right: the box starts at column 0, and a draft's
		// next lines start two columns in, whatever they hold.
		plain[i] = strings.TrimRightFunc(sgr.ReplaceAllString(l, ""), unicode.IsSpace)
	}
	low := len(plain) - 1
	for low >= 0 && !isRule(plain[low]) {
		low--
	}
	up := low - 1
	for up >= 0 && !strings.HasPrefix(plain[up], string(ruleChar)) {
		up--
	}
	if up < 0 || low-up < 2 {
		return nil, nil, false
	}
	first, ok := strings.CutPrefix(plain[up+1], promptMark)
	if !ok {
		return nil, nil, false
	}
	for _, below := range plain[low+1:] {
		if strings.Contains(below, vimNormal) || strings.Contains(below, vimVisual) {
			return nil, nil, false
		}
	}
	raw, text = slices.Clone(lines[up+1:low]), slices.Clone(plain[up+1:low])
	raw[0] = raw[0][strings.Index(raw[0], promptMark)+len(promptMark):]
	text[0] = first
	return raw, text, true
}

// inputEmpty reports whether the input box holds nothing but the faint
// placeholder.
func inputEmpty(raw, text []string) bool {
	if len(raw) != 1 || len(text) != 1 {
		return false
	}
	return strings.TrimSpace(text[0]) == "" || strings.TrimSpace(sgr.ReplaceAllString(dim.ReplaceAllString(raw[0], ""), "")) == ""
}

// Draft: the box holds more than the faint placeholder.
func (Claude) Draft(screen string) (draft, ok bool) {
	raw, text, ok := inputBox(screen)
	if !ok {
		return false, false
	}
	return !inputEmpty(raw, text), true
}

// InputHolds: Claude Code wraps the box's text, so white space does not
// count. A long paste it shows as a placeholder is not the text.
func (Claude) InputHolds(screen, text string) bool {
	raw, box, ok := inputBox(screen)
	return ok && !inputEmpty(raw, box) && agent.PromptKey(strings.Join(box, "\n")) == agent.PromptKey(text)
}

// ClearInput: Ctrl-C empties a box with text in it, all its lines.
func (Claude) ClearInput(string) []string { return []string{"C-c"} }

// isRule is a line of rule characters only.
func isRule(s string) bool {
	return s != "" && strings.Trim(s, string(ruleChar)) == ""
}
