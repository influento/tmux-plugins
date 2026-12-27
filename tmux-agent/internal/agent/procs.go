package agent

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/influento/tmux-plugins/internal/agentbox"
	"github.com/influento/tmux-plugins/tmux-agent/internal/parallel"
)

// proc is one process as /proc shows it.
type proc struct {
	pid, ppid int
	state     byte // R, S, T (stopped) and so on
	comm      string
	argv      []string
	start     string // when it started, in clock ticks after boot
}

// procRoot is where process information lives; tests point it elsewhere.
var procRoot = "/proc"

func readProc(pid int) (proc, error) {
	stat, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return proc{}, err
	}
	// The name sits in parentheses and may hold spaces and parentheses
	// itself; the fields after the last ")" are plain.
	open, end := bytes.IndexByte(stat, '('), bytes.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return proc{}, fmt.Errorf("process %d: malformed stat", pid)
	}
	rest := strings.Fields(string(stat[end+1:]))
	if len(rest) < 2 {
		return proc{}, fmt.Errorf("process %d: malformed stat", pid)
	}
	ppid, err := strconv.Atoi(rest[1])
	if err != nil {
		return proc{}, fmt.Errorf("process %d: parent: %w", pid, err)
	}
	p := proc{pid: pid, ppid: ppid, state: rest[0][0], comm: string(stat[open+1 : end])}
	if len(rest) > 19 {
		p.start = rest[19]
	}
	if cmdline, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cmdline")); err == nil {
		p.argv = strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00")
	}
	return p, nil
}

// bootTimeRead is the boot time bootTime read; 0 until a read worked.
var bootTimeRead atomic.Int64

// bootTime is readBootTime's result, kept once known: a failed read must
// not leave a long-lived watcher without it.
func bootTime() int64 {
	if t := bootTimeRead.Load(); t != 0 {
		return t
	}
	t := readBootTime()
	if t != 0 {
		bootTimeRead.Store(t)
	}
	return t
}

// readBootTime is when the machine started, in unix seconds; 0 when unknown.
func readBootTime() int64 {
	data, err := os.ReadFile(filepath.Join(procRoot, "stat"))
	if err != nil {
		return 0
	}
	for l := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(l, "btime "); ok {
			n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64) // 0 when garbled
			return n
		}
	}
	return 0
}

// clockTicks is USER_HZ, the unit of a process's start time: 100 on Linux.
const clockTicks = 100

// startUnix is when process p started, in unix seconds; 0 when unknown.
func startUnix(p proc) int64 {
	ticks, err := strconv.ParseInt(p.start, 10, 64)
	if err != nil {
		return 0
	}
	boot := bootTime()
	if boot == 0 {
		return 0
	}
	return boot + ticks/clockTicks
}

// isStopped reports whether process pid is stopped by a signal now.
func isStopped(pid int) bool {
	p, err := readProc(pid)
	return err == nil && p.state == 'T'
}

// launcherName is tmux-agent's own process name. The launcher puts the
// agent's name in its argv[0], so it is told apart by this.
const launcherName = "tmux-agent"

// isAgentProc reports whether p is an agent's process: its name is one of
// names, or, for a script run by an interpreter (an npm-installed claude
// runs as node), the program in its first argument is. A zombie, one that
// exited and waits for its parent to read its end, is none.
func isAgentProc(p proc, names []string) bool {
	if p.comm == launcherName || p.state == 'Z' {
		return false
	}
	if slices.Contains(names, p.comm) {
		return true
	}
	return len(p.argv) > 1 && isInterpreter(p) && slices.Contains(names, filepath.Base(p.argv[1]))
}

// interpreters are the process names of programs that can run an agent's
// script, without a version at the end (python3.14).
var interpreters = []string{"node", "node-MainThread", "nodejs", "bun", "deno", "python", "ruby", "perl", "sh", "bash", "dash", "zsh"}

