package cli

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
