package agent

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// asksReasonMax is how many characters the reason of a turn's asks keeps.
const asksReasonMax = 64

// transcriptAsks is what the turn's last answer in the agent's transcript
// asks, for an agent whose turn end carries no message (agy's Stop): an
// answer from before the turn's working flag is an earlier turn's.
func (e *Env) transcriptAsks(ctx context.Context, a Agent, ev Event, l live) string {
	an, ok := a.(Answerer)
	if !ok || ev.Answer != "" {
		return ""
	}
	as := an.Answers(or(ev.Transcript, l.transcript), 1)
	if len(as) == 0 {
		return ""
	}
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", e.Pane, "#{@attention}\x1f#{@attention_at}\x1f#{"+attention.OptAtMs+"}")
	f := strings.SplitN(out, "\x1f", 3)
	if err != nil || len(f) < 3 || attention.State(f[0]) != attention.Working {
		return ""
	}
	start, ok := flagTime(f[1], f[2])
	// An answer's time can be whole seconds (agy's).
	if !ok || as[0].At.Before(start.Truncate(time.Second)) {
		return ""
	}
	return AsksReason(as[0].Text)
}

// summaryReason is the reason of a turn whose last command showed the user
// an item's summary: workbench then waits for the user's checks and merge.
const summaryReason = "item summary waits for you"

var (
	heading  = regexp.MustCompile(`^ {0,3}#{1,6}(?:\s+(.*?))?\s*#*\s*$`)
	fence    = regexp.MustCompile("^ {0,3}(```|~~~)")
	point    = regexp.MustCompile(`^ {0,3}(?:\d{1,9}[.)]|[-*+])\s+(.+)$`)
	needsYou = regexp.MustCompile(`(?i)\bneeds you\b`)
	link     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	summary  = regexp.MustCompile(`(?:^|[\s;&|(])workbench\s+summary(?:\s|$)`)
)

// AsksReason is the reason a turn's last message hands the user: its last
// markdown heading outside a code fence names "Needs you" and has content
// under it. The asks are the points under it, else its first line. "" for
// a message without the section.
func AsksReason(message string) string {
	var (
		inFence string
		section []string // the lines under the last heading
		isAsks  bool
	)
	for line := range strings.SplitSeq(message, "\n") {
		if m := fence.FindStringSubmatch(line); m != nil {
			switch inFence {
			case "":
				inFence = m[1]
			case m[1]:
				inFence = ""
			}
			if isAsks {
				section = append(section, line)
			}
			continue
		}
		if inFence == "" {
			if m := heading.FindStringSubmatch(line); m != nil {
				isAsks, section = needsYou.MatchString(m[1]), nil
				continue
			}
		}
		if isAsks {
			section = append(section, line)
		}
	}
	if !isAsks {
		return ""
	}
	var points []string
	first := ""
	inFence = ""
	for _, line := range section {
		if m := fence.FindStringSubmatch(line); m != nil {
			if inFence == "" {
				inFence = m[1]
			} else if inFence == m[1] {
				inFence = ""
			}
			continue
		}
		if first == "" && strings.TrimSpace(line) != "" {
			first = line
		}
		if m := point.FindStringSubmatch(line); m != nil && inFence == "" {
			points = append(points, m[1])
		}
	}
	switch {
	case len(points) == 1:
		return cut("1 ask: " + plain(points[0]))
	case len(points) > 1:
		return cut(strconv.Itoa(len(points)) + " asks: " + plain(points[0]))
	case first != "":
		return cut(plain(first))
	}
	return ""
}

// plain is a line of markdown without its marks.
func plain(s string) string {
	s = link.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("**", "", "__", "", "`", "", "*", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

func cut(s string) string {
	if utf8.RuneCountInString(s) <= asksReasonMax {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:asksReasonMax-1])) + "…"
}

// asksOf is the reason a turn's end flags the pane needs-you with: the
// Needs you section of its last message, a tool call blocked and waiting
// on the user to allow it, else a last command that showed an item's
// summary; "" for a plain done.
func (e *Env) asksOf(ctx context.Context, a Agent, ev Event, l live) string {
	if r := AsksReason(ev.Answer); r != "" {
		return r
	}
	if r := e.transcriptAsks(ctx, a, ev, l); r != "" {
		return r
	}
	transcript := or(ev.Transcript, l.transcript)
	if b, ok := a.(BlockedReader); ok {
		if r := b.Blocked(transcript); r != "" {
			return cut(r)
		}
	}
	if c, ok := a.(LastCommander); ok && summary.MatchString(c.LastCommand(transcript)) {
		return summaryReason
	}
	return ""
}
