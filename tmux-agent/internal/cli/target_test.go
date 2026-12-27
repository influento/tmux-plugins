package cli

import (
	"io"
	"testing"
)

func TestTargetArg(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, own string
		args      []string
		want      string
		wantErr   bool
	}{
		{name: "given", own: "%1", args: []string{"win-a"}, want: "win-a"},
		{name: "own pane", own: "%1", want: "%1"},
		{name: "outside tmux", wantErr: true},
		{name: "empty is not the own pane", own: "%1", args: []string{""}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newApp("test", io.Discard, io.Discard, func(k string) string {
				return map[string]string{"TMUX_PANE": tc.own}[k]
			})
			got, err := a.targetArg(tc.args)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("targetArg(%q) = %q, %v; want %q, error %v", tc.args, got, err, tc.want, tc.wantErr)
			}
		})
	}
}