// isInterpreter reports whether p, which has an argv[0], is an
// interpreter's process. Either name tells: a program can rename its main
// thread, whose name is the process's, and whoever starts it can put
// another name in argv[0].
func isInterpreter(p proc) bool {
	return slices.ContainsFunc([]string{p.comm, filepath.Base(p.argv[0])}, func(name string) bool {
		return slices.Contains(interpreters, strings.TrimRight(name, "0123456789."))
	})
}

// agentArgs returns the arguments the agent process p was started with:
// what follows the agent's program in its command line.
func agentArgs(p proc, names []string) []string {
	if len(p.argv) > 1 && !slices.Contains(names, filepath.Base(p.argv[0])) && slices.Contains(names, filepath.Base(p.argv[1])) {
		return p.argv[2:] // a script and its interpreter
	}
	if len(p.argv) > 0 {
		return p.argv[1:]
	}
	return nil
}

// inPane is process pid and the processes above it up to its pane's first
// process, a child of the tmux server; nil when pid runs in no pane of
// server, or the walk cannot read a process. Only these are a hook's: one
// run outside every pane (a test's, under the agent that runs the test)
// must not take an agent above it for its own.
func inPane(pid, server int) []proc {
	var chain []proc
	for pid > 1 && server > 0 {
		p, err := readProc(pid)
		if err != nil {
			return nil
		}
		chain = append(chain, p)
		if p.ppid == server {
			return chain
		}
		pid = p.ppid
	}
	return nil
}

// nearestAgentArgs returns the arguments of the nearest agent process from
// pid up to, not including, stop (0 for none), in pid's pane of server. ok
// is false when there is none.
func nearestAgentArgs(pid int, names []string, stop, server int) (args []string, ok bool) {
	for _, p := range inPane(pid, server) {
		if p.pid == stop {
			break
		}
		if isAgentProc(p, names) {
			return agentArgs(p, names), true
		}
	}
	return nil, false
}

// hasAgentBelow reports whether pid, or a process below it, is an agent
// process. A stopped one counts: it can go on. tree maps a pid to its
// children.
func hasAgentBelow(pid int, names []string, tree map[int][]proc) bool {
	return firstAgentBelow(pid, names, tree) != 0
}

// runsAgentBelow reports whether an agent process at or below pid runs,
// not stopped: only then does an agent, not a shell, read the terminal.
func runsAgentBelow(pid int, names []string, tree map[int][]proc) bool {
	return firstBelow(pid, tree, func(p proc) bool { return isAgentProc(p, names) && p.state != 'T' }) != 0
}

// OwnerRuns reports whether a process named owner, an agent's command,
// runs at or below pid, not stopped. It is the core's Core.OwnerRuns.
func OwnerRuns(pid int, owner string) bool {
	tree := processTree()
	return tree != nil && runsAgentBelow(pid, []string{owner}, tree)
}

// firstBelow is the pid of the first process at or below pid, breadth
// first, that ok accepts; 0 for none.
func firstBelow(pid int, tree map[int][]proc, ok func(proc) bool) int {
	if p, err := readProc(pid); err == nil && ok(p) {
		return pid
	}
	for queue := []int{pid}; len(queue) > 0; queue = queue[1:] {
		for _, c := range tree[queue[0]] {
			if ok(c) {
				return c.pid
			}
			queue = append(queue, c.pid)
		}
	}
	return 0
}

// agentName is the name of the agent process p: its process name, or for
// a script run by an interpreter, its program's.
func agentName(p proc, names []string) string {
	if slices.Contains(names, p.comm) || len(p.argv) < 2 {
		return p.comm
	}
	return filepath.Base(p.argv[1])
}

// nestedProcs returns, in no order, the agent processes below the pane's
// agent: the first agent process at or below pid. Only those with no
// other agent process between them and it count; what runs inside one of
// them is its own.
func nestedProcs(pid int, names []string, tree map[int][]proc) []proc {
	top := firstAgentBelow(pid, names, tree)
	if top == 0 {
		return nil
	}
	var runs []proc
	for queue := []int{top}; len(queue) > 0; queue = queue[1:] {
		for _, c := range tree[queue[0]] {
			if isAgentProc(c, names) {
				runs = append(runs, c)
				continue
			}
			queue = append(queue, c.pid)
		}
	}
	return runs
}

