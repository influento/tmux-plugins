// Command jobgate runs a heavy job when the machine has room for it, and a
// precise measurement while the other agents' boxes are capped. jobgate
// --help tells how.
package main

import (
	"fmt"
	"os"
	"os/user"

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
		Limits: gate.DefaultLimits, UserHome: accountHome,
	}
	os.Exit(a.Main(os.Args[1:]))
}

// accountHome is the home folder in the user's account. os.UserHomeDir
// does not do: it only reads HOME.
func accountHome() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" {
		return "", fmt.Errorf("user %s has no home folder", u.Uid)
	}
	return u.HomeDir, nil
}
