package agent

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// asksReasonMax is how many characters the reason of a turn's asks keeps.
const asksReasonMax = 64

// turnMessage is the turn's last message: the turn end's, else, for an
// agent whose turn end carries none (agy's Stop), the last answer in its
// transcript. An answer from before the turn's working flag is an earlier
// turn's, and none.
func (e *Env) turnMessage(ctx context.Context, a Agent, ev spec.Event, l live) string {
	last := lastAnswer(a, ev, l)
	if ev.Answer != "" || last.Text == "" {
		return last.Text
	}
	out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", e.Pane, "#{@attention}\x1f#{@attention_at}\x1f#{"+attention.OptAtMs+"}")
	f := strings.SplitN(out, "\x1f", 3)
	if err != nil || len(f) < 3 || attention.State(f[0]) != attention.Working {
		return ""
	}
	start, ok := flagTime(f[1], f[2])
	// An answer's time can be whole seconds (agy's).
	if !ok || last.At.Before(start.Truncate(time.Second)) {
		return ""
	}
	return last.Text
}

// lastAnswer is the message that ev carries, else the last answer in the
// transcript, which can be an earlier turn's.
func lastAnswer(a Agent, ev spec.Event, l live) Answer {
	if ev.Answer != "" {
		return Answer{Text: ev.Answer}
	}
	if an, ok := a.(Answerer); ok {
		if as := an.Answers(or(ev.Transcript, l.transcript), 1); len(as) > 0 {
			return as[0]
		}
	}
	return Answer{}
}

// asksInProse reports whether l.asks, the asks of the turn that ev ends,
// are the question its message ends on. A held turn's end comes after its
// asks were read, and the hold can have set the working flag after the
// answer: the match with the asks, not the flag's time, tells that the
// answer is the turn's.
func asksInProse(a Agent, ev spec.Event, l live) bool {
	message := lastAnswer(a, ev, l).Text
	return AsksReason(message) == "" && l.asks == QuestionReason(message)
}

// summaryReason is the reason of a turn whose last command showed the user
// an item's summary: workbench then waits for the user's checks and merge.
const summaryReason = "item summary waits for you"

var (
	heading  = regexp.MustCompile(`^ {0,3}#{1,6}(?:\s+(.*?))?\s*#*\s*$`)
	fence    = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	point    = regexp.MustCompile(`^ {0,3}(?:\d{1,9}[.)]|[-*+])\s+(.+)$`)
	needsYou = regexp.MustCompile(`(?i)\bneeds you\b`)
	link     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	summary  = regexp.MustCompile(`(?:^|[\s;&|(])workbench\s+summary(?:\s|$)`)
	// sentenceEnd is where a sentence ends and the next one starts.
	sentenceEnd = regexp.MustCompile(`[.!?:]\s+`)
)

// codeFence is the marker of the code fence that a walk over a message's
// lines is in, "" outside one.
type codeFence string

// toggle reports whether line is a fence marker, and opens or closes the
// fence by it. The other marker inside a fence, or a shorter one, does
// neither.
func (f *codeFence) toggle(line string) bool {
	m := fence.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	switch marker := m[1]; {
	case *f == "":
		*f = codeFence(marker)
	case strings.HasPrefix(marker, string(*f)):
		*f = ""
	}
	return true
}

// AsksReason is the reason a turn's last message hands the user: its last
// markdown heading outside a code fence names "Needs you" and has content
// under it. The asks are the points under it, else its first line. "" for
// a message without the section.
func AsksReason(message string) string {
	var (
		open    codeFence
		section []string // the lines under the last heading
		isAsks  bool
	)
	for line := range strings.SplitSeq(message, "\n") {
		if open.toggle(line) {
			if isAsks {
				section = append(section, line)
			}
			continue
		}
		if open == "" {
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
	open = ""
	for _, line := range section {
		if open.toggle(line) {
			continue
		}
		if first == "" && strings.TrimSpace(line) != "" {
			first = line
		}
		if m := point.FindStringSubmatch(line); m != nil && open == "" {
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

// QuestionReason is the reason a turn's last message hands the user when
// it asks in prose: the last sentence of its last paragraph, when that
// ends with "?". A code fence is a paragraph that asks nothing, and a
// list's last point is a paragraph of its own. "" for none.
func QuestionReason(message string) string {
	var (
		open  codeFence
		last  []string // the last paragraph's lines; none after a fence
		fresh = true   // the next line starts a paragraph
	)
	for line := range strings.SplitSeq(message, "\n") {
		if open.toggle(line) {
			last, fresh = nil, true
			continue
		}
		switch {
		case open != "":
		case strings.TrimSpace(line) == "":
			fresh = true
		default:
			if m := point.FindStringSubmatch(line); m != nil {
				last, line = nil, m[1]
			} else if fresh {
				last = nil
			}
			fresh = false
			last = append(last, line)
		}
	}
	text := plain(strings.Join(last, " "))
	if !strings.HasSuffix(text, "?") {
		return ""
	}
	if ends := sentenceEnd.FindAllStringIndex(text, -1); len(ends) > 0 {
		text = text[ends[len(ends)-1][1]:]
	}
	return cut(text)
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
// on the user to allow it, a last command that showed an item's summary,
// else a question the message ends on; "" for a plain done.
func (e *Env) asksOf(ctx context.Context, a Agent, ev spec.Event, l live) string {
	message := e.turnMessage(ctx, a, ev, l)
	if r := AsksReason(message); r != "" {
		return r
	}
	transcript := or(ev.Transcript, l.transcript)
	if b, ok := a.(spec.BlockedReader); ok {
		if r := b.Blocked(transcript); r != "" {
			return cut(r)
		}
	}
	if c, ok := a.(spec.LastCommander); ok && summary.MatchString(c.LastCommand(transcript)) {
		return summaryReason
	}
	return QuestionReason(message)
}
