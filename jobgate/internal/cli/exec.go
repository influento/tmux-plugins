package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

const (
	// heavyNice is a heavy job's priority.
	heavyNice = "19"
	// exitNotFound is a shell's exit code for a command it cannot find.
	exitNotFound = 127
)

// execResult is how a command ended: its exit code, whether an exclusive
// run was released, and the CPU time it and its children took.
type execResult struct {
	code     int
	released bool
	cpu      time.Duration
}

// exec runs the command, at low priority when nice. lease is nil when the
// job has no place among the others; else the command's jobgate runs are
// part of the job. An exclusive job's lease turns released after maxRun.
func (a *App) exec(job gate.Job, lease *gate.Lease, nice bool, maxRun time.Duration, sigs <-chan os.Signal) execResult {
	if job.Kind == gate.Exclusive && lease != nil {
		// A command that never started ends the sample too; one released
		// at its --max lifted the caps then, and this finds none.
		defer a.endSample(job.ID, gate.OffEnd)
	}
	argv := job.Cmd
	if nice {
		argv = append([]string{"nice", "-n", heavyNice}, argv...)
	}
	c := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, a.Stdout, a.Stderr
	if lease != nil {
		c.Env = append(os.Environ(), jobEnv+"="+job.ID)
	}
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	// A signal from before the command started reached jobgate alone.
	var early os.Signal
	select {
	case early = <-sigs:
	default:
	}
	if err := c.Start(); err != nil {
		fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return execResult{code: exitNotFound}
		}
		return execResult{code: 1}
	}
	if early != nil {
		_ = c.Process.Signal(early) // gone already is fine
	}
	done := make(chan struct{})
	var release <-chan time.Time
	if job.Kind == gate.Exclusive && lease != nil && maxRun > 0 {
		t := time.NewTimer(maxRun)
		defer t.Stop()
		release = t.C
	}
	released := make(chan bool, 1)
	go func() {
		rel := false
		defer func() { released <- rel }()
		for {
			select {
			case s := <-sigs:
				if s == syscall.SIGINT && sharesTerminal(c.Process.Pid) {
					continue
				}
				_ = c.Process.Signal(s) // gone already is fine
			case <-release:
				// Caps first: a decision that saw it released with its
				// caps on would take it for dead.
				a.endSample(job.ID, gate.OffReleased)
				job.State = gate.Released
				if err := lease.Update(job); err != nil {
					a.fail(job.ID, "update the job", err)
				}
				a.logf("%s ran exclusive for %s: the others go on", job.Name, maxRun)
				rel, release = true, nil
			case <-done:
				return
			}
		}
	}()
	err := c.Wait()
	close(done)
	r := execResult{released: <-released}
	if ps := c.ProcessState; ps != nil {
		r.cpu = ps.UserTime() + ps.SystemTime()
	}
	if err == nil {
		return r
	}
	r.code = 1
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		r.code = ee.ExitCode()
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			r.code = 128 + int(ws.Signal())
		}
		return r
	}
	fmt.Fprintf(a.Stderr, "jobgate: %v\n", err)
	return r
}

// sharesTerminal says whether process pid gets the terminal's Ctrl-C along
// with jobgate: both are in the terminal's foreground process group. Some
// tools take a second SIGINT for a forced quit. A SIGINT sent to jobgate
// alone looks the same there, and does not reach the command.
func sharesTerminal(pid int) bool {
	pgrp, err := syscall.Getpgid(pid)
	if err != nil || pgrp != syscall.Getpgrp() {
		return false
	}
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return false // no terminal
	}
	defer func() { _ = tty.Close() }()
	var foreground int32
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), syscall.TIOCGPGRP, uintptr(unsafe.Pointer(&foreground)))
	return errno == 0 && int(foreground) == pgrp
}
