package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/influento/tmux-plugins/internal/agentbox"
	"github.com/influento/tmux-plugins/tmux-agent/internal/attention"
	"github.com/influento/tmux-plugins/tmux-agent/internal/events"
	"github.com/influento/tmux-plugins/tmux-agent/internal/store"
)

// escapedMinAge is how old a process that left a live agent's tree must be
// to count: a tool call's helper that exits within it never shows.
const escapedMinAge = 60 * time.Second

// BoxProcess is one non-agent process running inside an agent's systemd scope.
type BoxProcess struct {
	PID     int    `json:"pid"`
	PPID    int    `json:"ppid,omitempty"`
	Comm    string `json:"comm"`
	Command string `json:"command"`
	Cwd     string `json:"cwd,omitempty"`
	Started int64  `json:"started,omitempty"` // unix seconds
}

// BoxInfo is one systemd scope in agents.slice and its non-agent processes.
type BoxInfo struct {
	Box       string       `json:"box"`
	Detached  bool         `json:"detached"`
	Agent     string       `json:"agent,omitempty"`
	SessionID string       `json:"session_id,omitempty"`
	Window    string       `json:"window,omitempty"`
	WindowID  string       `json:"window_id,omitempty"`
	ReviveID  string       `json:"revive_id,omitempty"`
	Server    string       `json:"server,omitempty"`
	Session   string       `json:"session,omitempty"`
	Pane      string       `json:"pane,omitempty"`
	Cwd       string       `json:"cwd,omitempty"`
	Started   int64        `json:"started,omitempty"`
	Processes []BoxProcess `json:"processes"`
}

// boxSliceDir returns the agents.slice directory for this Env: e.BoxSlice if
// configured, else discovered from /proc/self/cgroup when a user systemd bus
// is reachable in this environment.
func (e *Env) boxSliceDir() string {
	if e.BoxSlice != "" {
		return e.BoxSlice
	}
	if !hasUserBus(e.getenv) {
		return ""
	}
	self, err := agentbox.CgroupOf(procRoot, "self")
	if err != nil {
		return ""
	}
	return agentbox.SliceDir(agentbox.CgroupRoot, self)
}

func hasUserBus(getenv func(string) string) bool {
	if getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return true
	}
	if rt := getenv("XDG_RUNTIME_DIR"); rt != "" {
		if _, err := os.Stat(filepath.Join(rt, "bus")); err == nil {
			return true
		}
	}
	return false
}

// formatProcCommand returns a compact, readable command line for p.
func formatProcCommand(p proc) string {
	if len(p.argv) == 0 || (len(p.argv) == 1 && p.argv[0] == "") {
		return p.comm
	}
	parts := make([]string, 0, len(p.argv))
	for i, arg := range p.argv {
		if i == 0 {
			// A proctitle (`sshd: user@pts/0`) is no path.
			switch {
			case arg == "":
				arg = p.comm
			case !strings.ContainsFunc(arg, unicode.IsSpace):
				arg = filepath.Base(arg)
			}
		}
		arg = strings.TrimSpace(strings.ReplaceAll(arg, "\n", " "))
		if arg == "" {
			continue
		}
		parts = append(parts, arg)
	}
	if len(parts) == 0 {
		return p.comm
	}
	return strings.Join(parts, " ")
}

// isHelperProc reports whether p is tmux-agent itself (not the box's launcher
// or an agent process).
func isHelperProc(p proc) bool {
	if p.comm == launcherName {
		return true
	}
	return len(p.argv) > 0 && filepath.Base(p.argv[0]) == launcherName
}

// BoxProcesses returns the non-agent processes currently running in box.
// It excludes the box's launcher, tmux-agent helper processes (such as
// notify/watch) and their descendants, and zombies. While the agent process
// runs under the launcher, it also excludes the agent and its descendants,
// and a process that escaped the agent's tree until it is escapedMinAge old.
func (e *Env) BoxProcesses(box string) ([]BoxProcess, error) {
	procs, _, err := e.boxProcesses(box, false)
	return procs, err
}

