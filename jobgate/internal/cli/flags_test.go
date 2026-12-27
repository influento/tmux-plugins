package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/influento/tmux-plugins/jobgate/internal/gate"
)

// inProcess runs jobgate in the test process, with folders of its own.
func inProcess(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	env := map[string]string{"HOME": dir, "XDG_RUNTIME_DIR": filepath.Join(dir, "run"), "XDG_STATE_HOME": filepath.Join(dir, "state")}
	var out, errs bytes.Buffer
	a := &App{
		Stdout: &out, Stderr: &errs, Getenv: func(k string) string { return env[k] },
		Proc: quietProc(t, dir), RuntimeBase: filepath.Join(dir, "base"), Cgroup: filepath.Join(dir, "no-cgroup"),
		Limits: gate.DefaultLimits,
	}
	code = a.Main(args)
	return code, out.String(), errs.String()
}

func TestInvalidArgsExit2(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args string
		want string // in the message
	}{
		{"status extra", `"extra"`},
		{"status --json extra", `"extra"`},
		{"stats extra", `"extra"`},
		{"log extra --json", `"extra"`},
		{"log --since 0s", "--since"},
		{"log --since -1h", "--since"},
		{"run --exclusive --max 0s -- echo ran", "--max"},
		{"run --exclusive --max -1s -- echo ran", "--max"},
		{"run --wait-max 0s -- echo ran", "--wait-max"},
		{"run --wait-max -1s -- echo ran", "--wait-max"},
		{"status --nope", "-nope"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := inProcess(t, strings.Fields(tc.args)...)
			if code != 2 || stdout != "" || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit 2, no stdout, and %s in stderr", code, stdout, stderr, tc.want)
			}
		})
	}
}

func TestCommandHelpExits0(t *testing.T) {
	t.Parallel()
	for cmd, flagName := range map[string]string{"run": "-wait-max", "status": "-json", "stats": "-json", "log": "-since"} {
		for _, help := range []string{"--help", "-h"} {
			t.Run(cmd+" "+help, func(t *testing.T) {
				t.Parallel()
				code, stdout, stderr := inProcess(t, cmd, help)
				if code != 0 || stderr != "" || !strings.Contains(stdout, flagName) {
					t.Errorf("exit %d, stdout %q, stderr %q; want exit 0, no stderr, and %s in stdout", code, stdout, stderr, flagName)
				}
			})
		}
	}
}
