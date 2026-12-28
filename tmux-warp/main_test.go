package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionPreservesDebugLog(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	bin := filepath.Join(dir, "tmux-warp")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	logPath := filepath.Join(dir, "debug.log")
	const want = "existing trace\n"
	if err := os.WriteFile(logPath, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), bin, "--version")
	cmd.Env = append(os.Environ(), "TMUX_WARP_DEBUG=1", "TMUX_WARP_LOG="+logPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("tmux-warp --version: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != version {
		t.Fatalf("tmux-warp --version = %q, want %q", strings.TrimSpace(string(out)), version)
	}

	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read debug log: %v", err)
	}
	if string(got) != want {
		t.Fatalf("debug log = %q, want %q", string(got), want)
	}
}
