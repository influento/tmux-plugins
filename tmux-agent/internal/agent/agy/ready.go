package agy

// StartupReady reports whether agy's TUI has drawn its input box and is ready
// to accept a first prompt. agy does not fire SessionStart until the first
// message is submitted, so `tmux-agent start` waits on this instead.
func (a Agy) StartupReady(screen string) bool {
	_, _, _, _, ok := inputBox(screen)
	return ok
}
