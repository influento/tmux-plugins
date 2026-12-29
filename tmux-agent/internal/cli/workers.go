package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

// spawn starts tmux-agent with args in its own session, with no terminal
// or pipes, so it outlives a hook and holds nothing open that the agent
// waits on. A goroutine waits for it: a hook exits first and leaves it to
// init, but the launcher lives on, and a child it never waited for would
// stay a zombie until its agent ends. The end of ctx does not stop it.
func (a *app) spawn(ctx context.Context, args ...string) {
	cmd := exec.CommandContext(context.WithoutCancel(ctx), a.self, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		a.logf("%s: %v", strings.Join(args, " "), err)
		return
	}
	go func() { _ = cmd.Wait() }() // its exit tells nothing: it logs its own errors
}

// spawnNotify starts the notifier for a flag and returns: it waits a moment
// and re-reads the flag, so a prompt that resolves at once stays quiet.
func (a *app) spawnNotify(pane string, s attention.State) {
	a.spawn(context.Background(), "notify", pane, string(s))
}

// spawnClosing starts `closing` for a pane whose turn ended: the caller
// can run in the window it closes. A hook's closing waits for the hook.
func (a *app) spawnClosing(pane string) {
	if a.hook {
		a.spawn(context.Background(), "closing", pane, strconv.Itoa(os.Getpid()))
		return
	}
	a.spawn(context.Background(), "closing", pane)
}

// spawnFill starts `subagents fill` for subagents that ended: it waits for
// their files, which the hook must not.
func (a *app) spawnFill(ag agent.Agent, sf agent.SessionFiles, ids []string) {
	a.spawn(context.Background(), append([]string{"subagents", "fill", ag.Name(), sf.Session, sf.Transcript}, ids...)...)
}

// spawnLimits starts `limits`: the ask of an agent's limits is slow. It
// waits for the hook to exit: until then it runs below the agent, and the
// agent it asks (agy usage) would count as a run of the turn's, holding
// the turn working.
func (a *app) spawnLimits(ag agent.Agent) {
	a.spawn(context.Background(), "limits", ag.Name(), strconv.Itoa(os.Getpid()))
}

// limits logs how much of an agent's limits is used (scan.Config.KeepLimits),
// once process pid, if any, exited.
func (a *app) limits(args []string) error {
	var pid int
	if len(args) == 2 {
		var err error
		if pid, err = strconv.Atoi(args[1]); err != nil {
			pid = -1
		}
		args = args[:1]
	}
	ag, ok := a.reg.Lookup(strings.Join(args, " "))
	if len(args) != 1 || !ok || pid < 0 {
		return errUsage
	}
	if pid > 0 {
		wait, cancel := context.WithTimeout(context.Background(), limitsHookWait)
		agent.WaitExit(wait, pid)
		cancel()
	}
	if err := a.env.Scan().KeepLimits(context.Background(), ag); err != nil {
		a.logf("limits %s: %v", ag.Name(), err)
		return err
	}
	return nil
}

// limitsHookWait is how long limits waits for the hook that started it.
const limitsHookWait = 30 * time.Second

// spawnScan starts `subagents scan`.
func (a *app) spawnScan(ctx context.Context) { a.spawn(ctx, "subagents", "scan") }

// spawnTokenScan starts `tokens scan`.
func (a *app) spawnTokenScan(ctx context.Context) { a.spawn(ctx, "tokens", "scan") }

// spawnWatch starts `watch` for an agent that runs without a watcher: it
// lives as long as the agent.
func (a *app) spawnWatch(ag agent.Agent, pane string, pid int) {
	a.spawn(context.Background(), "watch", ag.Name(), pane, strconv.Itoa(pid))
}

// watch follows the agent in a pane until the agent exits (Env.Watch).
func (a *app) watch(args []string) int {
	if len(args) != 3 {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	ag, ok := a.reg.Lookup(args[0])
	pid, err := strconv.Atoi(args[2])
	if !ok || err != nil || pid <= 0 || !strings.HasPrefix(args[1], "%") {
		fmt.Fprint(a.stderr, usage)
		return exitUsage
	}
	a.env.Pane = args[1]
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	if err := a.env.Watch(ctx, ag, pid); err != nil && !errors.Is(err, agent.ErrWatched) {
		fmt.Fprintf(a.stderr, "tmux-agent watch: %v\n", err)
		a.logf("watch %s: %v", args[1], err)
		return 1
	}
	return 0
}

// fillWait is how long a fill waits for the files of a subagent that
// ended to say so.
const fillWait = 30 * time.Second

// scanTimeout bounds a pass over every agent's files: the first one reads
// every subagent's history, gigabytes on a machine used for a while.
const scanTimeout = 30 * time.Minute

// subagents fills subagent records from the agents' files. It runs at a
// low priority: it reads much and nothing waits on it.
func (a *app) subagents(args []string) int {
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10) // best effort
	switch {
	case len(args) == 1 && args[0] == "scan":
		ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
		defer cancel()
		code := 0
		for _, ag := range a.reg.Agents() {
			n, err := a.env.Scan().ScanAllSubagents(ctx, ag)
			if err != nil {
				fmt.Fprintf(a.stderr, "tmux-agent subagents scan %s: %v\n", ag.Name(), err)
				code = 1
			}
			a.logf("subagents scan %s: %d filled", ag.Name(), n)
		}
		return code
	case len(args) >= 5 && args[0] == "fill":
		ag, ok := a.reg.Lookup(args[1])
		if !ok {
			fmt.Fprintf(a.stderr, "tmux-agent subagents fill: no agent %q\n", args[1])
			return 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), fillWait+time.Minute)
		defer cancel()
		sf := agent.SessionFiles{Session: args[2], Transcript: args[3]}
		if _, err := a.env.Scan().ScanSubagents(ctx, ag, sf, args[4:], fillWait); err != nil {
			fmt.Fprintf(a.stderr, "tmux-agent subagents fill: %v\n", err)
			a.logf("subagents fill: %v", err)
			return 1
		}
		return 0
	}
	fmt.Fprint(a.stderr, usage)
	return exitUsage
}

// notify is the notifier spawnNotify starts.
func (a *app) notify(ctx context.Context, pane string, s attention.State) error {
	ctx = context.WithoutCancel(ctx) // each step has a time of its own
	time.Sleep(time.Second)
	look, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	title, body, ok, err := a.core.Notification(look, pane, s)
	if err != nil || !ok {
		return err
	}
	// A notification with an action waits until it closes.
	wait, cancelWait := context.WithTimeout(ctx, time.Hour)
	defer cancelWait()
	clicked, err := ui.Notify(wait, title, body)
	if err != nil || !clicked {
		return err
	}
	jump, cancelJump := context.WithTimeout(ctx, 10*time.Second)
	defer cancelJump()
	return a.jump(jump, []string{"--pane", pane})
}