// firstAgentBelow is the pid of the first agent process at or below pid,
// breadth first; 0 for none.
func firstAgentBelow(pid int, names []string, tree map[int][]proc) int {
	return firstBelow(pid, tree, func(p proc) bool { return isAgentProc(p, names) })
}

// nearestAgentPid is the pid of the nearest agent process from pid up, in
// pid's pane of server; 0 for none.
func nearestAgentPid(pid int, names []string, server int) int {
	for _, p := range inPane(pid, server) {
		if isAgentProc(p, names) {
			return p.pid
		}
	}
	return 0
}

// processTree reads every process and maps each pid to its children; nil
// when the process table cannot be read.
func processTree() map[int][]proc {
	des, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	// One after the other took 18 ms for 600 processes, at the end of each
	// turn, under tmux-agent's lock.
	procs := parallel.Map(des, func(de os.DirEntry) proc { // pid 0: none read
		pid, err := strconv.Atoi(de.Name())
		if err != nil {
			return proc{}
		}
		p, err := readProc(pid)
		if err != nil {
			return proc{}
		}
		return p
	})
	tree := map[int][]proc{}
	for _, p := range procs {
		if p.pid != 0 {
			tree[p.ppid] = append(tree[p.ppid], p)
		}
	}
	return tree
}

// agentAncestors counts the agent processes from pid up to, not including,
// stop (the launcher; 0 for none), or to init. It stops counting at max.
func agentAncestors(pid int, names []string, stop, max int) int {
	n := 0
	for pid > 1 && pid != stop && n < max {
		p, err := readProc(pid)
		if err != nil {
			break
		}
		if isAgentProc(p, names) {
			n++
		}
		pid = p.ppid
	}
	return n
}

// NestedHook reports whether the hook process runs under an agent that was
// started inside another one, such as a `claude -p` run as a tool: it
// inherits the outer pane and run, and its hooks would take them over. A
// hook counts for a run only when its nearest agent process is the run's
// own, so two agent processes between the hook and the launcher (or its
// pane's first process) mean nested. So does a run (the launcher) not
// above the hook at all: an agent the run started outlived the process
// between them, as a Stop hook's run does when the hook's timeout kills
// its process group, and sends its last hooks from under init.
func NestedHook(names []string, run, server int) bool {
	if len(names) == 0 {
		return false
	}
	return nestedFrom(os.Getppid(), names, run, server)
}

// hookSpread is how far apart, in clock ticks (USER_HZ, 100 a second on
// Linux), an agent starts the hooks of one event: it starts them together.
const hookSpread = clockTicks

// childrenOf returns the current direct children of pid. It reads
// /proc/<pid>/task/*/children and readProc on each listed pid to avoid a
// full /proc scan, falling back to processTree when task/*/children is
// unavailable (kernels without CONFIG_PROC_CHILDREN or synthetic test trees).
func childrenOf(pid int) []proc {
	if kids, ok := procChildren(pid); ok {
		return kids
	}
	return processTree()[pid]
}

// procChildren reads pid's direct children from /proc/<pid>/task/*/children.
// ok is false when task/*/children cannot be read, so the caller falls back
// to processTree.
func procChildren(pid int) ([]proc, bool) {
	taskDir := filepath.Join(procRoot, strconv.Itoa(pid), "task")
	tasks, err := os.ReadDir(taskDir)
	if err != nil || len(tasks) == 0 {
		return nil, false
	}
	var (
		out     []proc
		seen    map[int]bool
		readAny bool
	)
	for _, t := range tasks {
		data, err := os.ReadFile(filepath.Join(taskDir, t.Name(), "children"))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, false
		}
		readAny = true
		for _, field := range strings.Fields(string(data)) {
			cpid, err := strconv.Atoi(field)
			if err != nil {
				continue
			}
			if seen == nil {
				seen = make(map[int]bool)
			}
			if seen[cpid] {
				continue
			}
			seen[cpid] = true
			p, err := readProc(cpid)
			if err != nil || p.ppid != pid {
				continue
			}
			out = append(out, p)
		}
	}
	if !readAny {
		return nil, false
	}
	return out, true
}

