package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
)

// receiptWait is how long send waits for the receipt, the agent's submit
// hook noting the prompt it took. Claude Code runs the hook as the turn
// starts.
const receiptWait = 10 * time.Second

// promptLabelTTL is how long the label of a failed delivery shows.
const promptLabelTTL = time.Hour

// screenTail is how many of a pane's last lines a failed delivery shows.
const screenTail = 6

// waitSlice is how long a wait waits on its channel before it checks
// that the pane and its agent are still there: a closed pane signals
// nothing.
const waitSlice = 2 * time.Second

// readTimeout bounds a read of the pane during and after a wait.
const readTimeout = 5 * time.Second

// answerWait is how long a prompt looks for the turn's answer in the
// transcript after the turn ended.
const answerWait = 5 * time.Second

// answerPoll is how often it looks.
const answerPoll = 100 * time.Millisecond

// promptDeliverTimeout bounds a background prompt delivery (claim, type, receipt).
const promptDeliverTimeout = 30 * time.Second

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

// userSend is the by of the event lines of a send of the user's.
const userSend = "send-user"

// startWait is how long send --start waits for the agent it starts.
const startWait = 30 * time.Second

// promptedJSON is what `send --json` prints.
type promptedJSON struct {
	Version      int    `json:"version"`
	Pane         string `json:"pane"`
	Window       string `json:"window"`
	Session      string `json:"session"`
	Name         string `json:"name"`
	AgentSession string `json:"agent_session"`
	// State is the pane's flag when the wait ended: done or idle with an
	// answer; needs-you when the agent asks the user. Empty without --wait.
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Held tells that the prompt waits until the agent idles at an empty
	// input box; without --wait send then returns at once.
	Held bool `json:"held,omitempty"`
	// Started tells that send --start started the agent.
	Started bool        `json:"started,omitempty"`
	Answer  *answerJSON `json:"answer,omitempty"`
}