// boxProcesses with all lists the agent's descendants and escaped processes
// of any age too: what a caller that stops a box's processes needs.
func (e *Env) boxProcesses(box string, all bool) (procs []BoxProcess, launcherAlive bool, err error) {
	sliceDir := e.boxSliceDir()
	if sliceDir == "" || !agentbox.Valid(box) {
		return nil, false, nil
	}
	pids, err := agentbox.PIDs(sliceDir, box)
	if err != nil || len(pids) == 0 {
		return nil, false, err
	}
	byPID := make(map[int]proc, len(pids))
	for _, pid := range pids {
		p, err := readProc(pid)
		if err != nil || p.state == 'Z' {
			continue
		}
		byPID[pid] = p
	}
	boxPID, _ := agentbox.BoxPID(box)
	var agentNames []string
	if e.Registry != nil {
		agentNames = append(e.Registry.ProcessNames(), e.Registry.CommandNames()...)
	}

	// Exclude the launcher (tmux-agent at boxPID), tmux-agent helper
	// processes and all their descendants (e.g. tmux-agent notify ->
	// notify-send), and the main agent process directly under the launcher.
	excluded := map[int]bool{}
	helperRoots := map[int]bool{}
	agentRoots := map[int]bool{}
	if p, ok := byPID[boxPID]; ok && isHelperProc(p) {
		excluded[boxPID] = true
		launcherAlive = true
	}
	for pid, p := range byPID {
		if excluded[pid] {
			continue
		}
		if isHelperProc(p) {
			excluded[pid] = true
			helperRoots[pid] = true
			continue
		}
		if launcherAlive && p.ppid == boxPID && isAgentProc(p, agentNames) {
			excluded[pid] = true
			agentRoots[pid] = true
		}
	}
	if len(helperRoots) > 0 || (!all && len(agentRoots) > 0) {
		for pid := range byPID {
			if excluded[pid] {
				continue
			}
			seen := map[int]bool{pid: true}
			for cur := byPID[pid].ppid; cur > 1 && !seen[cur]; {
				seen[cur] = true
				if helperRoots[cur] || (!all && agentRoots[cur]) {
					excluded[pid] = true
					break
				}
				parent, ok := byPID[cur]
				if !ok {
					break
				}
				cur = parent.ppid
			}
		}
	}

	now := e.now()
	out := make([]BoxProcess, 0, len(byPID))
	for _, pid := range pids {
		p, ok := byPID[pid]
		if !ok || excluded[pid] {
			continue
		}
		started := startUnix(p)
		// An unknown start counts as old: hiding it could lose it.
		if !all && len(agentRoots) > 0 && started > 0 && now.Sub(time.Unix(started, 0)) < escapedMinAge {
			continue
		}
		cwd, _ := os.Readlink(filepath.Join(procRoot, strconv.Itoa(pid), "cwd"))
		out = append(out, BoxProcess{
			PID:     pid,
			PPID:    p.ppid,
			Comm:    p.comm,
			Command: formatProcCommand(p),
			Cwd:     cwd,
			Started: started,
		})
	}
	return out, launcherAlive, nil
}

// serverFormat names one run of one tmux server, as BoxMeta.Server does.
const serverFormat = "#{socket_path}:#{pid}"

// recordBox persists metadata for box so it remains tied to its session and
// window after the agent exits.
func (e *Env) recordBox(ctx context.Context, box, agentName, sessionID, pane, cwd string) {
	if e.Store == nil || box == "" || !store.ValidName(box) {
		return
	}
	meta, _, err := e.Store.LoadBox(box)
	if err != nil {
		e.logf("box meta %s: %v", box, err) // written anew from what is known now
	}
	meta.Box = box
	if agentName != "" {
		meta.Agent = agentName
	}
	if sessionID != "" {
		meta.SessionID = sessionID
	}
	if pane != "" {
		meta.Pane = pane
		if e.Tmux != nil {
			out, err := e.Tmux.Output(ctx, "display-message", "-p", "-t", pane,
				"#{window_name}\x1f#{window_id}\x1f#{session_name}\x1f"+serverFormat+"\x1f#{@revive_id}")
			if err == nil {
				f := strings.SplitN(out, "\x1f", 5)
				if len(f) == 5 && f[1] != "" {
					meta.Window, meta.WindowID, meta.Session, meta.Server, meta.ReviveID = f[0], f[1], f[2], f[3], f[4]
				}
			}
		}
	}
	if cwd != "" {
		meta.Cwd = cwd
	}
	if meta.Started == 0 {
		meta.Started = e.now().Unix()
	}
	if err := e.Store.SaveBox(meta); err != nil {
		e.logf("box meta %s: %v", box, err)
	}
}

