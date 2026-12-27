package attention

import (
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ProcGlyph marks a row's count of non-agent processes running in its box.
const ProcGlyph = "▣"

// procMark leads the count: terminals draw ▣ wide over the next cell.
const procMark = ProcGlyph + " "

// shownLineTwo splits a row's line two into its stable left side (git
// branch or shortened folder outside git, then other labels joined by
// " · ") and its live right side (warm/cold, jobs count ⧗N, processes
// count ▣N, right-aligned).
func shownLineTwo(r Row, p Panel) (left, right []LabelText) {
	col := p.Col
	var gitLabels, otherLabels []LabelText
	jobCount := len(r.Jobs)
	for _, l := range r.Labels {
		if v := l.Tokens[JobsToken]; v != "" {
			if jobCount == 0 {
				jobCount, _ = strconv.Atoi(v)
			}
			continue
		}
		s := l.Shown()
		if s == "" {
			continue
		}
		switch {
		case l.Tokens["branch"] != "" || l.Source == "git":
			gitLabels = append(gitLabels, LabelText{Text: s, Colour: ansiFg(col.Branch)})
		case strings.HasPrefix(s, handoffMark):
			otherLabels = append(otherLabels, LabelText{Text: s, Colour: ansiFg(col.Move)})
		default:
			otherLabels = append(otherLabels, LabelText{Text: s})
		}
	}
	if len(gitLabels) > 0 {
		left = append(left, gitLabels...)
	} else if r.IsAgent && r.Cwd != "" {
		home, _ := os.UserHomeDir()
		if dir := shortPath(r.Cwd, home); dir != "" {
			left = append(left, LabelText{Text: dir, Colour: ansiFg(col.Branch)})
		}
	}
	if r.HandoffIn != "" {
		left = append(left, LabelText{Text: handoffMark + r.HandoffIn, Colour: ansiFg(col.Move)})
	}
	left = append(left, otherLabels...)

	if r.WarmSince != 0 {
		right = append(right, warmLabel(r, col))
	}
	if jobCount > 0 {
		right = append(right, LabelText{Text: JobsGlyph + strconv.Itoa(jobCount), Colour: ansiFg(col.Jobs)})
	}
	if len(r.Procs) > 0 {
		right = append(right, LabelText{Text: procMark + strconv.Itoa(len(r.Procs)), Colour: ansiFg(col.Jobs)})
	}
	return left, right
}

// How long a session kept warm shows before it asks for the user's
// decision louder: it should stay warm only for a while.
const (
	warmLong     = 4 * 60 * 60
	warmTooLong  = 12 * 60 * 60
	warmMark     = "♨  " // two spaces: terminals draw ♨ wide over the next cell
	warmColdText = "cold"
	warmColdWhy  = " · "
)

// warmLabel tells that the row's idle session is warm, and for how long,
// or that it went cold, and why.
func warmLabel(r Row, col Colours) LabelText {
	switch {
	case r.Cold && r.ColdWhy != "":
		return LabelText{Text: warmColdText + warmColdWhy + r.ColdWhy, Colour: ansiFg(col.Cold)}
	case r.Cold:
		return LabelText{Text: warmColdText, Colour: ansiFg(col.Cold)}
	case r.WarmAge >= warmTooLong:
		return LabelText{Text: warmMark + Humanize(r.WarmAge), Colour: ansiFg(col.Cold)}
	case r.WarmAge >= warmLong:
		return LabelText{Text: warmMark + Humanize(r.WarmAge), Colour: ansiFg(col.Warm)}
	}
	return LabelText{Text: warmMark + Humanize(r.WarmAge)}
}

// maxProcDetails is the maximum number of box process lines shown on an
// open row before a "+N more" summary line.
const maxProcDetails = 3

// attachAgentRow populates line two (stable left, live right), open-row
// detail lines (model + tokens, full name when cut on line one, jobs,
// processes), and ctrl-g give target.
func attachAgentRow(row *PickRow, r Row, p Panel) {
	row.Labels, row.Right = shownLineTwo(r, p)
	if len(r.Procs) > 0 && r.Box != "" {
		row.Give = r.Box
	}
	room := max(p.Width-row.endGap-row.indent, 1)
	var details []string
	if line := modelDetailLine(r, room, p.Col); line != "" {
		details = append(details, line)
	}
	if row.cutName != "" {
		colour := func(s string) string { return row.cutNameStyle + s + "\x1b[0m" }
		details = append(details, wrapped(row.cutName, room, row.indent, p.Words, colour))
	}
	for _, j := range r.Jobs {
		details = append(details, jobDetailLine(j, room, p.Col))
	}
	if len(r.Procs) > 0 {
		details = append(details, procDetailLines(r.Procs, room, p.Col)...)
	}
	row.Details = details
}

// modelDetailLine formats the open row's model and tokens line:
// "<model> · <tokens> in context", or whichever part is present.
func modelDetailLine(r Row, room int, col Colours) string {
	tok := tokenCount(r.ContextTokens)
	dim := ansiFg(col.Dim)
	var parts []LabelText
	if r.Model != "" {
		parts = append(parts, LabelText{Text: r.Model, Colour: ansiFg(col.OfEffort(r.Effort))})
	}
	if tok != "" {
		parts = append(parts, LabelText{Text: tok + " in context", Colour: dim})
	}
	if len(parts) == 0 {
		return ""
	}
	text, colours := joinLabels(parts, labelSep, dim)
	return coloured(truncEllipsis(text, room), colours)
}

// jobDetailLine formats one active background job for an open row:
// "⧗ <summary> <age>".
func jobDetailLine(j PaneJob, room int, col Colours) string {
	prefix := ansiFg(col.Jobs) + JobsGlyph + "\x1b[0m "
	dim := ansiFg(col.Dim)
	bodyRoom := max(room-2, 1)
	summary := j.Summary
	if j.Age == "" {
		return prefix + truncEllipsis(summary, bodyRoom)
	}
	ageLen := utf8.RuneCountInString(j.Age)
	sumRoom := bodyRoom - ageLen - 1
	if sumRoom < 6 {
		sumRoom = max(bodyRoom/2, 1)
	}
	return prefix + truncEllipsis(summary, sumRoom) + " " + dim + j.Age + "\x1b[0m"
}

// procDetailLines formats a box's non-agent processes for an open row:
// "▣ <command> <age> <folder>", capped at maxProcDetails with "+N more".
func procDetailLines(procs []BoxProc, room int, col Colours) []string {
	dim := ansiFg(col.Dim)
	prefix := ansiFg(col.Jobs) + ProcGlyph + "\x1b[0m "
	bodyRoom := max(room-2, 1)
	home, _ := os.UserHomeDir()
	limit := min(len(procs), maxProcDetails)
	lines := make([]string, 0, limit+1)
	for _, pr := range procs[:limit] {
		var meta []string
		if pr.Age != "" {
			meta = append(meta, pr.Age)
		}
		if dir := shortPath(pr.Cwd, home); dir != "" {
			meta = append(meta, dir)
		}
		suffix := strings.Join(meta, " ")
		cmd := pr.Command
		if suffix == "" {
			lines = append(lines, prefix+truncEllipsis(cmd, bodyRoom))
			continue
		}
		sufLen := utf8.RuneCountInString(suffix)
		cmdRoom := bodyRoom - sufLen - 1
		if cmdRoom < 6 {
			// Very narrow panel: keep command readable, cut suffix.
			cmdRoom = max(bodyRoom/2, 1)
			suffix = truncEllipsis(suffix, max(bodyRoom-cmdRoom-1, 0))
		}
		cmd = truncEllipsis(cmd, cmdRoom)
		line := prefix + cmd
		if suffix != "" {
			line += " " + dim + suffix + "\x1b[0m"
		}
		lines = append(lines, line)
	}
	if extra := len(procs) - maxProcDetails; extra > 0 {
		lines = append(lines, "  "+dim+"+"+strconv.Itoa(extra)+" more\x1b[0m")
	}
	return lines
}
