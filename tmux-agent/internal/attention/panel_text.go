package attention

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/influento/tmux-plugins/internal/cells"
	"github.com/influento/tmux-plugins/tmux-agent/internal/draw"
)

// coloured is s, each character in its colour.
func coloured(s string, colours []string) string {
	var b strings.Builder
	last := ""
	for i, c := range []rune(s) {
		var col string
		if i < len(colours) {
			col = colours[i]
		}
		if col != last {
			if last != "" {
				b.WriteString("\x1b[0m")
			}
			last = col
			b.WriteString(last)
		}
		b.WriteRune(c)
	}
	return b.String() + "\x1b[0m"
}

// wrap cuts s into lines of at most first cells, then rest, each broken
// after the last '-' or space it has; one with none is cut at its width.
// A space at a break goes.
func wrap(s string, first, rest int) []string {
	r := []rune(s)
	var out []string
	for w := first; ; w = rest {
		used, fit := 0, 0
		for fit < len(r) {
			rw := cells.RuneWidth(r[fit])
			if used+rw > w {
				break
			}
			used += rw
			fit++
		}
		if fit == len(r) {
			return append(out, string(r))
		}
		if fit == 0 { // a rune wider than w: always advance at least one rune
			fit = 1
			if fit == len(r) {
				return append(out, string(r))
			}
		}
		cut := fit
		if r[fit] != ' ' {
			for i := fit; i > 0; i-- {
				if r[i-1] == '-' || r[i-1] == ' ' {
					cut = i
					break
				}
			}
		}
		out = append(out, strings.TrimRight(string(r[:cut]), " "))
		r = []rune(strings.TrimLeft(string(r[cut:]), " "))
	}
}

// tokenCount is a count of tokens as the open row shows it: 980, 9.5k,
// 142k, 1.2M; "" for none.
func tokenCount(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n < 1000:
		return strconv.FormatInt(n, 10)
	}
	v, unit := float64(n)/1e3, "k"
	if math.Round(v) >= 1000 {
		v, unit = float64(n)/1e6, "M"
	}
	if v < 9.95 { // one decimal, as long as it rounds below 10
		return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0") + unit
	}
	return strconv.FormatFloat(math.Round(v), 'f', 0, 64) + unit
}

// wrapped is name over lines of room cells, each in colour, the lines
// after the first indent columns in. A match of words is underlined on
// each line it falls on.
func wrapped(name string, room, indent int, words []string, colour func(string) string) string {
	lines := wrap(name, room, room)
	runes, marked := []rune(name), Matched(name, words)
	at := 0
	for i, l := range lines {
		for i > 0 && at < len(runes) && runes[at] == ' ' { // the break's spaces, which wrap trims
			at++
		}
		n := utf8.RuneCountInString(l)
		lines[i] = colour(underline(runes[at:at+n], marked[at:at+n]))
		at += n
	}
	return strings.Join(lines, "\n"+strings.Repeat(" ", indent))
}

// padLeft and padRight fill s with spaces to n cells.
func padLeft(s string, n int) string {
	return strings.Repeat(" ", max(n-draw.Width(s), 0)) + s
}

func padRight(s string, n int) string {
	return s + strings.Repeat(" ", max(n-draw.Width(s), 0))
}

// shortPath shortens dir for the open row: replaces home with ~ and keeps the
// last two path components when longer than two levels.
func shortPath(dir, home string) string {
	if dir == "" || dir == "/" {
		return ""
	}
	if home != "" && dir == home {
		return "~"
	}
	if home != "" && strings.HasPrefix(dir, home+"/") {
		dir = "~/" + strings.TrimPrefix(dir, home+"/")
	}
	parts := strings.Split(dir, "/")
	if len(parts) > 3 {
		return "…/" + filepath.Join(parts[len(parts)-2], parts[len(parts)-1])
	}
	return dir
}
