package agy

import (
	"regexp"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/internal/adapter"
)

var (
	optOneRe = regexp.MustCompile(`^\s*(?:>\s*)?1\.\s+`)
	optTwoRe = regexp.MustCompile(`^\s*(?:>\s*)?2\.\s+`)
)

// ApprovalPrompt detects agy's interactive permission/approval prompt on
// screen (capture-pane -e), such as a guarded file edit or command approval:
//
//	Pending edit
//	────────...
//	Reason: Guarded by workshop: confirm edit to ...
//	...
//	Accept this file edit?
//	> 1. Yes, accept this change
//	  2. No, reject this change
//
//	↑/↓ Navigate · f full diff
//	esc to cancel
//
// Returns a short reason and true when waiting on the user.
func (a Agy) ApprovalPrompt(screen string) (string, bool) {
	if screen == "" {
		return "", false
	}
	// If the normal input box is visible (e.g. slash autocomplete with
	// "↑/↓ Navigate" and "esc to cancel"), this is not an approval prompt.
	b := inputBox(screen)
	if b.ok {
		return "", false
	}
	lines := b.plain

	// Look near the bottom for the selector footer: "esc to cancel" and
	// "↑/↓ Navigate" above it.
	escIdx := -1
	seen := 0
	for i := len(lines) - 1; i >= 0 && seen < 6; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		seen++
		if strings.Contains(lines[i], "esc to cancel") {
			escIdx = i
			break
		}
	}
	if escIdx < 0 {
		return "", false
	}

	navIdx := -1
	for i := escIdx - 1; i >= max(0, escIdx-4); i-- {
		if strings.Contains(lines[i], "↑/↓ Navigate") {
			navIdx = i
			break
		}
	}
	if navIdx < 0 {
		return "", false
	}

	// Above the footer, require numbered options "1. ..." and "2. ...".
	oneIdx, twoIdx := -1, -1
	for i := navIdx - 1; i >= max(0, navIdx-10); i-- {
		if twoIdx < 0 && optTwoRe.MatchString(lines[i]) {
			twoIdx = i
		}
		if optOneRe.MatchString(lines[i]) {
			oneIdx = i
			break
		}
	}
	if oneIdx < 0 || twoIdx <= oneIdx {
		return "", false
	}

	// Prefer an explicit "Reason: ..." line (e.g. from a PreToolUse force_ask hook).
	for i := oneIdx - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if rest, ok := strings.CutPrefix(t, "Reason:"); ok {
			if r := strings.TrimSpace(rest); r != "" {
				return adapter.TruncRunes(r, 64), true
			}
		}
	}

	// Otherwise use the prompt question right above option 1.
	for i := oneIdx - 1; i >= max(0, oneIdx-3); i-- {
		if t := strings.TrimSpace(lines[i]); t != "" && !adapter.IsRule(t) {
			return adapter.TruncRunes(t, 64), true
		}
	}
	return "approval needed", true
}
