package cli

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/influento/tmux-plugins/internal/hookjob"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
)

// hookIndex is tmux-agent's slot in each tmux hook array; tmux-revive has
// [20]. Setting an index again replaces it.
const hookIndex = 10

var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// shellInit prints a shell function per registered agent, and per extra
// name, that starts it through the launcher inside tmux and plainly
// outside, or when tmux-agent is missing.
func (a *app) shellInit(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	var names []string
	for _, ag := range a.reg.Agents() {
		names = append(names, ag.Name())
	}
	for _, n := range args[1:] {
		if !shellName.MatchString(n) {
			return fmt.Errorf("not a function name: %q", n)
		}
		names = append(names, n)
	}
	var tmpl string
	switch args[0] {
	case "zsh":
		tmpl = "%[1]s() { if [[ -n $TMUX ]] && (( $+commands[tmux-agent] )); then tmux-agent run %[1]s \"$@\"; else command %[1]s \"$@\"; fi }\n"
	case "bash", "sh":
		tmpl = "%[1]s() { if [ -n \"${TMUX:-}\" ] && command -v tmux-agent >/dev/null 2>&1; then tmux-agent run %[1]s \"$@\"; else command %[1]s \"$@\"; fi; }\n"
	default:
		return fmt.Errorf("unsupported shell %q: zsh, bash or sh", args[0])
	}
	for _, n := range names {
		fmt.Fprintf(a.stdout, tmpl, n)
	}
	return nil
}

// tmuxHooks are the tmux events tmux-agent follows, and what it runs. A
// sidebar hook runs only while a panel is open (@sidebar_open), so the
// many layout changes cost nothing otherwise.
var tmuxHooks = []struct {
	event, command string
	sidebar        bool
}{
	{"pane-focus-in", "seen #{pane_id}", false},
	{"after-select-window", "seen #{pane_id}", false},
	{"after-select-pane", "seen #{pane_id}", false}, // and sidebar.RecordLast
	{"after-split-window", "borders #{window_id}", false},
	{"after-kill-pane", "sweep --window #{window_id}", false},
	{"pane-exited", "sweep --window #{window_id}", false},
	{"session-closed", "status", false},
	{"client-focus-in", "status", false},
	{"session-window-changed", "sidebar follow", true},
	{"client-session-changed", "sidebar follow", true},
	{"client-detached", "sidebar follow", true},
	{"window-layout-changed", "sidebar keep", true},
	{"window-resized", "sidebar keep", true},
	{"after-select-layout", "sidebar keep", true},
	{"window-linked", "sidebar reload", true},
	{"window-unlinked", "sidebar reload", true},
	{"window-renamed", "renamed #{window_id}", false},
	{"pane-focus-out", "renamed #{window_id} #{pane_id}", false},
}

// tmuxInit sets tmux-agent's hooks at its own index, so prefix r leaves no
// duplicates and tmux-revive's index stays untouched, then draws every
// mark and the counts in the theme's colours now.
func (a *app) tmuxInit(ctx context.Context) error {
	var args []string
	for _, h := range tmuxHooks {
		if len(args) > 0 {
			args = append(args, ";")
		}
		cmd := fmt.Sprintf(`run-shell -b "tmux-agent %s %s%s"`, hookjob.Arg, h.command, hookjob.Guard)
		switch {
		case h.command == "sidebar keep":
			cmd = fmt.Sprintf(`if-shell -F "%s" '%s'`, sidebar.KeepNeeded, cmd)
		case h.sidebar:
			cmd = fmt.Sprintf(`if-shell -F "#{%s}" '%s'`, sidebar.OptOpen, cmd)
		case h.event == "window-renamed":
			// tmux renames a window it names after each program that
			// runs in it: that names no agent, and only an open panel
			// shows it.
			cmd = fmt.Sprintf(`if-shell -F "#{?automatic-rename,#{%s},1}" '%s'`, sidebar.OptOpen, cmd)
		case h.event == "pane-focus-out":
			// Only a pane whose agent waits on its new name or holds a
			// prompt (the user may have left a draft that held it), or
			// whose handoff waits for the user to leave: armed, or ready to
			// switch; or whose window closes once the user saw it.
			cmd = fmt.Sprintf(`if-shell -F "#{||:#{||:#{&&:#{%s},#{!=:#{%s},#{%s}}},#{%s}},#{||:#{||:#{%s},#{%s}},#{%s}}}" '%s'`, agent.OptName, agent.OptName, agent.OptNameGiven,
				agent.OptPromptHeld, agent.OptArmed, agent.OptMove, attention.OptClosing, cmd)
		}
		if h.event == "after-select-pane" {
			cmd += " ; " + sidebar.RecordLast
		}
		args = append(args, "set-hook", "-g", fmt.Sprintf("%s[%d]", h.event, hookIndex), cmd)
	}
	if _, err := a.tmux.Run(ctx, args...); err != nil {
		return err
	}
	if err := a.bindWheel(ctx); err != nil {
		return err
	}
	a.spawnScan() // subagents whose end no hook told, such as all from before
	a.spawnTokenScan()
	if scs, err := a.env.Store.Schedules(); err != nil || len(scs) > 0 {
		// The clock went at the last logout, or ran for another server.
		if err := a.syncClock(ctx); err != nil {
			a.logf("the schedules' clock: %v", err)
		}
	}
	if err := a.env.WatchAll(ctx); err != nil {
		return err
	}
	if err := a.env.FillModels(ctx); err != nil {
		return err
	}
	return a.core.Redraw(ctx)
}

// bindWheel has the wheel over the status line skip the windows a fast turn
// only passes. A binding of the user's own stays.
func (a *app) bindWheel(ctx context.Context) error {
	for _, w := range []struct {
		key, plain string
		by         int
	}{{"WheelDownStatus", "next-window", 1}, {"WheelUpStatus", "previous-window", -1}} {
		now, err := a.tmux.Output(ctx, "list-keys", "-T", "root", w.key)
		if err != nil {
			continue // unbound
		}
		if f := strings.Fields(now); f[len(f)-1] != w.plain && !strings.Contains(now, wheelCommand) {
			continue
		}
		job := fmt.Sprintf("tmux-agent %s %s '#{client_name}'", hookjob.Arg, wheelCommand)
		if _, err := a.tmux.Run(ctx, "bind-key", "-n", w.key, sidebar.WheelBinding(w.by, w.plain, job)); err != nil {
			return err
		}
	}
	return nil
}

// wheelCommand also tells a binding of tmux-agent's from the user's.
const wheelCommand = "sidebar wheel"

// TmuxHookEvents lists the events tmux-init sets, for tests.
func TmuxHookEvents() []string {
	var ev []string
	for _, h := range tmuxHooks {
		ev = append(ev, h.event)
	}
	return ev
}
