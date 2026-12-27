package attention

import (
	"path/filepath"
	"strconv"
	"strings"
)

// detachedRows renders the "detached" group after the sessions: one row per
// box whose agent is gone and that still has processes running.
func detachedRows(liveRows []Row, p Panel) []PickRow {
	if len(p.Detached) == 0 {
		return nil
	}
	// Enter on a detached box jumps to its source window when that window is
	// still open.
	winTarget := windowTargets(liveRows)
	dim := ansiFg(p.Col.Dim)
	var body []PickRow
	for _, d := range p.Detached {
		cmds := strings.Join(d.Commands, ", ")
		if cmds == "" {
			cmds = d.Box
		}
		source := d.Window
		if source == "" && d.Cwd != "" && d.Cwd != "/" {
			source = filepath.Base(d.Cwd)
		}
		if source == "" {
			source = d.Box
		}
		if !MatchesAll("detached "+cmds+" "+source+" "+d.Box+" "+d.Cwd, p.Words) {
			continue
		}
		lead := "   " + ansiFg(p.Col.Jobs) + ProcGlyph + "\x1b[0m "
		row := line(lead, leadLen, cmds, "", d.Age, p)
		key := boxKey + d.Box
		target := key
		if wt := winTarget[d.WindowID]; wt != "" {
			target = wt
		}
		row.Session = "detached"
		row.Window = source
		row.Target = target
		row.Key = key
		row.Kill = key
		row.Give = key
		label := source
		if len(d.Procs) > 1 {
			label += " · " + strconv.Itoa(len(d.Procs)) + " procs"
		}
		row.Labels = []LabelText{{Text: label, Colour: dim}}
		row.Details = procDetailLines(d.Procs, max(p.Width-row.indent, 1), p.Col)
		body = append(body, row)
	}
	if len(body) == 0 {
		return nil
	}
	head := PickRow{
		Label: "detached",
		Text:  "\x1b[1m" + ansiFg(p.Col.Session) + "▾ detached\x1b[0m",
	}
	return append([]PickRow{head}, body...)
}
