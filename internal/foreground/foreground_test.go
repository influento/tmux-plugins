package foreground

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsShell(t *testing.T) {
	t.Parallel()
	const zsh = "/usr/bin/zsh"
	for _, c := range []struct {
		name  string
		argv  []string
		shell string // the default-shell
		want  bool
	}{
		{"a login shell", []string{"-zsh"}, zsh, true},
		{"flags alone", []string{"bash", "--noprofile", "-il"}, zsh, true},
		{"an option by name", []string{"zsh", "-o", "vi", "+o", "beep"}, zsh, true},
		{"a startup file", []string{"bash", "--rcfile", "/tmp/rc", "-i"}, zsh, true},
		{"fish's startup command", []string{"fish", "-C", "echo hi"}, zsh, true},
		{"a default-shell of another name", []string{"/opt/nu", "-l"}, "/opt/nu", true},
		{"a default-shell that is a script", []string{"/bin/bash", "/opt/slowsh"}, "/opt/slowsh", true},

		{"a script", []string{"bash", "./deploy.sh"}, zsh, false},
		{"a script after flags", []string{"bash", "-eu", "./deploy.sh", "-i"}, zsh, false},
		{"a script after an option by name", []string{"bash", "-euo", "pipefail", "./deploy.sh"}, zsh, false},
		{"a script after --", []string{"bash", "--", "./deploy.sh"}, zsh, false},
		{"-c", []string{"sh", "-c", "make"}, zsh, false},
		{"-c after a login flag", []string{"zsh", "-lc", "make"}, zsh, false},
		{"-c after an interactive flag", []string{"bash", "-ic", "make"}, zsh, false},
		{"-c before another flag", []string{"bash", "-ce", "make"}, zsh, false},
		{"fish's long -c", []string{"fish", "--command=make"}, zsh, false},
		{"another program", []string{"nvim"}, zsh, false},
		{"no name, no default-shell", []string{"", "x"}, "", false},
		{"no name, no default-shell, a flag", []string{"", "-x"}, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := filepath.Join(root, "10")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, text := range map[string]string{
				"stat":    "10 (sh) S 1 10 10 34816 10 4194304",
				"cmdline": strings.Join(c.argv, "\x00") + "\x00",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := IsShell(root, 10, c.shell); got != c.want {
				t.Errorf("IsShell of %q = %v, want %v", c.argv, got, c.want)
			}
		})
	}
}