// otherHooks reports the pids of hooks the agent started with the calling
// hook (whose parent is pid), for the same event, that still run: other
// children of the agent process that started within hookSpread of the
// calling hook's own. Claude Code ends a turn only after its last Stop
// hook, and one can take the turn on. A background shell that started that
// close to the turn's end counts too; it is rare, and costs only a later
// done. Only an agent in the hook's pane of server has them: a hook run
// below some other agent (a test's, under that agent's Stop hook) is not
// one of its hooks.
func otherHooks(pid int, names []string, server int) []int {
	var own proc // the child of the agent the calling hook runs in
	chain := inPane(pid, server)
	for i := 0; i+1 < len(chain); i++ {
		if isAgentProc(chain[i+1], names) {
			own = chain[i]
			break
		}
	}
	started, err := strconv.ParseInt(own.start, 10, 64)
	if own.pid == 0 || err != nil {
		return nil
	}
	var out []int
	for _, c := range childrenOf(own.ppid) {
		at, err := strconv.ParseInt(c.start, 10, 64)
		if c.pid == own.pid || c.state == 'Z' || err != nil || at < started-hookSpread || at > started+hookSpread {
			continue
		}
		out = append(out, c.pid)
	}
	return out
}

// nestedFrom is NestedHook for a hook whose parent is pid.
func nestedFrom(pid int, names []string, run, server int) bool {
	n := 0
	for _, p := range inPane(pid, server) {
		if p.pid == run {
			return n >= 2
		}
		if isAgentProc(p, names) {
			n++
		}
	}
	return n >= 2 || run > 0
}

// OneShotHook reports whether the hook process runs under a one-turn run
// of agent a, such as claude -p started without the launcher.
func OneShotHook(a Agent, names []string, run, server int) bool {
	o, ok := a.(OneShotter)
	if !ok || len(names) == 0 {
		return false
	}
	args, ok := nearestAgentArgs(os.Getppid(), names, run, server)
	return ok && o.OneShot(args)
}

// CallerInAgent reports whether the calling process runs below an agent
// process of the pane whose first process is panePid: a tool call of
// that pane's agent.
func (e *Env) CallerInAgent(panePid int) bool {
	chain := inPane(os.Getppid(), e.server())
	if len(chain) == 0 || chain[len(chain)-1].pid != panePid {
		return false
	}
	names := e.Registry.ProcessNames()
	return slices.ContainsFunc(chain, func(p proc) bool { return isAgentProc(p, names) })
}

// ByAgent reports whether an agent runs the calling process, whose pane's
// first process is panePid (0 outside tmux): it is below an agent process,
// or in the box of one of tmux-agent's, where a background job stays once
// its parent is gone. Any other caller is the user.
func (e *Env) ByAgent(panePid int) bool {
	if panePid == 0 && InsideAgent(e.Registry.ProcessNames()) || panePid != 0 && e.CallerInAgent(panePid) {
		return true
	}
	path, err := agentbox.CgroupOf(procRoot, "self")
	if err != nil {
		e.logf("caller: %v", err) // the process tree alone, then
		return false
	}
	return e.inAgentBox(path)
}

// inAgentBox reports whether the cgroup path is in the box of an agent
// tmux-agent started, or below it.
func (e *Env) inAgentBox(path string) bool {
	box := agentbox.InCgroup(path)
	if box == "" {
		return false
	}
	_, ok, err := e.Store.LoadBox(box)
	if err != nil {
		e.logf("caller: %v", err)
	}
	return ok
}

// InsideAgent reports whether the calling process runs under an agent
// process, which a launcher started from an agent's tool call does: it
// must leave the pane to the outer run.
func InsideAgent(names []string) bool {
	if len(names) == 0 {
		return false
	}
	return agentAncestors(os.Getppid(), names, 0, 1) >= 1
}
