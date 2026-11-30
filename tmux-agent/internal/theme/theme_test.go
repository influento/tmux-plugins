package theme_test

import (
	"context"
	"errors"
	"testing"

	"github.com/influento/tmux-plugins/internal/tmux/tmuxtest"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

type failing struct{}

func (failing) Output(context.Context, ...string) (string, error) {
	return "", errors.New("no server")
}

// A colour tmux.conf sets is the palette's; one it does not set, or sets to
// something other than #rrggbb, is Catppuccin Mocha's, as all are when tmux
// does not answer.
func TestRead(t *testing.T) {
	s := tmuxtest.Start(t, tmuxtest.Options{Session: "proj-a"})
	s.MustTmux(t, "set-option", "-g", "@color_red", "#010203")
	s.MustTmux(t, "set-option", "-g", "@color_base", "#0A0B0C")
	s.MustTmux(t, "set-option", "-g", "@color_surface0", "#45475a)+abort(")
	mocha := theme.Read(context.Background(), failing{})
	if mocha.Red != "#f38ba8" || mocha.Base != "#1e1e2e" || mocha.Surface0 != "#313244" {
		t.Errorf("with no tmux: %+v, want Mocha", mocha)
	}
	want := mocha
	want.Red, want.Base = "#010203", "#0A0B0C"
	if got := theme.Read(context.Background(), s.Client); got != want {
		t.Errorf("palette = %+v, want %+v", got, want)
	}
}