type answerJSON struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// readJSON is what `read --json` prints.
type readJSON struct {
	Version      int          `json:"version"`
	Pane         string       `json:"pane"`
	AgentSession string       `json:"agent_session"`
	Answers      []answerJSON `json:"answers"`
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

// sendCommand types a prompt into an agent's pane, held while the agent is
// busy; with --start it starts the agent first when none has the name;
// with --wait it prints the answer once the turn ends.
func (a *app) sendCommand(args []string, stdin io.Reader) (err error) {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	wait := fs.Bool("wait", false, "")
	raw := fs.Bool("raw", false, "")
	timeout := fs.Duration("timeout", 0, "")
	asJSON := fs.Bool("json", false, "")
	start := fs.Bool("start", false, "")
	repo := fs.String("repo", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 || fs.NArg() > 2 || *timeout < 0 {
		return errUsage
	}
	if *repo != "" && (!*start || !validRepoName(*repo)) {
		return errUsage
	}
	if *start && strings.ContainsAny(fs.Arg(0), "%:") {
		return exitWith(exitUsage, "--start takes a window's name, not %s", fs.Arg(0))
	}
	var text string
	if fs.NArg() == 2 {
		text = fs.Arg(1)
	} else {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		text = string(b)
	}
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return exitWith(exitUsage, "no text to send")
	}

	// A signal from here on ends prompt with exitSignal, and gives a claim
	// back: the default action would leave the pane flagged working.
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	p, err := a.agentTarget(ctx, fs.Arg(0))
	started := false
	if ce, ok := errors.AsType[*codeError](err); ok && ce.code == exitNoAgent && *start {
		p, started, err = a.startFor(sigCtx, fs.Arg(0), *repo)
		// The start may have used all of ctx's time; the delivery gets its own.
		ctx, cancel = context.WithTimeout(context.Background(), commandTimeout)
		defer cancel()
	}
	if err != nil {
		return err
	}
	if p.Pane == a.getenv("TMUX_PANE") {
		return exitWith(exitUsage, "%s is the caller's own pane", p.Pane)
	}
	defer func() {
		end := "ok"
		if err != nil {
			end = "failed: " + strings.ReplaceAll(err.Error(), "\n", " | ")
		}
		a.logf("send %s (%s): wait %v, %s", p.Pane, p.WindowName, *wait, end)
	}()
	if ic, ok := a.reg.Get(p.Agent).(agent.InputCommander); ok && !*raw && ic.InputCommand(text) {
		return exitWith(exitUsage, "%s's input box takes this text as a command, not a prompt: --raw sends it anyway", fs.Arg(0))
	}
	if sigCtx.Err() != nil {
		return exitWith(exitSignal, "interrupted")
	}
	channel := ""
	if *wait {
		channel = agent.NewPromptChannel()
	}
	waitCtx := sigCtx
	if *timeout > 0 {
		var cancelWait context.CancelFunc
		waitCtx, cancelWait = context.WithTimeout(waitCtx, *timeout)
		defer cancelWait()
	}
	caller, err := a.callerAgent(ctx, a.getenv("TMUX_PANE"))
	if err != nil {
		return err
	}
	if caller == "" {
		a.by = userSend // no count of the agents' work takes the user's
	}
	deadline, _ := ctx.Deadline()
	typeCtx, cancelType := context.WithDeadline(sigCtx, deadline)
	defer cancelType()
	d, err := a.submitPrompt(typeCtx, waitCtx, p, agent.Prompt{Text: text, From: caller, Wait: channel})
	switch {
	case errors.Is(err, agent.ErrNoAgentRuns):
		return exitWith(exitNoAgent, "no agent runs in %s", fs.Arg(0))
	case errors.Is(err, agent.ErrClosing):
		return exitWith(exitNoAgent, "%s: %v", fs.Arg(0), err)
	case err != nil && sigCtx.Err() != nil:
		return exitWith(exitSignal, "interrupted")
	case err != nil:
		return err
	case d.held:
		a.logf("send %s (%s): held", p.Pane, p.WindowName)
		if *asJSON {
			return json.NewEncoder(a.stdout).Encode(promptedJSON{
				Version: contractVersion, Pane: p.Pane, Window: p.Window, Session: p.TmuxSession,
				Name: p.WindowName, AgentSession: p.Session, Held: true, Started: started,
			})
		}
		fmt.Fprintf(a.stderr, "tmux-agent send: %s: held; it goes in once the agent idles and its input box is empty\n", p.WindowName)
		return nil
	}
	// A lazy-start agent registers its session and transcript on its first
	// prompt, so refresh them from the receipt's read before waiting or
	// reading the answer.
	if d.now.Session != "" {
		p.Session = d.now.Session
	}
	if d.now.Transcript != "" {
		p.Transcript = d.now.Transcript
	}
	out := promptedJSON{
		Version: contractVersion, Pane: p.Pane, Window: p.Window, Session: p.TmuxSession,
		Name: p.WindowName, AgentSession: p.Session, Started: started,
	}
	if *wait {
		end, err := a.waitTurn(waitCtx, p, channel)
		if err != nil {
			if sigCtx.Err() != nil {
				return exitWith(exitSignal, "interrupted")
			}
			return err
		}
		out.State, out.Reason = end.Flag.String(), end.Reason
		if end.Flag == attention.NeedsYou && end.State != string(attention.NeedsYou) {
			// A notice that came back after the turn: the turn is done.
			out.State, out.Reason = end.State, end.StateReason
		}
		if out.State == string(attention.NeedsYou) {
			if *asJSON {
				if err := json.NewEncoder(a.stdout).Encode(out); err != nil {
					return err
				}
			}
			return exitWith(exitBusy, "%s waits on the user: %s", fs.Arg(0), end.Reason)
		}
		ans, err := a.answerSince(waitCtx, p, d.took)
		if err != nil {
			if sigCtx.Err() != nil {
				return exitWith(exitSignal, "interrupted")
			}
			return err
		}
		out.Answer = &answerJSON{ans.Text, ans.At}
		if !*asJSON {
			_, err := fmt.Fprintln(a.stdout, ans.Text)
			return err
		}
	}
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(out)
	}
	return nil
}

