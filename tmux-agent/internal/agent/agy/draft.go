package agy

import (
	"regexp"
	"strings"
	"unicode"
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
)

// Draft reports whether agy's input box on screen (capture-pane -e) holds
// user-typed text. ok is false when no input box is visible (for example,
// when a modal dialog such as /model or ? shortcuts is open).
//
// agy draws its input box between two full-width horizontal rules ('─' from
// column 0), with the first line starting with '>' at column 0 (drawn in
// bright blue, \x1b[94m>\x1b[39m). Continuation lines of a multi-line draft
// are indented by two spaces.
func (Agy) Draft(screen string) (draft, ok bool) {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	plain := make([]string, len(lines))
	for i, l := range lines {
		plain[i] = strings.TrimRightFunc(sgr.ReplaceAllString(l, ""), unicode.IsSpace)
	}
	up, ok := inputBox(plain)
	if !ok {
		return false, false
	}
	low := up + 1
	for !isRule(plain[low]) {
		low++
	}
	first, _ := strings.CutPrefix(plain[up+1], promptMark)
	if low-up > 2 {
		return true, true
	}
	if strings.TrimSpace(first) == "" {
		return false, true
	}
	raw := lines[up+1]
	rawAfter := raw[strings.Index(raw, promptMark)+len(promptMark):]
	if strings.TrimSpace(sgr.ReplaceAllString(dim.ReplaceAllString(rawAfter, ""), "")) == "" {
		return false, true
	}
	return true, true
}

// inputBox finds agy's input box in the screen's lines without escapes:
// the index of its upper rule. It steps over a compact same-width footer
// banner below the box (such as a running timer or background task).
func inputBox(plain []string) (up int, ok bool) {
	low := len(plain) - 1
	for low >= 0 && !isRule(plain[low]) {
		low--
	}
	for low > 0 {
		up = low - 1
		for up >= 0 && !isRule(plain[up]) {
			up--
		}
		if up < 0 {
			return 0, false
		}
		if low-up >= 2 && strings.HasPrefix(plain[up+1], promptMark) {
			return up, true
		}
		if len(plain[up]) != len(plain[low]) || low-up > bannerMaxLines {
			return 0, false
		}
		low = up
	}
	return 0, false
}

func isRule(s string) bool {
	return s != "" && strings.Trim(s, string(ruleChar)) == ""
}
