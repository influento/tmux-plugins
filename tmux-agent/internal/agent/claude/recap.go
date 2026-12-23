package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
)

var _ agent.Recapper = Claude{}

// recapTails are how much of a transcript's end Recap reads, the next one
// when the last prompt is not in the one before.
var recapTails = []int64{contextTail, maxTranscript}

// recapLine is the part of a transcript line a recap reads.
type recapLine struct {
	Type       string    `json:"type"`
	Sidechain  bool      `json:"isSidechain"`
	Meta       bool      `json:"isMeta"`
	Summary    bool      `json:"isCompactSummary"`
	RowSource  string    `json:"rowSource"`    // who wrote a user line, when not the user (2.1.347)
	Source     string    `json:"promptSource"` // typed or queued for the user's own
	Timestamp  time.Time `json:"timestamp"`
	Cwd        string    `json:"cwd"`
	Branch     string    `json:"gitBranch"`
	Entrypoint string    `json:"entrypoint"`
	AgentName  string    `json:"agentName"`
	Role       string    `json:"agentSetting"`
	Message    struct {
		ID         string          `json:"id"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

// requestMark starts a line that holds a whole request: the session's
// lines again.
var requestMark = []byte(`{"type":"api-request`)

// toolResultMark is in a line that is no prompt (see userText), and
// toolStopMark in one that is no turn's end: within a text, the quotes of
// either would be escaped.
var (
	toolResultMark = []byte(`"type":"tool_result"`)
	toolStopMark   = []byte(`"stop_reason":"tool_use"`)
)

// Recap reads the folder, the role and the first prompt from the
// transcript's start, and the rest from its end. Claude Code finds a
// session by the folder it started in.
func (Claude) Recap(transcript string) (agent.Recap, error) {
	var r agent.Recap
	f, err := os.Open(transcript)
	if err != nil {
		return r, err
	}
	defer func() { _ = f.Close() }()
	in := bufio.NewReaderSize(io.LimitReader(f, maxTranscript), 64<<10)
	for err == nil && r.First == "" {
		var line []byte
		line, err = in.ReadBytes('\n')
		var l recapLine
		if bytes.HasPrefix(line, requestMark) || json.Unmarshal(line, &l) != nil {
			continue
		}
		if r.Dir == "" && l.Cwd != "" {
			r.Dir, r.OneShot = l.Cwd, l.Entrypoint == headless
		}
		if l.Role != "" {
			r.Role = l.Role
		}
		if text := l.prompt(); text != warmPrompt {
			r.First = text
		}
	}
	if r.First == "" {
		return r, nil // no prompt, or a file that cannot be read on
	}
	for _, n := range recapTails {
		if recapEnd(&r, tailLines(transcript, n)) {
			break
		}
	}
	return r, nil
}

// recapEnd reads from a transcript's last lines, backwards to the last
// prompt, which it reports whether they hold.
func recapEnd(r *agent.Recap, lines [][]byte) bool {
	type answer struct {
		id   string
		text []string
		at   time.Time
	}
	var answers []answer // the ends of turns after the line read, the last first
	found := false
	for _, line := range slices.Backward(lines) {
		user, assistant := bytes.Contains(line, userMark), bytes.Contains(line, assistantMark)
		named := r.Name == "" && bytes.Contains(line, nameMark)
		if bytes.HasPrefix(line, requestMark) || !user && !assistant && !named {
			continue
		}
		// Once a line gave what every line has, the lines of tool calls and
		// their results tell nothing more, and are most of a long turn.
		if r.Branch != "" && !r.OneShot && !named && (bytes.Contains(line, toolResultMark) || bytes.Contains(line, toolStopMark)) {
			continue
		}
		var l recapLine
		if json.Unmarshal(line, &l) != nil || l.Sidechain {
			continue
		}
		if named {
			r.Name = strings.Map(printable, l.AgentName)
		}
		if r.Branch == "" {
			r.Branch = strings.Map(printable, l.Branch)
		}
		if l.Entrypoint != "" && l.Entrypoint != headless {
			r.OneShot = false
		}
		switch {
		case l.Type == "assistant" && l.Message.StopReason != "" && l.Message.StopReason != "tool_use":
			text, _ := userText(l.Message.Content)
			if strings.TrimSpace(text) == "" {
				continue
			}
			if n := len(answers); n > 0 && answers[n-1].id == l.Message.ID { // one line per block
				answers[n-1].text = slices.Insert(answers[n-1].text, 0, text)
				continue
			}
			answers = append(answers, answer{l.Message.ID, []string{text}, l.Timestamp})
		case l.Type == "user":
			text := l.prompt()
			if text == warmPrompt {
				answers = answers[:max(len(answers)-1, 0)] // the ping's own
				continue
			}
			if text == "" {
				continue
			}
			r.Last, r.At, found = text, l.Timestamp, true
		}
		if found {
			break
		}
	}
	if len(answers) > 0 {
		r.Answer = strings.Join(answers[0].text, "\n\n")
		if answers[0].at.After(r.At) {
			r.At = answers[0].at
		}
	}
	return found
}

// pasteTag is a tag Claude Code puts around text that was pasted into a
// prompt; commandName and commandArgs are in the line of a command typed.
var (
	pasteTag    = regexp.MustCompile(`</?pasted_content[^>]*>`)
	commandName = regexp.MustCompile(`<command-name>([^<]*)</command-name>`)
	commandArgs = regexp.MustCompile(`(?s)<command-args>(.*)</command-args>`)
)

// prompt is the text of a line that holds a prompt the user, or another
// agent, typed; "" for any other line. A command counts when it has
// arguments (/goal fix it), as the words of one without (/clear) tell
// nothing.
func (l recapLine) prompt() string {
	if l.Type != "user" || l.Meta || l.Sidechain || l.Summary {
		return ""
	}
	text, ok := userText(l.Message.Content)
	if !ok {
		return ""
	}
	if name := commandName.FindStringSubmatch(text); name != nil {
		if args := commandArgs.FindStringSubmatch(text); args != nil && strings.TrimSpace(args[1]) != "" {
			return name[1] + " " + strings.TrimSpace(args[1])
		}
		return ""
	}
	text = strings.TrimSpace(pasteTag.ReplaceAllString(text, ""))
	typed := l.Source == "typed" || l.Source == "queued"
	if !typed && (l.RowSource != "" || strings.HasPrefix(text, "<") || strings.HasPrefix(text, "[Request interrupted")) {
		return ""
	}
	return text
}
