// Command jobgate runs a heavy job when the machine has room for it, and a
// precise measurement while no other job runs. jobgate --help tells how.
package main

import (
	"os"

	"github.com/influento/tmux-plugins/internal/agentbox"
	"github.com/influento/tmux-plugins/jobgate/internal/cli"
	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// version is set at build time: -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	a := &cli.App{
		Version: version, Stdout: os.Stdout, Stderr: os.Stderr,
		Getenv: os.Getenv, Proc: "/proc", RuntimeBase: "/run/user", Cgroup: agentbox.CgroupRoot,
		Limits: gate.DefaultLimits,
	}
	os.Exit(a.Main(os.Args[1:]))
}
