package agy

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

var (
	sgr = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
	// dim matches faint (SGR 2) or muted gray (SGR 90) placeholder text
	// drawn in an empty input box (e.g. "Auto mode: edits & safe commands...").
	dim = regexp.MustCompile(`\x1b\[(?:2|90)m[^\x1b]*`)
)

const (
	promptMark = ">"
	ruleChar   = '─'
	// bannerMaxLines is the tallest rule-framed footer banner (e.g. a running
	// timer or background task) that inputBox steps over to reach the box.
	bannerMaxLines = 6
	// queuedMark ends each prompt the user queued during a turn, drawn
	// up to queuedAbove lines above the input box (a tip line can come
	// between); queuedHint ends the footer line below it ("Press %s to
	// edit queued messages", the key as bound). agy sends a queued prompt
	// and one typed in after it as one.
	queuedMark  = "to send immediately)"
	queuedHint  = "to edit queued messages"
	queuedAbove = 3
)

// Draft reports whether agy's input box on screen (capture-pane -e) holds
// user-typed text, or the user queued a prompt during a turn that agy has
// not sent yet. ok is false when no input box is visible (for example,
// when a modal dialog such as /model or ? shortcuts is open).
//
// agy draws its input box between two full-width horizontal rules ('─' from
// column 0), with the first line starting with '>' at column 0 (drawn in
// bright blue, \x1b[94m>\x1b[39m). Continuation lines of a multi-line draft
// are indented by two spaces.
type screenBox struct {
	raw   []string
	plain []string
	up    int
	low   int
	ok    bool
}

func (Agy) Draft(screen string) (draft, ok bool) {
	b := inputBox(screen)
	if !b.ok {
		return false, false
	}
	if queued(b.plain, b.up, b.low) {
		return true, true
	}
	return !b.empty(), true
}

// inputBox splits screen into raw and plain (SGR-stripped, right-trimmed)
// lines and locates agy's input box between its upper and lower rules. It
// steps over a compact same-width footer banner below the box (such as a
// running timer or background task).
func inputBox(screen string) screenBox {
	raw := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	plain := make([]string, len(raw))
	for i, l := range raw {
		plain[i] = strings.TrimRightFunc(sgr.ReplaceAllString(l, ""), unicode.IsSpace)
	}
	low := len(plain) - 1
	for low >= 0 && !isRule(plain[low]) {
		low--
	}
	for low > 0 {
		up := low - 1
		for up >= 0 && !isRule(plain[up]) {
			up--
		}
		if up < 0 {
			return screenBox{raw: raw, plain: plain}
		}
		if low-up >= 2 && strings.HasPrefix(plain[up+1], promptMark) {
			return screenBox{raw: raw, plain: plain, up: up, low: low, ok: true}
		}
		if len(plain[up]) != len(plain[low]) || low-up > bannerMaxLines {
			return screenBox{raw: raw, plain: plain}
		}
		low = up
	}
	return screenBox{raw: raw, plain: plain}
}

// empty reports whether the input box holds nothing but whitespace or a
// dim/muted placeholder.
func (b screenBox) empty() bool {
	if b.low-b.up > 2 {
		return false
	}
	first, _ := strings.CutPrefix(b.plain[b.up+1], promptMark)
	if strings.TrimSpace(first) == "" {
		return true
	}
	rawLine := b.raw[b.up+1]
	rawAfter := rawLine[strings.Index(rawLine, promptMark)+len(promptMark):]
	return strings.TrimSpace(sgr.ReplaceAllString(dim.ReplaceAllString(rawAfter, ""), "")) == ""
}

// queued reports whether a prompt the user queued waits: its line above
// the box's upper rule up, or the hint in the footer below low.
func queued(plain []string, up, low int) bool {
	for _, l := range plain[max(up-queuedAbove, 0):up] {
		if strings.HasSuffix(l, queuedMark) {
			return true
		}
	}
	for _, l := range plain[low+1:] {
		if strings.Contains(l, queuedHint) {
			return true
		}
	}
	return false
}

func isRule(s string) bool {
	return s != "" && strings.Trim(s, string(ruleChar)) == ""
}

// InputHolds reports whether agy's input box on screen holds exactly text
// (ignoring whitespace wrapping, and never matching a dim placeholder).
func (Agy) InputHolds(screen, text string) bool {
	b := inputBox(screen)
	if !b.ok || b.empty() {
		return false
	}
	first, _ := strings.CutPrefix(b.plain[b.up+1], promptMark)
	box := append([]string{first}, b.plain[b.up+2:b.low]...)
	return agent.PromptKey(strings.Join(box, "\n")) == agent.PromptKey(text)
}

// ClearInput empties agy's input box in Vim Normal, Vim Insert, and default
// editor modes: A enters Insert at end-of-line in Vim Normal (or appends A in
// Insert/default mode), and C-u kills the line. No leading Escape (tmux
// send-keys writes ESC+A as Alt-A) and no trailing Escape (in default mode an
// Esc on an empty box arms "press esc again to browse or rewind").
func (Agy) ClearInput(string) []string {
	return []string{"A", "C-u"}
}

var _ agent.Rewinder = Agy{}
