// Package proc reads the process table: the agent processes of a pane and of
// a hook, and what runs in an agent's box, its systemd scope.
package proc

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/influento/tmux-plugins/internal/foreground"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
	"github.com/influento/tmux-plugins/tmux-agent/internal/parallel"
)

// Proc is one process as /proc shows it.
type Proc struct {
	PID, PPID int
	State     byte // R, S, T (stopped) and so on
	Comm      string
	Argv      []string
	Start     string // when it started, in clock ticks after boot
}

// Tree maps a pid to its children.
type Tree map[int][]Proc

// Root is where process information lives; tests point it elsewhere.
var Root = "/proc"

func ReadProc(pid int) (Proc, error) {
	st, err := foreground.ReadStat(Root, pid)
	if err != nil {
		return Proc{}, err
	}
	p := Proc{PID: st.PID, PPID: st.PPID, State: st.State, Comm: st.Comm, Start: st.Start}
	if cmdline, err := os.ReadFile(filepath.Join(Root, strconv.Itoa(pid), "cmdline")); err == nil {
		p.Argv = strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00")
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
	data, err := os.ReadFile(filepath.Join(Root, "stat"))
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

// StartUnix is when process p started, in unix seconds; 0 when unknown.
func StartUnix(p Proc) int64 {
	ticks, err := strconv.ParseInt(p.Start, 10, 64)
	if err != nil {
		return 0
	}
	boot := bootTime()
	if boot == 0 {
		return 0
	}
	return boot + ticks/foreground.ClockTicks
}

// IsStopped reports whether process pid is stopped by a signal now.
func IsStopped(pid int) bool {
	p, err := ReadProc(pid)
	return err == nil && p.State == 'T'
}

// Lives reports whether process pid, started at start (clock ticks
// after boot), runs: a pid with another start is another process by now,
// and a zombie has ended.
func Lives(pid int, start string) bool {
	p, err := ReadProc(pid)
	return err == nil && p.Start == start && p.State != 'Z'
}

// LauncherName is tmux-agent's own process name. The launcher puts the
// agent's name in its argv[0], so it is told apart by this.
const LauncherName = "tmux-agent"

// IsAgentProc reports whether p is an agent's process: its name is one of
// names, or, for a script run by an interpreter (an npm-installed claude
// runs as node), the program in its first argument is. A zombie, one that
// exited and waits for its parent to read its end, is none.
func IsAgentProc(p Proc, names []string) bool {
	if p.Comm == LauncherName || p.State == 'Z' {
		return false
	}
	if slices.Contains(names, p.Comm) {
		return true
	}
	return len(p.Argv) > 1 && isInterpreter(p) && slices.Contains(names, filepath.Base(p.Argv[1]))
}

// interpreters are the process names of programs that can run an agent's
// script, without a version at the end (python3.14).
var interpreters = []string{"node", "node-MainThread", "nodejs", "bun", "deno", "python", "ruby", "perl", "sh", "bash", "dash", "zsh"}

// isInterpreter reports whether p, which has an argv[0], is an
// interpreter's process. Either name tells: a program can rename its main
// thread, whose name is the process's, and whoever starts it can put
// another name in argv[0].
func isInterpreter(p Proc) bool {
	return slices.ContainsFunc([]string{p.Comm, filepath.Base(p.Argv[0])}, func(name string) bool {
		return slices.Contains(interpreters, strings.TrimRight(name, "0123456789."))
	})
}

// AgentArgs returns the arguments the agent process p was started with:
// what follows the agent's program in its command line.
func AgentArgs(p Proc, names []string) []string {
	if len(p.Argv) > 1 && !slices.Contains(names, filepath.Base(p.Argv[0])) && slices.Contains(names, filepath.Base(p.Argv[1])) {
		return p.Argv[2:] // a script and its interpreter
	}
	if len(p.Argv) > 0 {
		return p.Argv[1:]
	}
	return nil
}

// inPane is process pid and the processes above it up to its pane's first
// process, a child of the tmux server; nil when pid runs in no pane of
// server, or the walk cannot read a process. Only these are a hook's: one
// run outside every pane (a test's, under the agent that runs the test)
// must not take an agent above it for its own.
func inPane(pid, server int) []Proc {
	var chain []Proc
	for pid > 1 && server > 0 {
		p, err := ReadProc(pid)
		if err != nil {
			return nil
		}
		chain = append(chain, p)
		if p.PPID == server {
			return chain
		}
		pid = p.PPID
	}
	return nil
}

// NearestAgentArgs returns the arguments of the nearest agent process from
// pid up to, not including, stop (0 for none), in pid's pane of server. ok
// is false when there is none.
func NearestAgentArgs(pid int, names []string, stop, server int) (args []string, ok bool) {
	for _, p := range inPane(pid, server) {
		if p.PID == stop {
			break
		}
		if IsAgentProc(p, names) {
			return AgentArgs(p, names), true
		}
	}
	return nil, false
}

// HasAgentBelow reports whether pid, or a process below it, is an agent
// process. A stopped one counts: it can go on.
func HasAgentBelow(pid int, names []string, tree Tree) bool {
	return FirstAgentBelow(pid, names, tree) != 0
}

// RunsAgentBelow reports whether an agent process at or below pid runs,
// not stopped: only then does an agent, not a shell, read the terminal.
func RunsAgentBelow(pid int, names []string, tree Tree) bool {
	return firstBelow(pid, tree, func(p Proc) bool { return IsAgentProc(p, names) && p.State != 'T' }) != 0
}

// OwnerRuns reports whether a process named owner, an agent's command,
// runs at or below pid, not stopped. It is the core's Core.OwnerRuns.
func OwnerRuns(pid int, owner string) bool {
	tree := ProcessTree()
	return tree != nil && RunsAgentBelow(pid, []string{owner}, tree)
}

// firstBelow is the pid of the first process at or below pid, breadth
// first, that ok accepts; 0 for none.
func firstBelow(pid int, tree Tree, ok func(Proc) bool) int {
	if p, err := ReadProc(pid); err == nil && ok(p) {
		return pid
	}
	for queue := []int{pid}; len(queue) > 0; queue = queue[1:] {
		for _, c := range tree[queue[0]] {
			if ok(c) {
				return c.PID
			}
			queue = append(queue, c.PID)
		}
	}
	return 0
}

// AgentName is the name of the agent process p: its process name, or for
// a script run by an interpreter, its program's.
func AgentName(p Proc, names []string) string {
	if slices.Contains(names, p.Comm) || len(p.Argv) < 2 {
		return p.Comm
	}
	return filepath.Base(p.Argv[1])
}

// NestedProcs returns, in no order, the agent processes below the pane's
// agent: the first agent process at or below pid. Only those with no
// other agent process between them and it count; what runs inside one of
// them is its own.
func NestedProcs(pid int, names []string, tree Tree) []Proc {
	top := FirstAgentBelow(pid, names, tree)
	if top == 0 {
		return nil
	}
	var runs []Proc
	for queue := []int{top}; len(queue) > 0; queue = queue[1:] {
		for _, c := range tree[queue[0]] {
			if IsAgentProc(c, names) {
				runs = append(runs, c)
				continue
			}
			queue = append(queue, c.PID)
		}
	}
	return runs
}

// FirstAgentBelow is the pid of the first agent process at or below pid,
// breadth first; 0 for none.
func FirstAgentBelow(pid int, names []string, tree Tree) int {
	return firstBelow(pid, tree, func(p Proc) bool { return IsAgentProc(p, names) })
}

// NearestAgentPid is the pid of the nearest agent process from pid up, in
// pid's pane of server; 0 for none.
func NearestAgentPid(pid int, names []string, server int) int {
	for _, p := range inPane(pid, server) {
		if IsAgentProc(p, names) {
			return p.PID
		}
	}
	return 0
}

// ProcessTree reads every process and maps each pid to its children; nil
// when the process table cannot be read.
func ProcessTree() Tree {
	des, err := os.ReadDir(Root)
	if err != nil {
		return nil
	}
	// One after the other took 18 ms for 600 processes, at the end of each
	// turn, under tmux-agent's lock.
	procs := parallel.Map(des, func(de os.DirEntry) Proc { // pid 0: none read
		pid, err := strconv.Atoi(de.Name())
		if err != nil {
			return Proc{}
		}
		p, err := ReadProc(pid)
		if err != nil {
			return Proc{}
		}
		return p
	})
	tree := Tree{}
	for _, p := range procs {
		if p.PID != 0 {
			tree[p.PPID] = append(tree[p.PPID], p)
		}
	}
	return tree
}

// agentAncestors counts the agent processes from pid up to, not including,
// stop (the launcher; 0 for none), or to init. It stops counting at limit.
func agentAncestors(pid int, names []string, stop, limit int) int {
	n := 0
	for pid > 1 && pid != stop && n < limit {
		p, err := ReadProc(pid)
		if err != nil {
			break
		}
		if IsAgentProc(p, names) {
			n++
		}
		pid = p.PPID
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
const hookSpread = foreground.ClockTicks

// childrenOf returns the current direct children of pid. It reads
// /proc/<pid>/task/*/children and ReadProc on each listed pid to avoid a
// full /proc scan, falling back to ProcessTree when task/*/children is
// unavailable (kernels without CONFIG_PROC_CHILDREN or synthetic test trees).
func childrenOf(pid int) []Proc {
	if kids, ok := procChildren(pid); ok {
		return kids
	}
	return ProcessTree()[pid]
}

// procChildren reads pid's direct children from /proc/<pid>/task/*/children.
// ok is false when task/*/children cannot be read, so the caller falls back
// to ProcessTree.
func procChildren(pid int) ([]Proc, bool) {
	cpids, ok := foreground.ChildPIDs(Root, pid)
	if !ok {
		return nil, false
	}
	var out []Proc
	for _, cpid := range cpids {
		p, err := ReadProc(cpid)
		if err != nil || p.PPID != pid {
			continue
		}
		out = append(out, p)
	}
	return out, true
}

// OtherHooks reports the pids of hooks the agent started with the calling
// hook (whose parent is pid), for the same event, that still run: other
// children of the agent process that started within hookSpread of the
// calling hook's own. Claude Code ends a turn only after its last Stop
// hook, and one can take the turn on. A background shell that started that
// close to the turn's end counts too; it is rare, and costs only a later
// done. Only an agent in the hook's pane of server has them: a hook run
// below some other agent (a test's, under that agent's Stop hook) is not
// one of its hooks.
func OtherHooks(pid int, names []string, server int) []int {
	var own Proc // the child of the agent the calling hook runs in
	chain := inPane(pid, server)
	for i := 0; i+1 < len(chain); i++ {
		if IsAgentProc(chain[i+1], names) {
			own = chain[i]
			break
		}
	}
	started, err := strconv.ParseInt(own.Start, 10, 64)
	if own.PID == 0 || err != nil {
		return nil
	}
	var out []int
	for _, c := range childrenOf(own.PPID) {
		at, err := strconv.ParseInt(c.Start, 10, 64)
		if c.PID == own.PID || c.State == 'Z' || err != nil || at < started-hookSpread || at > started+hookSpread {
			continue
		}
		out = append(out, c.PID)
	}
	return out
}

// nestedFrom is NestedHook for a hook whose parent is pid.
func nestedFrom(pid int, names []string, run, server int) bool {
	n := 0
	for _, p := range inPane(pid, server) {
		if p.PID == run {
			return n >= 2
		}
		if IsAgentProc(p, names) {
			n++
		}
	}
	return n >= 2 || run > 0
}

// OneShotHook reports whether the hook process runs under a one-turn run
// of agent a, such as claude -p started without the launcher.
func OneShotHook(a spec.Agent, names []string, run, server int) bool {
	o, ok := a.(spec.OneShotter)
	if !ok || len(names) == 0 {
		return false
	}
	args, ok := NearestAgentArgs(os.Getppid(), names, run, server)
	return ok && o.OneShot(args)
}

// CallerInAgent reports whether the calling process runs below an agent
// process, one of names, of the pane of server whose first process is
// panePid: a tool call of that pane's agent.
func CallerInAgent(panePid int, names []string, server int) bool {
	chain := inPane(os.Getppid(), server)
	if len(chain) == 0 || chain[len(chain)-1].PID != panePid {
		return false
	}
	return slices.ContainsFunc(chain, func(p Proc) bool { return IsAgentProc(p, names) })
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
