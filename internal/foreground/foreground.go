// Package foreground reads from the process table what runs in the
// foreground of a terminal: a shell at its prompt, or a program.
package foreground

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Of returns the leader of the process group in the foreground of the
// terminal that pid controls, and its command line, from the process table
// at root (/proc). leader is 0 when the terminal has no foreground group.
func Of(root string, pid int) (leader int, argv []string, err error) {
	st, err := ReadStat(root, pid)
	if err != nil {
		return 0, nil, err
	}
	if st.TPGID <= 0 {
		return 0, nil, nil
	}
	argv, err = cmdline(root, st.TPGID)
	if err != nil {
		return 0, nil, err
	}
	return st.TPGID, argv, nil
}

// cmdline is a process's arguments, exactly as it was started.
func cmdline(root string, pid int) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return nil, err
	}
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return nil, nil
	}
	return strings.Split(string(b), "\x00"), nil
}

// Name is the program name in argv[0]: no folder, and no "-" that
// marks a login shell.
func Name(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return strings.TrimPrefix(filepath.Base(argv[0]), "-")
}

// shells are the shells a user types into.
var shells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true,
	"ksh": true, "mksh": true, "yash": true, "tcsh": true, "csh": true,
}

// IsShell reports whether an interactive shell is in the foreground of the
// pane whose process is pid. shell is the default-shell, which counts
// whatever its name, also when it is a script. A shell that runs a command
// or another script does not count: nobody types into it.
func IsShell(root string, pid int, shell string) bool {
	leader, argv, err := Of(root, pid)
	if err != nil || leader == 0 || len(argv) == 0 {
		return false
	}
	name := Name(argv)
	if !shells[name] && (shell == "" || name != filepath.Base(shell)) {
		return false
	}
	command, script := runs(argv)
	return !command && (script == "" || script == shell)
}

// runs reads what a shell's arguments have it run: a command (-c, also
// among other flags, as in -lc), or a script. An option it does not know
// to take a value leaves the value as the script: a caller then types
// nothing, where the other mistake would type into a running script.
func runs(argv []string) (command bool, script string) {
	args := argv[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-" || a == "--":
			if i+1 < len(args) {
				return false, args[i+1]
			}
			return false, ""
		case a == "--rcfile", a == "--init-file", a == "--init-command",
			a == "-C" && Name(argv) == "fish": // noclobber elsewhere
			i++
		case strings.HasPrefix(a, "--"):
			if a == "--command" || strings.HasPrefix(a, "--command=") {
				return true, ""
			}
		case strings.HasPrefix(a, "-") && strings.Contains(a, "c"):
			return true, ""
		case strings.HasPrefix(a, "-"), strings.HasPrefix(a, "+"):
			// -o and bash's -O take an option's name.
			if strings.HasSuffix(a, "o") || strings.HasSuffix(a, "O") {
				i++
			}
		default:
			return false, a
		}
	}
	return false, ""
}
