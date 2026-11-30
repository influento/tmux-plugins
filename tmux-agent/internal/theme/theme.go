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
	Red, Peach, Yellow, Green, Teal, Blue, Mauve, Pink, Lavender string
	Text, Subtext0, Overlay2, Overlay1, Overlay0, Surface0, Base string
}

// optPrefix starts the global tmux option of each colour.
const optPrefix = "@color_"

// Tmux is what Read asks for the options.
type Tmux interface {
	Output(ctx context.Context, args ...string) (string, error)
}

var hexColour = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Read reads the palette. A colour that is unset, not #rrggbb, or cannot be
// read is Catppuccin Mocha's.
func Read(ctx context.Context, t Tmux) Palette {
	var p Palette
	colours := []struct {
		name, mocha string
		value       *string
	}{
		{"red", "#f38ba8", &p.Red},
		{"peach", "#fab387", &p.Peach},
		{"yellow", "#f9e2af", &p.Yellow},
		{"green", "#a6e3a1", &p.Green},
		{"teal", "#94e2d5", &p.Teal},
		{"blue", "#89b4fa", &p.Blue},
		{"mauve", "#cba6f7", &p.Mauve},
		{"pink", "#f5c2e7", &p.Pink},
		{"lavender", "#b4befe", &p.Lavender},
		{"text", "#cdd6f4", &p.Text},
		{"subtext0", "#a6adc8", &p.Subtext0},
		{"overlay2", "#9399b2", &p.Overlay2},
		{"overlay1", "#7f849c", &p.Overlay1},
		{"overlay0", "#6c7086", &p.Overlay0},
		{"surface0", "#313244", &p.Surface0},
		{"base", "#1e1e2e", &p.Base},
	}
	const sep = "|"
	formats := make([]string, len(colours))
	for i, c := range colours {
		formats[i] = "#{" + optPrefix + c.name + "}"
	}
	out, err := t.Output(ctx, "display-message", "-p", strings.Join(formats, sep))
	set := strings.Split(out, sep)
	for i, c := range colours {
		*c.value = c.mocha
		if err == nil && len(set) == len(colours) && hexColour.MatchString(set[i]) {
			*c.value = set[i]
		}
	}
	return p
}
