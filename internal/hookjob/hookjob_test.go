package hookjob

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestRunCrashLog(t *testing.T) {
	t.Cleanup(func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })

	dir := filepath.Join(t.TempDir(), "nested", "dir")
	crashLog := filepath.Join(dir, "log")

	code := Run([]string{"save"}, crashLog, func(io.Writer) int { return 0 }, func(string) {
		t.Error("unexpected log call")
	})
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if fi, err := os.Stat(dir); err != nil {
		t.Fatalf("parent dir not created: %v", err)
	} else if fi.Mode().Perm() != 0o700 {
		t.Errorf("parent dir mode = %o, want 700", fi.Mode().Perm())
	}
	if fi, err := os.Stat(crashLog); err != nil {
		t.Fatalf("crash log not created: %v", err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("crash log mode = %o, want 600", fi.Mode().Perm())
	}

	// A symlink at crashLog is refused (O_NOFOLLOW) and does not break Run.
	linkDir := t.TempDir()
	target := filepath.Join(linkDir, "target")
	link := filepath.Join(linkDir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{"save"}, link, func(io.Writer) int { return 0 }, func(string) {}); code != 0 {
		t.Fatalf("symlink code = %d, want 0", code)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("symlink target created: %v", err)
	}
}

func TestRunOutput(t *testing.T) {
	cases := []struct {
		name string
		cmd  []string
		out  string
		code int
		want string
	}{
		{
			name: "silent zero",
			cmd:  []string{"save"},
			code: 0,
			want: "",
		},
		{
			name: "whitespace only zero",
			cmd:  []string{"save"},
			out:  "  \r\n\t\n ",
			code: 0,
			want: "",
		},
		{
			name: "single line zero",
			cmd:  []string{"sidebar", "follow"},
			out:  "hello\n",
			code: 0,
			want: "tmux hook sidebar follow: hello",
		},
		{
			name: "no trailing newline with nonzero exit",
			cmd:  []string{"save"},
			out:  "lock busy",
			code: 2,
			want: "tmux hook save: lock busy; exit 2",
		},
		{
			name: "multiline output flattened with nonzero exit",
			cmd:  []string{"save"},
			out:  "first line\r\n\n  second line  \nthird line",
			code: 1,
			want: "tmux hook save: first line; second line; third line; exit 1",
		},
		{
			name: "silent nonzero exit",
			cmd:  []string{"save"},
			code: 3,
			want: "tmux hook save: exit 3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			code := Run(tc.cmd, "", func(w io.Writer) int {
				_, _ = io.WriteString(w, tc.out)
				return tc.code
			}, func(line string) {
				got = append(got, line)
			})
			if code != 0 {
				t.Fatalf("Run() = %d, want 0", code)
			}
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("logf called with %q, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("logf = %q, want [%q]", got, tc.want)
			}
			if strings.ContainsAny(got[0], "\r\n") {
				t.Errorf("log line contains newline: %q", got[0])
			}
		})
	}
}

func TestRunPanic(t *testing.T) {
	t.Run("output without newline and panic includes folded stack", func(t *testing.T) {
		var got []string
		code := Run([]string{"save"}, "", func(w io.Writer) int {
			fmt.Fprint(w, "partial output")
			panic("boom")
		}, func(line string) {
			got = append(got, line)
		})
		if code != 0 {
			t.Fatalf("Run() = %d, want 0", code)
		}
		if len(got) != 1 {
			t.Fatalf("logf calls = %d, want 1", len(got))
		}
		line := got[0]
		if strings.ContainsAny(line, "\r\n") {
			t.Fatalf("log line contains newline: %q", line)
		}
		const wantPrefix = "tmux hook save: partial output; panic: boom; "
		if !strings.HasPrefix(line, wantPrefix) {
			t.Errorf("line = %q, want prefix %q", line, wantPrefix)
		}
		if !strings.Contains(line, "goroutine ") || !strings.Contains(line, "TestRunPanic") {
			t.Errorf("line missing folded stack trace: %q", line)
		}
	})

	t.Run("multiline panic value flattened", func(t *testing.T) {
		var got []string
		code := Run([]string{"save"}, "", func(io.Writer) int {
			panic("bad\nstate")
		}, func(line string) {
			got = append(got, line)
		})
		if code != 0 {
			t.Fatalf("Run() = %d, want 0", code)
		}
		if len(got) != 1 {
			t.Fatalf("logf calls = %d, want 1", len(got))
		}
		line := got[0]
		if strings.ContainsAny(line, "\r\n") {
			t.Fatalf("log line contains newline: %q", line)
		}
		const wantPrefix = "tmux hook save: panic: bad; state; "
		if !strings.HasPrefix(line, wantPrefix) {
			t.Errorf("line = %q, want prefix %q", line, wantPrefix)
		}
		if !strings.Contains(line, "goroutine ") {
			t.Errorf("line missing folded stack trace: %q", line)
		}
	})
}
