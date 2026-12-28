package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/influento/tmux-plugins/internal/hookjob"
	"github.com/influento/tmux-plugins/tmux-revive/internal/revive"
)

// hookIndex is tmux-revive's slot in each tmux hook array; tmux-agent has
// [10]. Setting an index again replaces it.
const hookIndex = 20

// saveHooks are the tmux events after which tmux-revive saves.
var saveHooks = []string{
	"session-created", "session-closed", "session-renamed", "client-session-changed",
	"window-linked", "window-unlinked", "after-rename-window", "window-layout-changed",
	"session-window-changed", "window-pane-changed",
}

// saveCommand is what each hook runs: a save in the background.
var saveCommand = fmt.Sprintf(`run-shell -b "tmux-revive %s save%s"`, hookjob.Arg, hookjob.Guard)

// optionHook saves after set-option, but only for the options a snapshot
// holds: tmux-agent sets other pane options on every agent event.
var optionHook = fmt.Sprintf(`if-shell -F "#{||:#{==:#{hook_argument_0},%s},#{==:#{hook_argument_0},automatic-rename}}" %q`,
	revive.OptCommand, fmt.Sprintf(`run-shell -b 'tmux-revive %s save%s'`, hookjob.Arg, hookjob.Guard))

// TmuxHookEvents lists the events tmux-init sets, for tests.
func TmuxHookEvents() []string {
	return append(saveHooks[:len(saveHooks):len(saveHooks)], "after-set-option")
}

// tmuxInit sets tmux-revive's hooks at its own index, so prefix r leaves no
// duplicates and tmux-agent's index stays untouched. On a server that
// already has sessions (prefix r, or the first run after an upgrade) it
// also marks the server ready and saves. It starts the scrollback timer
// and the shutdown guard.
func (a *app) tmuxInit(ctx context.Context) error {
	var args []string
	for _, ev := range saveHooks {
		args = append(args, "set-hook", "-g", fmt.Sprintf("%s[%d]", ev, hookIndex), saveCommand, ";")
	}
	args = append(args, "set-hook", "-g", fmt.Sprintf("after-set-option[%d]", hookIndex), optionHook, ";")
	args = append(args, "run-shell", "-b", "tmux-revive "+hookjob.Arg+" scrollback-loop", ";")
	args = append(args, "run-shell", "-b", "tmux-revive "+hookjob.Arg+" shutdown-guard")
	if _, err := a.tmux.RunAll(ctx, args...); err != nil {
		return err
	}
	out, err := a.tmux.Output(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil || out == "" {
		// At server start tmux.conf runs before the first session exists:
		// attach decides whether to restore, and marks the server.
		return nil
	}
	if _, ok, err := a.tmux.Option(ctx, "-g", "", revive.OptReady); err != nil || ok {
		return err
	}
	if _, err := a.tmux.Run(ctx, "set-option", "-g", revive.OptReady, "1"); err != nil {
		return err
	}
	_, err = a.r.Save(ctx, 0)
	return err
}

func (a *app) shellInit(shell string) error {
	if shell != "zsh" {
		return fmt.Errorf("shell-init: %q is not supported; only zsh", shell)
	}
	progs := revive.DefaultPrograms
	if a.getenv("TMUX") != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if v, ok, err := a.tmux.Option(ctx, "-g", "", revive.OptPrograms); err == nil && ok {
			progs = v
		}
	}
	var quoted []string
	for _, p := range strings.Fields(progs) {
		quoted = append(quoted, zshQuote(p))
	}
	fmt.Fprintf(a.stdout, zshInit, strings.Join(quoted, " "))
	return nil
}

// zshInit saves the pane's folder on each cd, outside subshells, so that
// (cd x && make) saves nothing; and saves when a restorable program starts
// (after a short wait, so the save sees it running) and when it ends.
const zshInit = `# tmux-revive: save the pane's folder on cd, and its program when one starts or ends
typeset -ga _tmux_revive_programs=(%s)
typeset -gi _tmux_revive_ran=0
_tmux_revive_save() { command tmux-revive save --settle 0.2s >/dev/null 2>&1 &! }
_tmux_revive_chpwd() { (( ZSH_SUBSHELL )) || _tmux_revive_save }
_tmux_revive_preexec() {
  local cmd=${${(z)1}[1]}
  if (( ${_tmux_revive_programs[(Ie)${cmd:t}]} )); then
    _tmux_revive_ran=1
    _tmux_revive_save
  fi
}
_tmux_revive_precmd() {
  (( _tmux_revive_ran )) || return 0
  _tmux_revive_ran=0
  _tmux_revive_save
}
autoload -Uz add-zsh-hook
add-zsh-hook chpwd _tmux_revive_chpwd
add-zsh-hook preexec _tmux_revive_preexec
add-zsh-hook precmd _tmux_revive_precmd
`

func zshQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
