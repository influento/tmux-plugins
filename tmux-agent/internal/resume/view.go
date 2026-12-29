package resume

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/draw"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

// View is how the popup is drawn.
type View struct {
	Width, Height int
	Palette       theme.Palette
	Marks         map[string]attention.AgentMark // by agent
	Now           time.Time                      // in the user's time zone
}

const (
	// headLines and footLines are the lines over and under the list.
	headLines, footLines = 2, 2
	// previewFrom is the least width that has a preview beside the list,
	// which then has listShare percent of the width.
	previewFrom, listShare = 100, 58
	// indent is where the text of a row and of the preview starts, after
	// the pointer and the agent's mark.
	indent = 6
	// ageCells and shareCells are the widths of a row's last column.
	ageCells, shareCells = 4, 4
)

// Page is how many sessions the list has room for.
func (v View) Page() int { return max(1, (v.Height-headLines-footLines)/2) }

// What a click picks, beside a row's number.
const (
	clickRepo = "repo"
	clickAll  = "all"
)

// Render is the popup's lines as the terminal's escapes, v.Height of them.
func (p *Popup) Render(v View) []string {
	lines := p.lines(v)
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.ANSI(v.Palette.Base)
	}
	return out
}

// Click acts on a click at column x and line y, from 0: it moves the
// cursor to a row, or picks the scope.
func (p *Popup) Click(v View, x, y int) {
	if x < 0 || y < 0 {
		return
	}
	lines := p.lines(v)
	if y >= len(lines) {
		return
	}
	for _, seg := range lines[y] {
		if x -= draw.Width(seg.Text); x >= 0 {
			continue
		}
		switch seg.Click {
		case "":
		case clickRepo, clickAll:
			p.SetAll(seg.Click == clickAll)
		default:
			p.cursor, _ = strconv.Atoi(seg.Click) // list wrote it
		}
		return
	}
}

func (p *Popup) lines(v View) []draw.Line {
	rows := max(1, v.Height-headLines-footLines)
	listWidth := v.Width
	var preview []draw.Line
	if v.Width >= previewFrom {
		listWidth = v.Width * listShare / 100
		preview = p.preview(v, v.Width-listWidth-1, rows)
	}
	list := p.list(v, listWidth, rows)
	rule := draw.Text(strings.Repeat("─", v.Width), v.Palette.Surface1)
	out := []draw.Line{p.head(v).Fit(v.Width), {rule}}
	for i := range rows {
		var l draw.Line
		if i < len(list) {
			l = list[i]
		}
		l = l.Fit(listWidth)
		if preview != nil {
			l = append(l, draw.Text("│", v.Palette.Surface1))
			if i < len(preview) {
				l = append(l, preview[i]...)
			}
		}
		out = append(out, l.Fit(v.Width))
	}
	return append(out, draw.Line{rule}, p.foot(v).Fit(v.Width))
}

// head is the search, how many sessions there are, and the scope.
func (p *Popup) head(v View) draw.Line {
	pal := v.Palette
	left := draw.Line{draw.Bold("  / ", pal.Mauve), draw.Text(oneLine(p.query), pal.Text)}
	if strings.HasSuffix(p.query, " ") {
		left = append(left, draw.Spaces(1))
	}
	left = append(left, draw.Seg{Text: " ", Bg: pal.Rosewater})
	count := fmt.Sprintf("%d of %d", len(p.shown), p.scope)
	if p.query == "" {
		left = append(left, draw.Text("search", pal.Overlay0))
		count = fmt.Sprintf("%d sessions · 7 days", p.scope)
		if p.scope == 1 {
			count = "1 session · 7 days"
		}
	}
	chip := func(name, click string, on bool) draw.Seg {
		seg := draw.Text(name, pal.Overlay1)
		if on {
			seg = draw.Bold("["+name+"]", pal.Text)
		}
		seg.Click = click
		return seg
	}
	right := draw.Line{draw.Text(count+"   ", pal.Overlay1), chip("this repo", clickRepo, !p.all), draw.Spaces(1), chip("all repos", clickAll, p.all), draw.Text("  tab ⇄ ", pal.Overlay1)}
	room := v.Width - right.Width()
	return append(left.Fit(max(0, room)), right...)
}

