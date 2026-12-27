package adapter

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// WarmPrompt reads the whole context and writes almost nothing: its answer
// is one word.
const WarmPrompt = "Reply with only: ok"

// RuleChar is the horizontal box-drawing rule character used by agent TUIs.
const RuleChar = '─'

const (
	titleWords = 3
	titleChars = 15
)

var (
	// validRole is an agent type's name as the panel can show it.
	validRole = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
	// openers carry no meaning in three words: "can you fix" says less than
	// "fix the waybar".
	openers = regexp.MustCompile(`(?i)^(?:(?:hey|hi|hello|ok|okay|so|now|please|pls|also|and|can you|could you|would you|will you|let'?s|i want you to|i need you to|i'd like you to)[ ,:]+)+`)
	sgr     = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
)

// effortLevels are reasoning efforts on the panel's 1..5 scale.
var effortLevels = map[string]int{
	"low":    1,
	"medium": 2,
	"high":   3,
	"xhigh":  4,
	"max":    5,
}

// RoleFlag returns the validated agent type named by --agent in args;
// "" for none or an invalid name.
func RoleFlag(args []string) string {
	role := ""
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == "--agent" && i+1 < len(args) {
			role = args[i+1]
		} else if v, ok := strings.CutPrefix(a, "--agent="); ok {
			role = v
		}
	}
	if !validRole.MatchString(role) {
		return ""
	}
	return role
}

// TruncRunes cuts s to at most n runes.
func TruncRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// FirstLine returns the trimmed first line of s.
func FirstLine(s string) string {
	s = strings.TrimSpace(s)
	if line, _, ok := strings.Cut(s, "\n"); ok {
		return strings.TrimSpace(line)
	}
	return s
}

// StripControl drops control characters from s.
func StripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// TitleFrom cuts a prompt to a window name: openers dropped, three words,
// a hard cut at 15 characters, trailing punctuation trimmed.
func TitleFrom(text string) string {
	text = openers.ReplaceAllString(text, "")
	// A heading's hashes go; the space after them must not start the name.
	words := strings.Split(strings.TrimLeft(strings.ReplaceAll(text, "#", ""), " "), " ")
	if len(words) > titleWords {
		words = words[:titleWords]
	}
	t := TruncRunes(strings.Join(words, " "), titleChars)
	return strings.TrimRight(t, " .,;:!?-")
}

// StripSGR removes ANSI SGR escape sequences from s.
func StripSGR(s string) string {
	return sgr.ReplaceAllString(s, "")
}

// IsRule reports whether s is a non-empty line of RuleChar only.
func IsRule(s string) bool {
	return s != "" && strings.Trim(s, string(RuleChar)) == ""
}

// EffortLevel returns the panel scale level (1..5) for effort.
func EffortLevel(effort string) (int, bool) {
	l, ok := effortLevels[effort]
	return l, ok
}

// ModelParts splits a formatted model string (e.g. "opus 5.5 high") into its
// family name and effort level on the panel's 1..5 scale.
func ModelParts(model string) (name string, level int) {
	f := strings.Fields(model)
	if len(f) == 0 {
		return "", 0
	}
	return f[0], effortLevels[f[len(f)-1]]
}