// awaitHeld waits until the watcher types prompt id held on the pane, and
// returns when. A wait that ends first, by ctx, leaves it held, and
// signals nothing at its turn's end. A dropped prompt ends with
// exitNoTurn.
func (a *app) awaitHeld(ctx context.Context, p agent.AgentPane, id, channel string) (time.Time, error) {
	for {
		sliceCtx, cancel := context.WithTimeout(ctx, waitSlice)
		_ = a.tmux.WaitFor(sliceCtx, channel) // the watcher signals the typing; a slice looks anyway
		cancel()
		readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
		typed, waits, err := a.env.HeldPrompt(readCtx, p.Pane, id)
		_, ok, perr := a.env.PaneNow(readCtx, p.Pane)
		cancelRead()
		switch {
		case err != nil:
			return time.Time{}, err
		case !typed.IsZero():
			a.logf("send %s (%s): the held prompt was typed", p.Pane, p.WindowName)
			return typed, nil
		case perr != nil:
			return time.Time{}, perr
		case !ok:
			return time.Time{}, exitWith(exitNoAnswer, "%s closed", p.Pane)
		case !waits:
			return time.Time{}, exitWith(exitNoTurn, "the prompt held in %s was dropped: it waited too long, or the agent ended", p.WindowName)
		case ctx.Err() != nil:
			endCtx, cancelEnd := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
			err := a.env.UnwaitHeld(endCtx, p.Pane, id)
			cancelEnd()
			a.dropWait(ctx, p.Pane, channel) // typed at the last moment
			if err != nil {
				return time.Time{}, err
			}
			return time.Time{}, exitWith(1, "%s is still busy, or has a draft in its input box: the prompt stays held, and goes in once the agent idles at an empty box; tmux-agent read gives the answer then", p.WindowName)
		}
	}
}

// startFor starts the agent that send --start names: the caller's own
// agent, under name, with no owner, in the caller's project folder or in
// repo. A window name opened meanwhile is the target; started is false
// then.
func (a *app) startFor(ctx context.Context, name, repo string) (p agent.AgentPane, started bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	kind, pane := "", a.getenv("TMUX_PANE")
	if pane != "" {
		if kind, err = a.tmux.Display(ctx, pane, "#{@agent}"); err != nil {
			return p, false, err
		}
	}
	if kind == "" {
		return p, false, exitWith(exitUsage, "--start starts the caller's own agent: no agent runs in the caller's pane")
	}
	o := startOpts{agent: kind, name: name, repo: repo, noOwner: true}
	if repo == "" {
		if o.cwd, err = a.env.AgentDir(ctx, pane); err != nil {
			return p, false, err
		}
	}
	_, err = a.startAgent(ctx, o, startWait)
	if ce, ok := errors.AsType[*codeError](err); ok && ce.code == exitNameInUse {
		if p, terr := a.agentTarget(ctx, name); terr == nil {
			return p, false, nil
		}
		return p, false, exitWith(exitNoAgent, "%v", err) // a window without an agent
	}
	if err != nil {
		return p, false, err
	}
	// The agent runs now: a start that used its time must not fail the lookup.
	readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
	defer cancelRead()
	p, err = a.agentTarget(readCtx, name)
	return p, true, err
}

// callerAgent is the window of the agent that runs this command from pane
// own; "" for the user: no agent process above it, nor its box.
func (a *app) callerAgent(ctx context.Context, own string) (string, error) {
	pid := 0
	if own != "" {
		out, err := a.tmux.Display(ctx, own, "#{pane_pid}")
		if err != nil {
			return "", err
		}
		pid, _ = strconv.Atoi(out) // 0 for a pane that is gone
	}
	if !a.env.ByAgent(pid) {
		return "", nil
	}
	return a.callerName(ctx), nil
}

// callerName names the sender of a prompt: the caller's window.
func (a *app) callerName(ctx context.Context) string {
	if pane := a.getenv("TMUX_PANE"); pane != "" {
		if out, err := a.tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{window_name}"); err == nil && strings.TrimSpace(out) != "" {
			return strings.TrimSpace(out)
		}
	}
	return "outside tmux"
}

// typePrompt pastes text into the pane and presses Enter. The pane leaves
// copy mode, or any other mode, first: a mode takes the keys. With a
// channel, the pane keeps it for the turn's end to signal.
func (a *app) typePrompt(ctx context.Context, ag agent.Agent, pane, text, channel string) error {
	first := []string{"copy-mode", "-q", "-t", pane}
	if channel != "" {
		first = append(first, ";", "set-option", "-p", "-t", pane, attention.OptWait, channel)
	}
	return a.env.SendText(ctx, ag, pane, text, first...)
}