// foot is the keys, or the note.
func (p *Popup) foot(v View) draw.Line {
	pal := v.Palette
	if p.Note != "" {
		return draw.Line{draw.Text("  "+oneLine(p.Note), pal.Yellow)}
	}
	var l draw.Line
	for _, k := range [][2]string{{"enter", "new window"}, {"ctrl-o", "this pane"}, {"tab", "this repo / all repos"}, {"esc", "close"}} {
		l = append(l, draw.Spaces(2), draw.Bold(k[0], pal.Lavender), draw.Text(" "+k[1]+" ", pal.Overlay1))
	}
	return l
}

// list is the part of the list that the screen has room for, the cursor's
// row in it, with the line of its day when it is the day's first.
func (p *Popup) list(v View, width, rows int) []draw.Line {
	if len(p.shown) == 0 {
		why := "no session in the last 7 days"
		if p.query != "" {
			why = "no session matches"
		}
		return []draw.Line{nil, {draw.Spaces(2), draw.Text(why, v.Palette.Overlay1)}}
	}
	words := attention.QueryWords(p.query)
	var all []draw.Line
	from, to := 0, 0 // the cursor's lines
	day := ""
	for i, x := range p.shown {
		start := len(all)
		if d := dayName(x.At, v.Now); d != day {
			day = d
			all = append(all, append(draw.Line{draw.Spaces(2)}, ruleLine(d, width-4, v.Palette)...))
		}
		all = append(all, p.row(v, x, i, width, words)...)
		if i == p.cursor {
			from, to = start, len(all)
		}
	}
	p.top = max(0, min(p.top, from, len(all)-rows))
	p.top = max(p.top, to-rows)
	return all[p.top:min(len(all), p.top+rows)]
}

// row is the two lines of session x, the i-th shown.
func (p *Popup) row(v View, x spec.PastSession, i, width int, words []string) []draw.Line {
	pal, col := v.Palette, attention.ColoursOf(v.Palette)
	mark := v.Marks[x.Agent]
	place := draw.Line{draw.Text("⎇ ", pal.Overlay1)}
	if p.all {
		place = marked(x.Repo, col.Repo, pal.Red, words)
	} else if x.Branch == "" {
		place = nil
	} else {
		place = append(place, marked(x.Branch, col.Branch, pal.Red, words)...)
	}
	inner := width - indent - 2 // two blank cells end a row
	prompt := marked(draw.Cut(oneLine(x.First), inner-ageCells-1), pal.Text, pal.Red, words)
	one := append(draw.Line{draw.Spaces(2), draw.Text(mark.Glyph, mark.Colour)}.Fit(indent-1), prompt.Fit(inner-ageCells)...)
	one = append(one, draw.Line{draw.Text(attention.Humanize(age(x, v.Now)), pal.Overlay1)}.Right(ageCells)...)

	var right draw.Line
	if x.ModelName != "" {
		right = append(right, draw.Text(x.ModelName, col.OfEffort(x.Effort)))
	}
	share, shareFg := "", ""
	if x.Context > 0 {
		share, shareFg = strconv.Itoa(x.Context)+"%", col.OfShare(x.Context)
	}
	right = append(right, draw.Spaces(1))
	right = append(right, draw.Line{draw.Text(share, shareFg)}.Right(shareCells)...)
	// A long window name leaves the place some room, cut as it must be.
	room := inner - right.Width() - 1
	var left draw.Line
	if x.Window != "" {
		name := draw.Cut(x.Window, max(room-place.Width()-2, room/2))
		left = append(marked(name, pal.Overlay1, pal.Red, words), draw.Spaces(2))
	}
	left = append(left, place...).Cut(room)
	two := append(draw.Line{draw.Spaces(indent - 1)}, left.Fit(room)...)
	two = append(two, append(draw.Line{draw.Spaces(1)}, right...)...)

	out := make([]draw.Line, 2)
	for j, l := range []draw.Line{one, two} {
		pointer := draw.Spaces(1)
		if i == p.cursor {
			pointer = draw.Text("▌", pal.Rosewater)
		}
		l = append(draw.Line{pointer}, l...).Fit(width - 1)
		for k := range l {
			l[k].Click = strconv.Itoa(i)
			if i == p.cursor {
				l[k].Bg = pal.Surface0
			}
		}
		out[j] = l
	}
	return out
}

