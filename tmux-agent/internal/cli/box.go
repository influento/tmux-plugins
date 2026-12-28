package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/influento/tmux-plugins/internal/agentbox"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/ui"
)

type procsListJSON struct {
	Version int             `json:"version"`
	Boxes   []agent.BoxInfo `json:"boxes"`
}

type boxGivenJSON struct {
	Version   int                `json:"version"`
	SourceBox string             `json:"source_box"`
	TargetBox string             `json:"target_box"`
	Pane      string             `json:"pane"`
	Window    string             `json:"window"`
	Processes []agent.BoxProcess `json:"processes"`
}

type boxKilledJSON struct {
	Version int    `json:"version"`
	Box     string `json:"box"`
	Killed  bool   `json:"killed"`
}

// procsCommand implements `tmux-agent procs [--all] [--json] [TARGET]`.
func (a *app) procsCommand(args []string) error {
	fs := flag.NewFlagSet("procs", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	all := fs.Bool("all", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
		return errUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	filterBox := ""
	if fs.NArg() == 1 {
		target := fs.Arg(0)
		if agentbox.Valid(target) {
			filterBox = target
		} else {
			box, _, err := a.resolveBoxSource(ctx, target)
			if err != nil {
				return err
			}
			filterBox = box
		}
	}
	boxes, err := a.env.ListBoxes(ctx, *all)
	if err != nil {
		return err
	}
	if filterBox != "" {
		var kept []agent.BoxInfo
		for _, b := range boxes {
			if b.Box == filterBox {
				kept = append(kept, b)
			}
		}
		boxes = kept
	}
	if boxes == nil {
		boxes = []agent.BoxInfo{}
	}
	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(procsListJSON{Version: contractVersion, Boxes: boxes})
	}
	if len(boxes) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "BOX\tSTATE\tWINDOW\tPID\tCOMMAND\tCWD")
	for _, b := range boxes {
		state := "live"
		if b.Detached {
			state = "detached"
		}
		win := b.Window
		if win == "" {
			win = "-"
		}
		for _, p := range b.Processes {
			cmd := p.Command
			if r := []rune(cmd); len(r) > 72 {
				cmd = string(r[:71]) + "…"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", b.Box, state, win, p.PID, cmd, p.Cwd)
		}
	}
	return tw.Flush()
}

// boxCommand implements `tmux-agent box <kill|give|pick-give> ...`.
func (a *app) boxCommand(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "kill":
		return a.boxKillCommand(args[1:])
	case "give":
		return a.boxGiveCommand(args[1:])
	case "pick-give":
		return a.boxPickGiveCommand(args[1:])
	case "_notify":
		return a.boxNotifyCommand(args[1:])
	default:
		return errUsage
	}
}

func (a *app) boxKillCommand(args []string) error {
	fs := flag.NewFlagSet("box kill", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return errUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	return a.killBox(ctx, fs.Arg(0), *asJSON)
}

// killBox stops what runs in a box, and prints that it did.
func (a *app) killBox(ctx context.Context, box string, asJSON bool) error {
	if !agentbox.Valid(box) {
		return fmt.Errorf("invalid box name %q", box)
	}
	if err := a.env.KillBox(ctx, box); err != nil {
		return err
	}
	_ = a.reloadPanels(ctx)
	if asJSON {
		return json.NewEncoder(a.stdout).Encode(boxKilledJSON{Version: contractVersion, Box: box, Killed: true})
	}
	fmt.Fprintf(a.stdout, "killed %s\n", box)
	return nil
}

// resolveBoxSource resolves a box name (agent-<pid>.scope) or a live agent
// target (pane, window name, SESSION:WINDOW) to its box name and a label for
// where the processes came from.
func (a *app) resolveBoxSource(ctx context.Context, src string) (box, from string, err error) {
	if agentbox.Valid(src) {
		from = src
		if m, ok, _ := a.env.Store.LoadBox(src); ok && m.Window != "" {
			from = m.Window
		}
		return src, from, nil
	}
	p, err := a.agentTarget(ctx, src)
	if err != nil {
		return "", "", err
	}
	b, ok, err := a.tmux.Option(ctx, "-p", p.Pane, attention.OptBox)
	if err != nil {
		return "", "", err
	}
	if !ok || b == "" {
		return "", "", exitWith(exitNoAgent, "no box for %s", src)
	}
	return b, p.WindowName, nil
}

func (a *app) boxGiveCommand(args []string) error {
	fs := flag.NewFlagSet("box give", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 2 {
		return errUsage
	}
	src, dst := fs.Arg(0), fs.Arg(1)
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	srcBox, fromName, err := a.resolveBoxSource(ctx, src)
	if err != nil {
		return err
	}
	target, err := a.agentTarget(ctx, dst)
	if err != nil {
		return err
	}
	dstBox, ok, err := a.tmux.Option(ctx, "-p", target.Pane, attention.OptBox)
	if err != nil {
		return err
	}
	if !ok || dstBox == "" {
		return exitWith(exitNoAgent, "no box for target %s", dst)
	}
	moved, err := a.env.GiveBox(srcBox, dstBox)
	if err != nil {
		return err
	}
	_ = a.reloadPanels(ctx)

	msg := formatGivenProcesses(fromName, moved)
	if err := a.deliverPrompt(ctx, target.Pane, "box:"+fromName, msg); err != nil {
		fmt.Fprintf(a.stderr, "tmux-agent box give: warning: moved processes, but failed to notify %s: %v\n", target.WindowName, err)
	}

	if *asJSON {
		return json.NewEncoder(a.stdout).Encode(boxGivenJSON{
			Version: contractVersion, SourceBox: srcBox, TargetBox: dstBox,
			Pane: target.Pane, Window: target.WindowName, Processes: moved,
		})
	}
	fmt.Fprintf(a.stdout, "moved %d process(es) from %s to %s (%s)\n", len(moved), srcBox, target.WindowName, dstBox)
	return nil
}

func formatGivenProcesses(from string, procs []agent.BoxProcess) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You now own %d process(es) moved from %s into your box:", len(procs), from)
	for _, p := range procs {
		fmt.Fprintf(&b, "\n- pid %d: %s", p.PID, p.Command)
		if p.Cwd != "" {
			fmt.Fprintf(&b, " (in %s)", p.Cwd)
		}
	}
	return b.String()
}

// boxPickGiveCommand opens an fzf picker of live agents with boxes and gives
// source's processes to the chosen agent. Used by the panel's ctrl-g key.
func (a *app) boxPickGiveCommand(args []string) error {
	if len(args) != 1 || args[0] == "" {
		return errUsage
	}
	src := strings.TrimPrefix(args[0], "box:")
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	srcBox, _, err := a.resolveBoxSource(ctx, src)
	if err != nil {
		return nil // row has no box (e.g. plain shell window)
	}
	procs, err := a.env.BoxProcesses(srcBox)
	if err != nil || len(procs) == 0 {
		return nil
	}
	rows, err := a.core.List(ctx)
	if err != nil {
		return err
	}
	var lines []string
	for _, r := range rows {
		if !r.IsAgent || r.Box == "" || r.Box == srcBox {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s\t%s (%s)", r.Pane, r.Window, r.Session))
	}
	if len(lines) == 0 {
		return nil
	}
	if _, err := exec.LookPath("fzf"); err != nil {
		return errors.New("fzf is not installed")
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), "fzf",
		"--height=100%", "--layout=reverse", "--no-sort",
		"--delimiter=\t", "--with-nth=2",
		"--prompt=give to> ",
	)
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && (exit.ExitCode() == 1 || exit.ExitCode() == 130) {
			return nil
		}
		return err
	}
	chosen, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\t")
	if chosen == "" {
		return nil
	}
	return a.boxGiveCommand([]string{srcBox, chosen})
}

