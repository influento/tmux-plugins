// Package resume is the popup that lists the sessions of every agent that
// can go on: what it shows for what the user typed, drawn as text for a
// terminal.
package resume

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
)

// Popup is what the popup shows.
type Popup struct {
	// Note is a line for the user in place of the keys: why a key did
	// nothing.
	Note string

	sessions []agent.PastSession // the newest first
	repo     string              // the repository it was opened in
	all      bool                // every repository's, not only repo's
	query    string
	shown    []agent.PastSession // the sessions of the scope that match the query
	scope    int                 // how many the scope has
	cursor   int                 // in shown
	top      int                 // the first line of the list on the screen
}

// New is the popup of sessions, the newest first, opened in repo: on its
// sessions, or on every repository's when it has none.
func New(sessions []agent.PastSession, repo string) *Popup {
	p := &Popup{sessions: sessions, repo: repo}
	p.all = !slices.ContainsFunc(sessions, p.inRepo)
	p.filter()
	return p
}

func (p *Popup) inRepo(s agent.PastSession) bool { return s.Repo == p.repo }

// filter reads the sessions to show anew, the cursor on the first.
func (p *Popup) filter() {
	words := attention.QueryWords(p.query)
	p.shown, p.scope, p.cursor, p.top = nil, 0, 0, 0
	for _, s := range p.sessions {
		if !p.all && !p.inRepo(s) {
			continue
		}
		p.scope++
		text := strings.Join([]string{s.First, s.Last, s.Window, s.Branch, s.Repo}, "\n")
		if attention.MatchesAll(text, words) {
			p.shown = append(p.shown, s)
		}
	}
}

// Session is the session under the cursor; ok is false for none.
func (p *Popup) Session() (s agent.PastSession, ok bool) {
	if p.cursor >= len(p.shown) {
		return agent.PastSession{}, false
	}
	return p.shown[p.cursor], true
}

// Move moves the cursor n sessions down, at most to the list's end.
func (p *Popup) Move(n int) { p.cursor = max(0, min(p.cursor+n, len(p.shown)-1)) }

// SetAll shows every repository's sessions, or only the popup's.
func (p *Popup) SetAll(all bool) {
	p.all = all
	p.filter()
}

// Toggle switches between the two.
func (p *Popup) Toggle() { p.SetAll(!p.all) }

// Type adds text to the search; a character can come in parts.
func (p *Popup) Type(text string) { p.search(p.query + text) }

// Erase takes the search's last character away.
func (p *Popup) Erase() {
	_, n := utf8.DecodeLastRuneInString(p.query)
	p.search(p.query[:len(p.query)-n])
}

// EraseWord takes its last word away.
func (p *Popup) EraseWord() {
	q := strings.TrimRightFunc(p.query, unicode.IsSpace)
	p.search(q[:strings.LastIndexFunc(q, unicode.IsSpace)+1])
}

// Clear empties the search.
func (p *Popup) Clear() { p.search("") }

func (p *Popup) search(query string) {
	p.query = query
	p.filter()
}