// updateBoxWindow updates the saved window name for every box currently
// associated with windowID on this tmux server: window ids recur after a
// restart and on other servers.
func (e *Env) updateBoxWindow(ctx context.Context, windowID, windowName string) {
	if e.Store == nil || windowID == "" || windowName == "" {
		return
	}
	server, err := e.Tmux.Output(ctx, "display-message", "-p", serverFormat)
	if err != nil {
		e.logf("boxes of window %s: %v", windowID, err)
		return
	}
	boxes, err := e.Store.ListBoxes()
	if err != nil {
		e.logf("boxes of window %s: %v", windowID, err) // the others still count
	}
	for _, m := range boxes {
		if m.Server == server && m.WindowID == windowID && m.Window != windowName {
			m.Window = windowName
			if err := e.Store.SaveBox(m); err != nil {
				e.logf("box meta %s: %v", m.Box, err)
			}
		}
	}
}

type liveBoxPane struct {
	pane, box, agent, sessionID, window, windowID, session, cwd string
}

// liveBoxPanes reads every tmux pane that currently has @agent_box set.
func (e *Env) liveBoxPanes(ctx context.Context) (map[string]liveBoxPane, error) {
	if e.Tmux == nil {
		return map[string]liveBoxPane{}, nil
	}
	out, err := e.Tmux.Output(ctx, "list-panes", "-a", "-F",
		strings.Join([]string{
			"#{pane_id}", "#{" + attention.OptBox + "}", "#{" + optAgent + "}",
			"#{" + optSession + "}", "#{window_name}", "#{window_id}",
			"#{session_name}", "#{" + optCwd + "}",
		}, "\x1f"))
	if err != nil {
		return nil, err
	}
	res := map[string]liveBoxPane{}
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "\x1f", 8)
		if len(f) < 8 || f[1] == "" {
			continue
		}
		res[f[1]] = liveBoxPane{
			pane: f[0], box: f[1], agent: f[2], sessionID: f[3],
			window: f[4], windowID: f[5], session: f[6], cwd: f[7],
		}
	}
	return res, nil
}

// pruneBoxes returns the boxes list gives, and deletes the metadata of every
// other one. A box exists before its record does, so the records are read
// before list runs: a box made meanwhile keeps its record, with no lock.
func (e *Env) pruneBoxes(list func() ([]string, error)) ([]string, error) {
	var saved []string
	if e.Store != nil {
		saved, _ = e.Store.BoxNames()
	}
	names, err := list()
	if err != nil {
		return nil, err
	}
	for _, box := range saved {
		if !slices.Contains(names, box) {
			if _, err := e.Store.DeleteBox(box); err != nil {
				e.logf("delete box %s: %v", box, err)
			}
		}
	}
	return names, nil
}

// ListBoxes lists every live and detached box in agents.slice with its
// non-agent processes, with all as boxProcesses takes it. Detached boxes with
// no remaining processes are omitted.
func (e *Env) ListBoxes(ctx context.Context, all bool) ([]BoxInfo, error) {
	sliceDir := e.boxSliceDir()
	if sliceDir == "" {
		return nil, nil
	}
	names, err := e.pruneBoxes(func() ([]string, error) { return agentbox.List(sliceDir) })
	if err != nil {
		return nil, err
	}
	panes, err := e.liveBoxPanes(ctx)
	if err != nil {
		return nil, err
	}
	var out []BoxInfo
	for _, name := range names {
		procs, launcherAlive, err := e.boxProcesses(name, all)
		if err != nil {
			continue
		}
		lp, isLive := panes[name]
		// A box whose launcher is still alive belongs to a live agent on
		// another tmux server — never treat it as detached on this server.
		if !isLive && launcherAlive {
			continue
		}
		if !isLive && len(procs) == 0 {
			continue
		}
		var meta store.BoxMeta
		if e.Store != nil {
			meta, _, _ = e.Store.LoadBox(name)
		}
		info := BoxInfo{
			Box:       name,
			Detached:  !isLive,
			Agent:     or(lp.agent, meta.Agent),
			SessionID: or(lp.sessionID, meta.SessionID),
			Window:    or(lp.window, meta.Window),
			WindowID:  or(lp.windowID, meta.WindowID),
			ReviveID:  meta.ReviveID,
			Server:    meta.Server,
			Session:   or(lp.session, meta.Session),
			Pane:      or(lp.pane, meta.Pane),
			Cwd:       or(lp.cwd, meta.Cwd),
			Started:   meta.Started,
			Processes: procs,
		}
		if info.Started == 0 {
			for _, p := range procs {
				if p.Started > 0 && (info.Started == 0 || p.Started < info.Started) {
					info.Started = p.Started
				}
			}
		}
		if info.Cwd == "" {
			for _, p := range procs {
				if p.Cwd != "" && p.Cwd != "/" {
					info.Cwd = p.Cwd
					break
				}
			}
		}
		if info.Processes == nil {
			info.Processes = []BoxProcess{}
		}
		out = append(out, info)
	}
	return out, nil
}