// panelBoxes converts Env.ListBoxes into the live process map and detached box
// slice that attention.Core uses for the panel.
func (a *app) panelBoxes(ctx context.Context, now int64) (live map[string][]attention.BoxProc, detached []attention.DetachedBox) {
	boxes, err := a.env.ListBoxes(ctx, false)
	if err != nil || len(boxes) == 0 {
		return nil, nil
	}
	currentServer, _ := a.tmux.Output(ctx, "display-message", "-p", "#{socket_path}:#{pid}")
	reviveWin := map[string]string{}
	if out, err := a.tmux.Output(ctx, "list-windows", "-a", "-F", "#{@revive_id}\x1f#{window_id}"); err == nil {
		for line := range strings.SplitSeq(out, "\n") {
			if rid, wid, ok := strings.Cut(line, "\x1f"); ok && rid != "" && wid != "" {
				reviveWin[rid] = wid
			}
		}
	}
	live = map[string][]attention.BoxProc{}
	for _, b := range boxes {
		procs := make([]attention.BoxProc, 0, len(b.Processes))
		for _, p := range b.Processes {
			age := ""
			if p.Started > 0 && now >= p.Started {
				age = attention.Humanize(now - p.Started)
			}
			procs = append(procs, attention.BoxProc{
				PID:     p.PID,
				Command: p.Command,
				Cwd:     p.Cwd,
				Age:     age,
				Started: p.Started,
			})
		}
		if !b.Detached {
			if len(procs) > 0 {
				live[b.Box] = procs
			}
			continue
		}
		age := ""
		if b.Started > 0 && now >= b.Started {
			age = attention.Humanize(now - b.Started)
		}
		// Only link a detached box to a window when it belongs to this tmux
		// server lifetime (same socket+pid) or matches a preserved @revive_id.
		winID := ""
		if b.Server != "" && b.Server == currentServer {
			winID = b.WindowID
		} else if b.ReviveID != "" {
			winID = reviveWin[b.ReviveID]
		}
		detached = append(detached, attention.DetachedBox{
			Box:      b.Box,
			Commands: agent.MainCommands(b.Processes, 3),
			Window:   b.Window,
			WindowID: winID,
			Cwd:      b.Cwd,
			Age:      age,
			Started:  b.Started,
			Procs:    procs,
		})
	}
	return live, detached
}

func (a *app) spawnNotifyLeftover(window, box string, procs []agent.BoxProcess) {
	cmds := strings.Join(agent.MainCommands(procs, 4), ", ")
	if cmds == "" {
		cmds = box
	}
	a.spawn(context.Background(), "box", "_notify", window, strconv.Itoa(len(procs)), cmds)
}

func (a *app) boxNotifyCommand(args []string) error {
	if len(args) != 3 {
		return errUsage
	}
	window, countStr, cmds := args[0], args[1], args[2]
	n, _ := strconv.Atoi(countStr)
	noun := "processes"
	if n == 1 {
		noun = "process"
	}
	title := fmt.Sprintf("%s: %d %s left running", window, n, noun)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := ui.Notify(ctx, title, cmds)
	return err
}
