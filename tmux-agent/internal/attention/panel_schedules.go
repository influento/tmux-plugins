package attention

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
)

// ScheduleGlyph marks a schedule's row.
const ScheduleGlyph = "◷"

// maxScheduleLines is how much of a schedule's prompt its open row shows.
const maxScheduleLines = 6

// scheduleRows renders the "scheduled" group after the sessions: one row
// per schedule, its agent on line one (a new one with its folder), its
// time, how it repeats, what holds it and the time left on line two, and where it starts, who set it and its
// prompt when open. Enter goes to its agent's window; ctrl-x removes the
// schedule.
func scheduleRows(liveRows []Row, p Panel) []PickRow {
	if len(p.Schedules) == 0 {
		return nil
	}
	winTarget := windowTargets(liveRows)
	home, _ := os.UserHomeDir() // a path stays whole without it
	dim := ansiFg(p.Col.Dim)
	var body []PickRow
	for _, s := range p.Schedules {
		if !MatchesAll("scheduled "+s.Window+" "+s.Text, p.Words) {
			continue
		}
		glyph, when := ansiFg(p.Col.Jobs)+ScheduleGlyph, LabelText{Text: s.At, Colour: dim}
		if s.Failed != "" {
			glyph, when.Colour = ansiFg(p.Col.Failed)+FailedGlyph, ansiFg(p.Col.Failed)
		}
		mark, ok := p.Marks[s.Agent]
		if !ok {
			mark = AgentMark{Glyph: defaultGlyph, Colour: p.Col.Agent}
		}
		lead := " " + glyph + "\x1b[0m " + ansiFg(mark.Colour) + mark.Glyph + "\x1b[0m "
		right := ""
		if s.Dir != "" {
			right = "new in " + filepath.Base(s.Dir)
		}
		row := line(lead, leadLen, s.Window, "", right, p)
		row.Session, row.Window = "scheduled", s.Window
		row.Key = ScheduleKey + s.ID
		row.Kill = row.Key
		row.Target = cmp.Or(winTarget[s.WindowID], row.Key)
		row.Labels = []LabelText{when}
		if s.Repeats != "" {
			row.Labels = append(row.Labels, LabelText{Text: s.Repeats})
		}
		if left := TimeLeft(s.Due - p.Now); left != "" && s.Failed == "" {
			row.Right = []LabelText{{Text: "in " + left}}
		}
		switch {
		case s.Failed != "":
			row.Labels = append(row.Labels, LabelText{Text: "failed", Colour: when.Colour})
		case s.State != "":
			row.Labels = append(row.Labels, LabelText{Text: s.State})
		}
		if s.WindowID == "" && s.Dir == "" && s.Failed == "" {
			row.Labels = append(row.Labels, LabelText{Text: "closed"})
		}
		room := max(p.Width-row.indent, 1)
		inDim := func(t string) string { return dim + t + "\x1b[0m" }
		plain := func(t string) string { return t }
		if s.Failed != "" {
			row.Details = append(row.Details, wrapped(s.Failed, room, row.indent, nil, func(t string) string { return when.Colour + t + "\x1b[0m" }))
		}
		if s.Dir != "" {
			row.Details = append(row.Details, wrapped("starts in "+shortPath(s.Dir, home), room, row.indent, nil, inDim))
		}
		row.Details = append(row.Details, wrapped("set by "+s.By, room, row.indent, nil, inDim))
		row.Details = append(row.Details, promptLines(s.Text, room, row.indent, plain)...)
		body = append(body, row)
	}
	if len(body) == 0 {
		return nil
	}
	head := PickRow{
		Label: "scheduled",
		Text:  "\x1b[1m" + ansiFg(p.Col.Session) + "▾ scheduled\x1b[0m",
	}
	return append([]PickRow{head}, body...)
}

// promptLines are the first maxScheduleLines lines of text, wrapped to
// room, with … for the rest.
func promptLines(text string, room, indent int, colour func(string) string) []string {
	var out []string
	for l := range strings.Lines(text) {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		out = append(out, strings.Split(wrapped(l, room, indent, nil, colour), "\n"+strings.Repeat(" ", indent))...)
	}
	if len(out) > maxScheduleLines {
		out = append(out[:maxScheduleLines-1], "…")
	}
	return out
}