// typingFailed gives back the claim of a prompt whose typing failed, also
// after ctx ended, and takes channel off the pane. A receipt that came all
// the same keeps the claim.
func (a *app) typingFailed(ctx context.Context, p agent.AgentPane, from string, claimed time.Time, channel string) error {
	a.dropWait(ctx, p.Pane, channel)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
	defer cancel()
	released, err := a.env.ReleasePrompt(ctx, p.Pane, claimed, promptLabel("⚠ prompt not submitted"))
	if released {
		a.dropped(p, from, "typing it failed")
	}
	return err
}

// delivery is how far submitPrompt got.
type delivery struct {
	claimed bool            // the pane was claimed, or holds the prompt
	held    bool            // the prompt still waits in the pane
	took    time.Time       // when the agent took it
	now     agent.AgentPane // the pane as the agent took it
}

// submitPrompt claims p's pane for pr, types it and waits for the agent's
// receipt. A prompt that was typed and not taken gives the claim back. A
// busy agent's pane holds the prompt: submitPrompt then returns, or with
// pr.Wait waits until it is typed. ctx bounds the typing, waitCtx the
// waits; a cancel (a signal) must end both.
func (a *app) submitPrompt(ctx, waitCtx context.Context, p agent.AgentPane, pr agent.Prompt) (delivery, error) {
	claimedAt := time.Now()
	// A signal must not cut a claim short: it would leave the pane working.
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commandTimeout)
	defer cancel()
	claim, heldID, err := a.env.ClaimForPrompt(claimCtx, p.Pane, pr)
	if err != nil {
		return delivery{}, err
	}
	d := delivery{claimed: true}
	if claim == agent.PromptHeld {
		a.sendEvent(events.SendHeld, p, pr.From, "")
		if pr.Wait == "" {
			d.held = true
			return d, nil
		}
		if claimedAt, err = a.awaitHeld(waitCtx, p, heldID, pr.Wait); err != nil {
			return d, err
		}
	} else {
		// A signal stops the typing; the receipt's wait then sees it end,
		// and gives the claim back.
		switch err := a.typePrompt(ctx, a.reg.Get(p.Agent), p.Pane, pr.Text, pr.Wait); {
		case err == nil:
			a.sendEvent(events.SendTyped, p, pr.From, "")
		case !errors.Is(ctx.Err(), context.Canceled):
			return d, errors.Join(err, a.typingFailed(ctx, p, pr.From, claimedAt, pr.Wait))
		}
	}
	d.took, d.now, err = a.receipt(waitCtx, p, pr.Text, pr.From, claimedAt, pr.Wait)
	return d, err
}

// deliverPrompt submits text to the agent in pane. Failures are logged
// under from and returned so callers can warn.
func (a *app) deliverPrompt(parent context.Context, pane, from, text string) error {
	ctx, cancel := context.WithTimeout(parent, promptDeliverTimeout)
	defer cancel()
	p, err := a.agentTarget(ctx, pane)
	if err != nil {
		a.logf("deliver %s: target %s gone: %v", from, pane, err)
		return fmt.Errorf("target %s gone: %w", pane, err)
	}
	if _, err := a.submitPrompt(ctx, ctx, p, agent.Prompt{Text: text, From: from}); err != nil {
		a.logf("deliver %s: %s: %v", from, pane, err)
		return fmt.Errorf("deliver to %s: %w", pane, err)
	}
	return nil
}

