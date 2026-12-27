// Package tmux runs tmux commands against one server.
//
// Every call has a timeout, because callers such as hook handlers must never
// block the program that started them on a hung server. The exceptions are
// Interactive, for a command that waits on the user, and WaitFor, for a
// signal from another command: only their context ends them early.
package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

// DefaultTimeout bounds one tmux command when the Client sets none.
const DefaultTimeout = 5 * time.Second

// Client talks to one tmux server. Code that needs a fake in unit tests
// declares an interface with the methods it uses; Client satisfies it.
type Client struct {
	// Socket is the server's socket path (tmux -S). Empty means the server
	// tmux itself would pick: the one in $TMUX, else the default socket.
	Socket string
	// Config is the file a command loads if it starts a server (tmux -f).
	// Empty means tmux's own default.
	Config string
	// Env, when not nil, is the whole environment of each tmux process.
	Env []string
	// Timeout bounds each command. Zero or negative means DefaultTimeout.
	Timeout time.Duration
}

// Error is a tmux command that failed. Stderr holds what tmux printed.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

// unsafeSocketDir is how tmux refuses its socket folder when another
// owner or mode shows through, as a sandbox's view of /tmp does (agy's).
const unsafeSocketDir = "has unsafe permissions"

// sandboxHint follows unsafeSocketDir: tmux can't be reached from inside
// a sandbox, and nothing the caller changes inside it helps.
const sandboxHint = " (in a sandbox? run the command outside the sandbox)"

// maxErrorArgs bounds how many bytes of arguments Error.Error prints
// after the command name; Error.Args keeps the full command line.
const maxErrorArgs = 120

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	hasStderr := msg != ""
	if !hasStderr && e.Err != nil {
		msg = e.Err.Error()
	}
	if strings.Contains(msg, unsafeSocketDir) {
		msg += sandboxHint
	}
	if hasStderr {
		if ctxErr := contextErr(e.Err); ctxErr != nil {
			msg = fmt.Sprintf("%s: %s", msg, ctxErr)
		}
	}
	if len(e.Args) == 0 {
		if msg == "" {
			return "tmux"
		}
		return fmt.Sprintf("tmux: %s", msg)
	}
	if msg == "" {
		return fmt.Sprintf("tmux %s", formatErrorArgs(e.Args))
	}
	return fmt.Sprintf("tmux %s: %s", formatErrorArgs(e.Args), msg)
}

func contextErr(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, context.Canceled):
		return context.Canceled
	default:
		return nil
	}
}

func formatErrorArgs(args []string) string {
	var b strings.Builder
	b.WriteString(args[0])
	used := 0
	for _, a := range args[1:] {
		if used+1+len(a) <= maxErrorArgs {
			b.WriteByte(' ')
			b.WriteString(a)
			used += 1 + len(a)
			continue
		}
		if cut := truncateUTF8(a, maxErrorArgs-used-1); cut != "" {
			b.WriteByte(' ')
			b.WriteString(cut)
			b.WriteString("...")
		} else {
			b.WriteString(" ...")
		}
		break
	}
	return b.String()
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func (e *Error) Unwrap() error { return e.Err }

func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

// Run runs tmux with args and returns its stdout unchanged.
func (c *Client) Run(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.run(ctx, args)
}

// Interactive runs a tmux command that waits on the user, such as
// display-popup -E, and returns its stdout. It has no timeout: it ends when
// the user closes what the command opened, or when ctx ends.
func (c *Client) Interactive(ctx context.Context, args ...string) (string, error) {
	return c.run(ctx, args)
}

// WaitFor waits until another command signals the wait-for channel, or
// until ctx ends; it has no timeout of its own. A signal that came before
// the wait counts: tmux keeps it until a waiter takes it.
func (c *Client) WaitFor(ctx context.Context, channel string) error {
	_, err := c.run(ctx, []string{"wait-for", channel})
	return err
}

// LoadBuffer puts data into the paste buffer name, through stdin: a
// command line holds only about 16 KiB.
func (c *Client) LoadBuffer(ctx context.Context, name string, data []byte) error {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	_, err := c.runIn(ctx, bytes.NewReader(data), []string{"load-buffer", "-b", name, "-"})
	return err
}

func (c *Client) run(ctx context.Context, args []string) (string, error) {
	return c.runIn(ctx, nil, args)
}

func (c *Client) runIn(ctx context.Context, stdin io.Reader, args []string) (string, error) {
	if stdin == nil {
		out, stderr, err := c.direct(ctx, escape(args))
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, errNotDirect) {
			return out, &Error{Args: args, Stderr: stderr, Err: err}
		}
	}
	cmd := exec.CommandContext(ctx, "tmux", c.argv(args)...)
	cmd.Env = c.Env
	cmd.Stdin = stdin
	// tmux forks the server from the first client; the server must not keep
	// this process's pipes open, or Output would wait for the server to exit.
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("%w: %w", err, ctx.Err())
		}
		return stdout.String(), &Error{Args: args, Stderr: stderr.String(), Err: err}
	}
	return stdout.String(), nil
}

// Output runs tmux with args and returns stdout without its final newline.
func (c *Client) Output(ctx context.Context, args ...string) (string, error) {
	out, err := c.Run(ctx, args...)
	return strings.TrimSuffix(out, "\n"), err
}

// Display expands format for target, as display-message -p does. An empty
// target means tmux's current pane.
func (c *Client) Display(ctx context.Context, target, format string) (string, error) {
	args := []string{"display-message", "-p"}
	if target != "" {
		args = append(args, "-t", target)
	}
	return c.Output(ctx, append(args, format)...)
}

// Option reads a user or tmux option. scope is one of "-g", "-s", "-w", "-p"
// (or "" for session scope with -t). ok is false when a user option (@name)
// is unset. Any other failure, a timeout included, is an error.
func (c *Client) Option(ctx context.Context, scope, target, name string) (value string, ok bool, err error) {
	args := []string{"show-options", "-v"}
	if scope != "" {
		args = append(args, scope)
	}
	if target != "" {
		args = append(args, "-t", target)
	}
	out, err := c.Run(ctx, append(args, name)...)
	if err != nil {
		if strings.HasPrefix(name, "@") && isUnsetOption(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSuffix(out, "\n"), true, nil
}

// isUnsetOption reports whether err from show-options means only that the
// option has no value: tmux ran, exited 1 and said so. A killed tmux or one
// that never started has no such message.
func isUnsetOption(err error) bool {
	te, ok := errors.AsType[*Error](err)
	if !ok {
		return false
	}
	var exit interface{ ExitCode() int }
	return errors.As(te.Err, &exit) && exit.ExitCode() == 1 && strings.HasPrefix(te.Stderr, "invalid option: ")
}

// argv is the tmux command line for args.
func (c *Client) argv(args []string) []string {
	var argv []string
	if c.Socket != "" {
		argv = append(argv, "-S", c.Socket)
	}
	if c.Config != "" {
		argv = append(argv, "-f", c.Config)
	}
	return append(argv, escape(args)...)
}

// escape is args as tmux takes them. An argument that is exactly ";"
// separates commands. tmux also takes a trailing ";" on any other argument as
// a separator and drops it, so a value such as a flag reason "x;" would lose
// its semicolon; escape escapes it, and tmux stores it as given.
func escape(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if a != ";" && strings.HasSuffix(a, ";") {
			a = a[:len(a)-1] + `\;`
		}
		out[i] = a
	}
	return out
}
