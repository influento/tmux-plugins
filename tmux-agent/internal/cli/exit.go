package cli

import (
	"errors"
	"fmt"
)

// The exit codes besides 0 and 1 (an error).
const (
	exitUsage     = 2 // arguments that mean nothing
	exitBusy      = 3 // the agent waits on the user
	exitNameInUse = 3 // start: a window has the name already
	exitNoAgent   = 4 // no agent in the target
	exitNoRepo    = 4 // --repo names no repository, or two
	// exitNoTask is task end's exit code for a task that is not open: started
	// before tmux-agent had tasks, or ended already. It closes nothing; the
	// tool closes the windows by name.
	exitNoTask   = 4
	exitNoAnswer = 5 // the turn ended without an answer: cut short, or the agent ended
	exitNoTurn   = 6 // no receipt: the agent took no prompt, or other text than was sent
	exitSignal   = 130
)

var errUsage = errors.New("usage")

// codeError is an error with the exit code it ends the command with.
type codeError struct {
	code int
	msg  string
	// taken tells that the agent took the prompt all the same: late, or
	// joined with other text.
	taken bool
}

func (e *codeError) Error() string { return e.msg }

func exitWith(code int, format string, args ...any) error {
	return &codeError{code: code, msg: fmt.Sprintf(format, args...)}
}

// runCode runs a command that ends with a codeError's code.
func (a *app) runCode(cmd string, fn func() error) int {
	err := fn()
	if err == nil {
		return 0
	}
	if errors.Is(err, errUsage) {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	fmt.Fprintf(a.stderr, "tmux-agent %s: %v\n", cmd, err)
	if ce, ok := errors.AsType[*codeError](err); ok {
		return ce.code
	}
	return 1
}