// KillBox kills every process in a detached box and deletes its metadata record.
// It refuses to kill a box whose launcher process is still alive, or may be.
func (e *Env) KillBox(ctx context.Context, box string) error {
	sliceDir := e.boxSliceDir()
	if sliceDir == "" {
		return fmt.Errorf("box: no agents.slice on this machine")
	}
	_, launcherAlive, err := e.boxProcesses(box, false)
	if err != nil {
		return fmt.Errorf("box: cannot tell whether %s has a live agent launcher: %w", box, err)
	}
	if launcherAlive {
		return fmt.Errorf("box: %s still has a live agent launcher", box)
	}
	if err := agentbox.Kill(ctx, sliceDir, box); err != nil {
		return err
	}
	if e.Store != nil {
		_, _ = e.Store.DeleteBox(box)
	}
	return nil
}

// GiveBox moves every non-agent process from srcBox into dstBox and returns
// the processes that were moved.
func (e *Env) GiveBox(ctx context.Context, srcBox, dstBox string) ([]BoxProcess, error) {
	sliceDir := e.boxSliceDir()
	if sliceDir == "" {
		return nil, fmt.Errorf("box: no agents.slice on this machine")
	}
	if srcBox == dstBox {
		return nil, fmt.Errorf("box: source and target are the same box %s", srcBox)
	}
	procs, err := e.BoxProcesses(srcBox)
	if err != nil {
		return nil, err
	}
	if len(procs) == 0 {
		return nil, fmt.Errorf("box: no processes to move in %s", srcBox)
	}
	pids := make([]int, len(procs))
	for i, p := range procs {
		pids[i] = p.PID
	}
	if err := agentbox.Move(sliceDir, dstBox, pids); err != nil {
		return nil, err
	}
	return procs, nil
}

// MainCommands summarizes a box's processes into distinct top-level command
// names (processes whose parent is not also in procs, falling back to all
// procs), in start order, capped at limit.
func MainCommands(procs []BoxProcess, limit int) []string {
	inBox := make(map[int]bool, len(procs))
	for _, p := range procs {
		inBox[p.PID] = true
	}
	var tops []BoxProcess
	for _, p := range procs {
		if !inBox[p.PPID] {
			tops = append(tops, p)
		}
	}
	if len(tops) == 0 {
		tops = procs
	}
	var out []string
	for _, p := range tops {
		name := p.Comm
		if len(p.Command) > 0 {
			if first, _, ok := strings.Cut(p.Command, " "); ok && first != "" {
				name = first
			} else {
				name = p.Command
			}
		}
		if name == "" || slices.Contains(out, name) {
			continue
		}
		out = append(out, name)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// notifyLeftover checks whether box still holds non-agent processes at session
// end; if so, it logs a box.leftover event and invokes NotifyLeftover without
// killing the processes or blocking exit.
func (e *Env) notifyLeftover(a Agent, l live, box string) {
	if box == "" {
		return
	}
	procs, err := e.BoxProcesses(box)
	if err != nil || len(procs) == 0 {
		return
	}
	win := l.windowName
	if win == "" && e.Store != nil {
		if m, ok, _ := e.Store.LoadBox(box); ok && m.Window != "" {
			win = m.Window
		}
	}
	if win == "" {
		win = box
	}
	cmds := MainCommands(procs, 4)
	reason := strings.Join(cmds, ", ")
	if a != nil {
		e.emitFor(l, events.Event{Kind: events.BoxLeftover, Agent: a.Name(), Session: l.session, Window: win, Reason: reason})
	}
	if e.NotifyLeftover != nil {
		e.NotifyLeftover(win, box, procs)
	}
}