// receipt waits for the agent's receipt of the prompt claimed at claimed,
// and returns when the agent took it. With no receipt it gives the claim
// back; with none, or one of other text (a draft in the input box joined
// it), it labels the pane, logs, and ends with exitNoTurn. A wait that
// ends, by ctx or by an error, takes channel off the pane.
func (a *app) receipt(ctx context.Context, p agent.AgentPane, text, from string, claimed time.Time, channel string) (time.Time, agent.AgentPane, error) {
	rctx, cancel := context.WithTimeout(ctx, receiptWait)
	defer cancel()
	for {
		readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
		now, ok, err := a.env.PaneNow(readCtx, p.Pane)
		cancelRead()
		switch {
		case err != nil:
			a.dropWait(ctx, p.Pane, channel)
			return time.Time{}, agent.AgentPane{}, err
		case !ok:
			return time.Time{}, agent.AgentPane{}, exitWith(exitNoAnswer, "%s closed", p.Pane)
		case !now.PromptGot.Before(claimed) && now.TookPrompt(text):
			a.logf("prompt %s (%s): taken", p.Pane, p.WindowName)
			return now.PromptGot, now, nil
		case !now.PromptGot.Before(claimed):
			a.dropWait(ctx, p.Pane, channel)
			if err := a.env.Report(ctx, p.Pane, promptLabel("⚠ prompt: the agent got other text")); err != nil {
				a.logf("prompt %s: label: %v", p.Pane, err)
			}
			a.logf("prompt %s (%s): the agent got other text than was sent", p.Pane, p.WindowName)
			a.dropped(p, from, "the agent got other text")
			return time.Time{}, agent.AgentPane{}, &codeError{
				code:  exitNoTurn,
				msg:   fmt.Sprintf("%s got other text than was sent: text in its input box joined it?", p.WindowName),
				taken: true,
			}
		}
		select {
		case <-rctx.Done():
			a.dropWait(ctx, p.Pane, channel)
			if ctx.Err() != nil { // --timeout or a signal came first: no receipt all the same
				return time.Time{}, agent.AgentPane{}, a.noReceipt(ctx, p, from, claimed, time.Since(claimed).Round(time.Second), 1)
			}
			return time.Time{}, agent.AgentPane{}, a.noReceipt(ctx, p, from, claimed, receiptWait, exitNoTurn)
		case <-time.After(answerPoll):
		}
	}
}

// noReceipt ends a prompt that got no receipt in waited: the claim goes
// back, the pane gets a label, and the error, with code, shows the end of
// the pane's screen. Only a full receiptWait tells that no turn started.
func (a *app) noReceipt(ctx context.Context, p agent.AgentPane, from string, claimed time.Time, waited time.Duration, code int) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
	defer cancel()
	released, err := a.env.ReleasePrompt(ctx, p.Pane, claimed, promptLabel("⚠ prompt not submitted"))
	if err != nil {
		return err
	}
	if !released { // the receipt came at the last moment
		return &codeError{code: code, msg: fmt.Sprintf("%s took the prompt only after %s", p.WindowName, waited), taken: true}
	}
	a.logf("prompt %s (%s): not submitted, no receipt in %s", p.Pane, p.WindowName, waited)
	a.dropped(p, from, "no receipt in "+waited.String())
	screen, _ := a.tmux.Output(ctx, "capture-pane", "-p", "-t", p.Pane)
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	lines = lines[max(0, len(lines)-screenTail):]
	what := "started no turn"
	if code != exitNoTurn {
		what = "gave no receipt yet"
	}
	return exitWith(code, "%s %s (no receipt in %s); its screen ends:\n%s",
		p.WindowName, what, waited, strings.Join(lines, "\n"))
}

// dropped writes the event of a prompt from to p that the agent did not
// take.
func (a *app) dropped(p agent.AgentPane, from, why string) {
	a.sendEvent(events.SendDropped, p, from, why)
}

// sendEvent writes what became of a prompt from to p.
func (a *app) sendEvent(kind string, p agent.AgentPane, from, reason string) {
	a.emit(events.Event{Kind: kind, Pane: p.Pane, Window: p.WindowName, Agent: p.Agent, Session: p.Session, From: from, To: p.WindowName, Reason: reason})
}

// promptLabel is the label of a failed delivery that says text.
func promptLabel(text string) attention.Label {
	return attention.Label{Source: agent.PromptSource, Text: text, Until: time.Now().Add(promptLabelTTL).Unix()}
}

// waitTurn waits until the core signals channel, and returns the pane as
// the signal left it. It ends with an error when ctx ends, or when the
// pane or its agent's session goes without a signal.
func (a *app) waitTurn(ctx context.Context, p agent.AgentPane, channel string) (agent.AgentPane, error) {
	for {
		sliceCtx, cancel := context.WithTimeout(ctx, waitSlice)
		err := a.tmux.WaitFor(sliceCtx, channel)
		cancel()
		if err != nil && ctx.Err() != nil {
			a.dropWait(ctx, p.Pane, channel)
			return agent.AgentPane{}, exitWith(1, "no answer from %s in time", p.Pane)
		}
		readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
		now, ok, err := a.env.PaneNow(readCtx, p.Pane)
		cancelRead()
		switch {
		case err != nil:
			return agent.AgentPane{}, err
		case !ok:
			return agent.AgentPane{}, exitWith(exitNoAnswer, "%s closed", p.Pane)
		case now.Wait != channel:
			return now, nil // signalled: the signal unsets it
		case now.Session != p.Session:
			a.dropWait(ctx, p.Pane, channel)
			return agent.AgentPane{}, exitWith(exitNoAnswer, "the agent's session in %s ended", p.Pane)
		}
	}
}

