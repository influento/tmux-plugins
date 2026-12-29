package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

func (a *app) flag(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	state := args[0]
	fs := flag.NewFlagSet("flag", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reason := fs.String("reason", "", "")
	paneArg := fs.String("pane", "", "")
	owner := fs.String("owner", "", "")
	quiet := fs.Bool("quiet", false, "")
	failed := fs.Bool("failed", false, "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	p, err := a.pane(*paneArg)
	if err != nil {
		return err
	}
	if state == "clear" {
		return a.core.Clear(ctx, p)
	}
	st, ok := attention.ParseState(state)
	if !ok {
		return errUsage
	}
	prev, changed, err := a.core.Set(ctx, p, attention.Flag{State: st, Reason: *reason, Owner: *owner, Quiet: *quiet, Failed: *failed})
	if err != nil {
		return err
	}
	if changed {
		fmt.Fprintln(a.stdout, prev.String())
	}
	return nil
}

// tokens collects --token KEY=VALUE flags.
type tokens map[string]string

func (t tokens) String() string { return "" }

func (t tokens) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok {
		return errors.New("want KEY=VALUE")
	}
	t[k] = val
	return nil
}

// report sets or clears a source's label on a pane.
func (a *app) report(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	source := fs.String("source", "", "")
	text := fs.String("text", "", "")
	paneArg := fs.String("pane", "", "")
	ttl := fs.Duration("ttl", 0, "")
	unset := fs.Bool("clear", false, "")
	toks := tokens{}
	fs.Var(toks, "token", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *source == "" || *ttl < 0 {
		return errUsage
	}
	says := *text != "" || len(toks) > 0
	if says == *unset {
		return errUsage // a label, or --clear: one of the two
	}
	p, err := a.pane(*paneArg)
	if err != nil {
		return err
	}
	l := attention.Label{Source: *source}
	if says {
		l.Text, l.Tokens = *text, toks
		if len(toks) == 0 {
			l.Tokens = nil
		}
		if *ttl > 0 {
			l.Until = time.Now().Add(*ttl).Unix()
		}
	}
	return a.env.Report(ctx, p, l)
}

// seen tells the core that the user looked at a pane.
func (a *app) seen(ctx context.Context, args []string) error {
	if len(args) > 1 {
		return errUsage
	}
	p, err := a.pane(first(args))
	if err != nil {
		return err
	}
	return errors.Join(a.env.Sweep(ctx), a.core.Seen(ctx, p))
}

// sweep is what tmux runs when a pane closes: the window's borders, the
// flags of commands that are gone, and the sessions and titles of agents
// that are gone, in one call.
func (a *app) sweep(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sweep", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	window := fs.String("window", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	if *window != "" {
		if err := a.core.Borders(ctx, *window); err != nil {
			return err
		}
	} else {
		dropped, err := a.core.Sweep(ctx)
		if err != nil {
			return err
		}
		if dropped {
			if err := a.core.Status(ctx); err != nil {
				return err
			}
		}
	}
	return errors.Join(a.env.Sweep(ctx), a.env.SweepTitles(ctx))
}

// renamed is what tmux runs when a window gets a new name or, with a second
// argument, when the user leaves that pane.
func (a *app) renamed(ctx context.Context, args []string) error {
	if len(args) != 1 && len(args) != 2 {
		return errUsage
	}
	if len(args) == 2 {
		a.env.LeftPane(args[1])
		if err := a.env.LeftAsking(ctx, args[1]); err != nil {
			return err
		}
	}
	err := errors.Join(a.env.Renamed(ctx, args[0]), a.env.RenamedOwners(ctx))
	if len(args) == 2 {
		// The user left a pane: no name changed. A name this gives the
		// window runs the window-renamed hook.
		return err
	}
	return errors.Join(err, a.reloadPanels(ctx))
}

// panesJSON is what `list --json` prints.
type panesJSON struct {
	Version int             `json:"version"`
	Panes   []attention.Row `json:"panes"`
}

func (a *app) list(ctx context.Context, args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return errUsage
	}
	return errors.Join(a.env.Sweep(ctx), a.printList(ctx, asJSON))
}

func (a *app) printList(ctx context.Context, asJSON bool) error {
	rows, err := a.core.List(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		if rows == nil {
			rows = []attention.Row{}
		}
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(panesJSON{Version: contractVersion, Panes: rows})
	}
	for _, r := range rows {
		fmt.Fprintf(a.stdout, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Rank, r.Pane, r.Glyph, r.Window, r.Target, r.Detail, r.Age)
	}
	return nil
}

func (a *app) rows(ctx context.Context) error {
	rows, err := a.core.SessionRows(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		fmt.Fprintf(a.stdout, "%s\t%s\n", r.Session, r.Display)
	}
	return nil
}

// terminalTitle is the title tmux gives its terminal, "" when it sets none.
const terminalTitle = "#{?set-titles,#{T:set-titles-string},}"

func (a *app) jump(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("jump", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	paneArg := fs.String("pane", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	if *paneArg == "" {
		swept := a.env.Sweep(ctx)
		a.tracef("jump: to the next pane that needs you")
		return errors.Join(swept, a.core.Jump(ctx))
	}
	a.tracef("jump: to %s", *paneArg)
	if err := a.core.GoTo(ctx, *paneArg); err != nil {
		return err
	}
	// The terminal itself, when a notification click brought us here.
	title, err := a.tmux.Output(ctx, "display-message", "-p", terminalTitle)
	if err != nil {
		return err
	}
	return ui.RaiseTerminal(ctx, a.getenv, title)
}

// kill closes what a row of the panel stands for: a detached box, a
// schedule, or a window or pane.
func (a *app) kill(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	if box, ok := strings.CutPrefix(args[0], "box:"); ok {
		return a.killBox(ctx, box, false)
	}
	if id, ok := strings.CutPrefix(args[0], attention.ScheduleKey); ok {
		return a.scheduleRemove(ctx, []string{id})
	}
	if err := a.evacuate(ctx, args[0]); err != nil {
		return err
	}
	return a.core.Kill(ctx, args[0])
}

// killSession closes a session, once the panels in it moved out.
func (a *app) killSession(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	if err := a.evacuate(ctx, "="+args[0]+":"); err != nil {
		return err
	}
	return a.core.KillSession(ctx, args[0])
}
