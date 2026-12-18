// Package theme reads the colours tmux-agent draws with: the theme's
// palette, which tmux.conf sets by colour name (@color_red). What a colour
// is used for is up to the packages that draw.
package theme

import (
	"context"
	"regexp"
	"strings"
)

// Palette is the theme's colours, each as #rrggbb.
type Palette struct {
	Red, Peach, Yellow, Green, Teal, Blue, Mauve, Pink, Lavender, Rosewater string
	Text, Subtext0, Overlay2, Overlay1, Overlay0, Surface1, Surface0, Base  string
}

// optPrefix starts the global tmux option of each colour.
const optPrefix = "@color_"

// Tmux is what Read asks for the options.
type Tmux interface {
	Output(ctx context.Context, args ...string) (string, error)
}

var hexColour = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// colour is one colour of the palette: its name in tmux.conf, and
// Catppuccin Mocha's value for it.
type colour struct{ name, mocha string }

var colours = []colour{
	{"red", "#f38ba8"},
	{"peach", "#fab387"},
	{"yellow", "#f9e2af"},
	{"green", "#a6e3a1"},
	{"teal", "#94e2d5"},
	{"blue", "#89b4fa"},
	{"mauve", "#cba6f7"},
	{"pink", "#f5c2e7"},
	{"lavender", "#b4befe"},
	{"rosewater", "#f5e0dc"},
	{"text", "#cdd6f4"},
	{"subtext0", "#a6adc8"},
	{"overlay2", "#9399b2"},
	{"overlay1", "#7f849c"},
	{"overlay0", "#6c7086"},
	{"surface1", "#45475a"},
	{"surface0", "#313244"},
	{"base", "#1e1e2e"},
}

func (p *Palette) values() []*string {
	return []*string{
		&p.Red, &p.Peach, &p.Yellow, &p.Green, &p.Teal, &p.Blue, &p.Mauve, &p.Pink,
		&p.Lavender, &p.Rosewater, &p.Text, &p.Subtext0, &p.Overlay2, &p.Overlay1, &p.Overlay0, &p.Surface1, &p.Surface0, &p.Base,
	}
}

// sep separates the colours in Format's output.
const sep = "|"

// Format is the tmux format of the palette's options, which Parse reads:
// a caller that reads other things too puts it in the same call.
var Format = func() string {
	formats := make([]string, len(colours))
	for i, c := range colours {
		formats[i] = "#{" + optPrefix + c.name + "}"
	}
	return strings.Join(formats, sep)
}()

// Parse reads what Format gave. A colour that is unset, not #rrggbb, or
// missing is Catppuccin Mocha's.
func Parse(out string) Palette {
	var p Palette
	set := strings.Split(out, sep)
	for i, v := range p.values() {
		*v = colours[i].mocha
		if len(set) == len(colours) && hexColour.MatchString(set[i]) {
			*v = set[i]
		}
	}
	return p
}

// Read reads the palette. A colour that cannot be read is Catppuccin
// Mocha's.
func Read(ctx context.Context, t Tmux) Palette {
	out, err := t.Output(ctx, "display-message", "-p", Format)
	if err != nil {
		out = ""
	}
	return Parse(out)
}