// dropWait takes a wait that ends unsignalled off the pane, also after
// ctx ended.
func (a *app) dropWait(ctx context.Context, pane, channel string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
	defer cancel()
	now, ok, err := a.env.PaneNow(ctx, pane)
	if err != nil || !ok || now.Wait != channel {
		return
	}
	_, _ = a.tmux.Run(ctx, "set-option", "-pu", "-t", pane, attention.OptWait) // the pane may be gone
}

// answerSince is the last answer the pane's agent wrote at or after since,
// when the agent took the prompt.
// The turn's end can come before the transcript has its last message, so
// it looks for a while, or until ctx ends.
func (a *app) answerSince(ctx context.Context, p agent.AgentPane, since time.Time) (agent.Answer, error) {
	none := exitWith(exitNoAnswer, "the turn in %s ended without an answer", p.Pane)
	ans, ok := a.reg.Get(p.Agent).(agent.Answerer)
	if !ok {
		return agent.Answer{}, none
	}
	for deadline := time.Now().Add(answerWait); ; {
		if as := ans.Answers(p.Transcript, 1); len(as) == 1 && !as[0].At.Before(since.Truncate(time.Millisecond)) {
			return as[0], nil
		}
		if time.Now().After(deadline) {
			return agent.Answer{}, none
		}
		select {
		case <-ctx.Done():
			return agent.Answer{}, exitWith(1, "no answer from %s in time", p.Pane)
		case <-time.After(answerPoll):
		}
	}
}

// readCommand prints the last answers of an agent.
func (a *app) readCommand(args []string) error {
	fs := flag.NewFlagSet("read", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	last := fs.Int("last", 1, "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 || *last < 1 {
		return errUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	p, err := a.agentTarget(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	ans, ok := a.reg.Get(p.Agent).(agent.Answerer)
	if !ok {
		return fmt.Errorf("tmux-agent reads no answers of %s", p.Agent)
	}
	as := ans.Answers(p.Transcript, *last)
	if *asJSON {
		out := readJSON{Version: contractVersion, Pane: p.Pane, AgentSession: p.Session, Answers: []answerJSON{}}
		for _, x := range as {
			out.Answers = append(out.Answers, answerJSON{x.Text, x.At})
		}
		return json.NewEncoder(a.stdout).Encode(out)
	}
	for i, x := range as {
		if i > 0 {
			fmt.Fprintln(a.stdout, "---")
		}
		if _, err := fmt.Fprintln(a.stdout, x.Text); err != nil {
			return err
		}
	}
	return nil
}

// agentTarget is the one agent pane target names: a pane id, a window name
// in any session, or SESSION:WINDOW. Panes whose agents are gone are swept
// first; a failed sweep is an error, as job, schedule and box take the
// target without a look of their own at whether its agent still runs.
func (a *app) agentTarget(ctx context.Context, target string) (agent.AgentPane, error) {
	if err := a.sweepAgents(ctx); err != nil {
		return agent.AgentPane{}, err
	}
	ps, err := a.env.AgentPanes(ctx)
	if err != nil {
		return agent.AgentPane{}, err
	}
	// A window in two sessions, grouped or linked, is listed once in each.
	var hits []agent.AgentPane
	hit := map[string]bool{}
	for _, p := range ps {
		if !hit[p.Pane] && (p.Pane == target || p.WindowName == target || p.TmuxSession+":"+p.WindowName == target) {
			hits = append(hits, p)
			hit[p.Pane] = true
		}
	}
	switch len(hits) {
	case 0:
		return agent.AgentPane{}, exitWith(exitNoAgent, "no agent in %s", target)
	case 1:
		return hits[0], nil
	}
	var names []string
	for _, p := range hits {
		names = append(names, p.TmuxSession+":"+p.WindowName+" ("+p.Pane+")")
	}
	return agent.AgentPane{}, exitWith(exitUsage, "%s names %d agents: %s; name one as SESSION:WINDOW or by its pane",
		target, len(hits), strings.Join(names, ", "))
}
