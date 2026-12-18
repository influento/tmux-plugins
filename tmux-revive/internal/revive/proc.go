package revive

import "github.com/influento/tmux-plugins/internal/foreground"

// procRoot is where the process table is read; tests may point it at a
// fixture.
var procRoot = "/proc"

// program returns the command line of the program in the foreground of
// the pane whose process is pid, when it is one restore starts again.
func program(pid int, allowed map[string]bool) []string {
	_, argv, err := foreground.Of(procRoot, pid)
	if err != nil || !allowed[foreground.Name(argv)] {
		return nil
	}
	return argv
}
