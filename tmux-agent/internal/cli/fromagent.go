package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/hookjob"
	"github.com/influento/tmux-plugins/internal/tmux"
)

// runHookJob runs a tmux hook command under hookjob.Run, recovering any panic
// during environment or log-path setup so the job still prints nothing, logs
// to the process's state folder, and exits 0.
func runHookJob(version, prog string, command []string, stdin io.Reader, resolveEnv func() func(string) string) (code int) {
	defer func() {
		if r := recover(); r != nil {
			writeLogf(logPathFor(os.Getenv), "tmux hook %s: panic: %v", strings.Join(command, " "), r)
			code = 0
		}
	}()
	getenv := resolveEnv()
	lp := logPathFor(getenv)
	return hookjob.Run(command, lp, func(out io.Writer) int {
		return runMain(version, append([]string{prog}, command...), stdin, out, out, getenv)
	}, func(line string) { writeLogf(lp, "%s", line) })
}

// fromAgentTimeout bounds an agent hook or statusline invocation,
// including reading the tmux server's environment.
const fromAgentTimeout = 4 * time.Second

// runFromAgent handles what an agent sends a command it runs itself: one hook
// event, or its status line's input. It writes nothing to stdout, which
// Claude Code adds to the model's context (a hook) or shows (a status
// line), but what a hook means to tell the agent (Env.Reply); never fails,
// since exit 2 from PreToolUse blocks the tool call; and gives up in time,
// since the agent waits. Setup (serverEnv and newApp) runs inside the
// recover and the deadline so a panic there cannot exit 2 and the server
// environment read shares the budget.
func runFromAgent(cmd string, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) (code int) {
	reply := stdout
	if stdout == os.Stdout {
		if fd, _, errno := syscall.Syscall(syscall.SYS_FCNTL, 1, syscall.F_DUPFD_CLOEXEC, 0); errno == 0 {
			f := os.NewFile(fd, "stdout")
			defer func() { _ = f.Close() }() // the reply is written: nothing to do about an error
			reply = f
		}
		if devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
			_ = syscall.Dup3(int(devnull.Fd()), 1, 0) // nothing can reach the agent through fd 1
			_ = devnull.Close()                       // fd 1 is its copy
		}
	}
	lp := logPathFor(os.Getenv)
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(stderr, "tmux-agent %s: panic: %v\n", cmd, r)
			writeLogf(lp, "%s panic: %v", cmd, r)
			code = 0
		}
	}()
	if len(args) != 1 {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), fromAgentTimeout)
	defer cancel()
	if getenv == nil {
		getenv = serverEnv(ctx, &tmux.Client{}, os.Getenv)
	}
	lp = logPathFor(getenv)
	a := newApp(io.Discard, stderr, getenv)
	a.by, a.stdin = cmd, stdin
	a.hook = cmd == "hook"
	payload, err := io.ReadAll(io.LimitReader(stdin, 64<<20))
	if err != nil {
		return 0
	}
	ag, ok := a.reg.Lookup(args[0])
	if !ok {
		return 0
	}
	apply := a.env.Status
	if cmd == "hook" {
		apply = a.env.Hook
		a.env.Reply = func(b []byte) { _, _ = reply.Write(b) } // the watcher checks that it arrived
	}
	if err := apply(ctx, ag, payload); err != nil {
		fmt.Fprintf(stderr, "tmux-agent %s %s: %v\n", cmd, args[0], err)
		a.logf("%s %s: %v", cmd, args[0], err)
	}
	return 0
}
