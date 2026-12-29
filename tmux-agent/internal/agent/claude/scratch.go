package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// ScratchFiles are the paths in text that lie in a scratchpad Claude Code
// gave the transcript's session.
func (c Claude) ScratchFiles(text, transcript string) []string {
	pads := scratchpads(transcript)
	return slices.DeleteFunc(c.ScratchPaths(text), func(p string) bool {
		p = filepath.Clean(p)
		return !slices.ContainsFunc(pads, func(pad string) bool { return strings.HasPrefix(p, pad+"/") })
	})
}

// scratchpads are the scratchpads that the transcript's environment rows
// name, one per process that ran the session. Only the row tells: some
// sessions get <base>/s/<number>/scratchpad, with no session id (2.1.335).
func scratchpads(transcript string) []string {
	f, err := os.Open(transcript)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }() // read only
	var pads []string
	_ = spec.EachLine(bufio.NewReaderSize(f, 64<<10), func(line []byte) { // a pad read before an error still counts
		if pad := scratchpadIn(line); pad != "" && !slices.Contains(pads, pad) {
			pads = append(pads, pad)
		}
	})
	return pads
}

// scratchpadIn is the scratchpad that a transcript's line names, "" when
// the line is no environment row.
func scratchpadIn(line []byte) string {
	if !bytes.Contains(line, []byte("scratchpadDirectory")) {
		return ""
	}
	var row struct {
		Type       string `json:"type"`
		Attachment struct {
			Type     string          `json:"type"`
			Snapshot json.RawMessage `json:"snapshot"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &row) != nil || row.Type != "attachment" || row.Attachment.Type != "environment" {
		return ""
	}
	snapshot := []byte(row.Attachment.Snapshot)
	var text string
	if json.Unmarshal(snapshot, &text) == nil { // a JSON text in a string
		snapshot = []byte(text)
	}
	var env struct {
		Dir string `json:"scratchpadDirectory"`
	}
	if json.Unmarshal(snapshot, &env) != nil || !filepath.IsAbs(env.Dir) {
		return ""
	}
	return filepath.Clean(env.Dir)
}

// ScratchPaths are the paths in text below the scratchpad of any session.
func (c Claude) ScratchPaths(text string) []string {
	var out []string
	for _, p := range scratchPath.FindAllString(c.SpellPaths(text), -1) {
		if p, _ := cutPunctuation(p); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// SpellPaths spells out the scratchpad paths in text that a shell's braces
// name at once: models write them so.
func (Claude) SpellPaths(text string) string {
	return scratchPath.ReplaceAllStringFunc(text, func(path string) string {
		p, end := cutPunctuation(path)
		return strings.Join(expandBraces(p), " ") + end
	})
}

// expandBraces are the paths that path names with the commas in its braces;
// path alone when it names none, or more than bracesMax.
func expandBraces(path string) []string {
	out := []string{path}
	for {
		m := braces.FindStringSubmatchIndex(out[0])
		if m == nil {
			return out
		}
		var next []string
		for _, p := range out {
			// Every path of out has the same groups still to expand.
			m := braces.FindStringSubmatchIndex(p)
			for name := range strings.SplitSeq(p[m[2]:m[3]], ",") {
				if len(next) >= bracesMax {
					return []string{path}
				}
				next = append(next, p[:m[0]]+strings.TrimSpace(name)+p[m[1]:])
			}
		}
		out = next
	}
}

// bracesMax is how many paths braces may name: no handoff has as many
// drafts.
const bracesMax = 100

// braces is a group of names, each with no white space in it, with a comma
// between them.
var braces = regexp.MustCompile(`\{([^{},\s]*(?:,[ \t]*[^{},\s]*)+)\}`)

// cutPunctuation cuts the punctuation of the text around it off a path.
func cutPunctuation(path string) (p, end string) {
	p = strings.TrimRight(path, ".,:;")
	return p, path[len(p):]
}

// scratchPath is a path below a session's scratchpad,
// <base>/<project>/<session id>/scratchpad or <base>/s/<number>/scratchpad,
// up to the first character that no path in a block's text has: white
// space, a quote, a bracket. Braces can stand in it, with white space
// between their names.
var scratchPath = regexp.MustCompile(`/[^\s` + "`" + `'"()<>\[\]{}]*?(?:/-[^/\s]*/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|/s/[0-9]+)/scratchpad/(?:[^\s` + "`" + `'"()<>\[\]{}]|\{[^\n` + "`" + `'"()<>\[\]{}]*\})+`)
