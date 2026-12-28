package tmuxtest

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// SelfMain lets a test binary stand in for the program under test: started
// with envVar=1 it runs main and exits with its code; otherwise it runs the
// tests. Call it from TestMain.
func SelfMain(m *testing.M, envVar string, main func() int) {
	if os.Getenv(envVar) == "1" {
		os.Exit(main())
	}
	// Started by the code under test as the program (a background
	// notifier from an in-process test, say), the binary would run the
	// tests again, and they would start it again. go test always passes
	// -test. flags; a run with arguments and none of them is not a test run.
	if len(os.Args) > 1 && !slices.ContainsFunc(os.Args[1:], isTestFlag) {
		fmt.Fprintf(os.Stderr, "%s: not a test run (no -test. flags) and %s is not 1: refusing to run the tests\n", os.Args[0], envVar)
		os.Exit(2)
	}
	Main(m)
}

// Main runs the tests with none of the user's tmux server and folders in
// the test process's own environment: code under test that reads it would
// act on them, as a sweep that takes the panes of the prompts held there for
// closed ones and removes them. Call it from TestMain (SelfMain does).
func Main(m *testing.M) {
	os.Exit(runApart(m))
}

func runApart(m *testing.M) int {
	dir, err := os.MkdirTemp("", "tmuxtest-main")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := map[string]string{"XDG_RUNTIME_DIR": dir, "XDG_STATE_HOME": dir, "TMUX": "", "TMUX_PANE": ""}
	for k, v := range env {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

func isTestFlag(arg string) bool {
	return strings.HasPrefix(arg, "-test.") || strings.HasPrefix(arg, "--test.")
}

// InstallSelf puts the test binary into the sandbox as name, and sets
// envVar=1 so that every run of name in the sandbox, from a tmux hook, a
// pane or a stub, runs SelfMain's main: the code under test, built with
// the test's own flags (the race detector included). Call it before the
// server starts: the server keeps the environment it started with.
//
// Under -race, every such run writes its race reports to a file, and the
// test fails if any appear. The runs also skip the race runtime's 1 s
// sleep at exit, which would push every hook past its time budget.
func (s *Sandbox) InstallSelf(tb testing.TB, name, envVar string) {
	tb.Helper()
	exe, err := os.Executable()
	if err != nil {
		tb.Fatal(err)
	}
	// Hard-link (with a copy fallback across filesystems) rather than symlink
	// so os.Executable() and /proc/<pid>/stat comm keep name instead of the
	// test binary's name.
	if err := installBinary(filepath.Join(s.Bin, name), exe); err != nil {
		tb.Fatalf("install %s: %v", name, err)
	}
	s.Setenv(envVar, "1")
	if s.raceDir != "" {
		return // one report folder for every program in the sandbox
	}
	s.raceDir = filepath.Join(s.Dir, "race")
	if err := os.MkdirAll(s.raceDir, 0o700); err != nil {
		tb.Fatal(err)
	}
	opts := strings.TrimSpace(os.Getenv("GORACE") + " atexit_sleep_ms=0 log_path=" + filepath.Join(s.raceDir, "report"))
	s.Setenv("GORACE", opts)
	dir := s.raceDir
	tb.Cleanup(func() { checkRaces(tb, dir) })
}

// installBinary hard-links src to dst, falling back to a copy when they
// live on different filesystems.
func installBinary(dst, src string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }() // only read from
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// checkRaces fails the test with every race report a sandbox run left.
func checkRaces(tb testing.TB, dir string) {
	tb.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "report.*"))
	if err != nil {
		tb.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			tb.Fatal(err)
		}
		tb.Errorf("a program in the sandbox reported a race (%s):\n%s", filepath.Base(f), b)
	}
}