// preview is the session under the cursor in w cells and at most rows
// lines: what it was, its first and last prompt, and its last answer.
func (p *Popup) preview(v View, w, rows int) []draw.Line {
	x, ok := p.Session()
	if !ok {
		return []draw.Line{}
	}
	pal, col := v.Palette, attention.ColoursOf(v.Palette)
	words := attention.QueryWords(p.query)
	const margin = 4
	inner := w - margin - 1
	pad := draw.Spaces(margin)
	mark := v.Marks[x.Agent]
	name := x.Window
	if name == "" {
		name = x.Agent
	}
	ago := attention.Humanize(age(x, v.Now)) + " ago"
	title := append(draw.Line{draw.Spaces(2), draw.Text(mark.Glyph, mark.Colour), draw.Spaces(1), draw.Bold(draw.Cut(name, inner-len(ago)-1), pal.Text)}.Fit(w-1-len(ago)), draw.Text(ago, pal.Overlay1))
	place := append(draw.Line{pad}, marked(x.Repo, col.Repo, pal.Red, words)...)
	if x.Branch != "" {
		place = append(append(place, draw.Text("  ⎇ ", pal.Overlay1)), marked(x.Branch, col.Branch, pal.Red, words)...)
	}
	model := draw.Line{pad, draw.Text(x.Model, col.OfEffort(x.Effort))}
	if x.Context > 0 {
		model = append(model, draw.Text(" · ", pal.Overlay1), draw.Text(strconv.Itoa(x.Context)+"% context", col.OfShare(x.Context)))
	}
	out := []draw.Line{nil, title, place, model}
	// The prompts leave the answer at least half of the lines.
	part := func(name, text, fg string, most int) {
		out = append(out, nil, append(draw.Line{draw.Spaces(2)}, ruleLine(name, w-3, pal)...))
		for _, l := range paragraph(text, inner, max(1, most)) {
			out = append(out, append(draw.Line{pad}, marked(l, fg, pal.Red, words)...))
		}
	}
	most := (rows-len(out))/4 - 2
	part("first prompt", x.First, pal.Text, most)
	if x.Last != x.First {
		part("last prompt", x.Last, pal.Text, most)
	}
	if x.Answer != "" {
		part("last answer", x.Answer, pal.Subtext0, rows-len(out)-2)
	}
	return out[:min(len(out), rows)]
}

// paragraph is text in lines of at most w cells, its own line breaks
// kept, at most most of them, the last with an ellipsis when it was cut.
func paragraph(text string, w, most int) []string {
	var out []string
	blank := true // no blank line starts it, and no two follow
	for l := range strings.SplitSeq(text, "\n") {
		l = oneLine(l)
		if l == "" && blank {
			continue
		}
		blank = l == ""
		out = append(out, draw.Wrap(l, w)...)
		if len(out) > most {
			out = out[:most]
			out[most-1] = draw.Cut(out[most-1], w-2) + " …"
			return out
		}
	}
	return out
}

// marked is text in the colour fg, what a word matches bold in hit.
func marked(text, fg, hit string, words []string) draw.Line {
	on := attention.Matched(text, words)
	var l draw.Line
	for i, r := range []rune(text) {
		seg := draw.Text(string(r), fg)
		if on[i] {
			seg = draw.Bold(string(r), hit)
		}
		if n := len(l); i > 0 && on[i] == on[i-1] {
			l[n-1].Text += seg.Text
			continue
		}
		l = append(l, seg)
	}
	return l
}

// ruleLine is a heading, as the panel's rules are: a name on a line.
func ruleLine(name string, w int, pal theme.Palette) draw.Line {
	return draw.Line{draw.Text("─ ", pal.Overlay0), draw.Text(name, pal.Lavender), draw.Text(" "+strings.Repeat("─", max(0, w-len(name)-3)), pal.Surface1)}
}

// age is the seconds since the session's last prompt or answer.
func age(x spec.PastSession, now time.Time) int64 { return max(0, int64(now.Sub(x.At).Seconds())) }

// dayName names the day of at for a user at now: today, yesterday, a
// weekday, and the same weekday as today's a week ago with last before it.
func dayName(at, now time.Time) string {
	at = at.In(now.Location())
	days := 0
	for d := now; (d.Year() != at.Year() || d.YearDay() != at.YearDay()) && days < 7; d = d.AddDate(0, 0, -1) {
		days++
	}
	weekday := strings.ToLower(at.Weekday().String())
	switch days {
	case 0:
		return "today"
	case 1:
		return "yesterday"
	case 7:
		return "last " + weekday
	}
	return weekday
}

// oneLine is text on one line, without what moves the terminal's cursor
// or changes a character's width: controls, joiners, variation selectors.
func oneLine(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Variation_Selector, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, ""))
	return strings.Join(strings.Fields(text), " ")
}
