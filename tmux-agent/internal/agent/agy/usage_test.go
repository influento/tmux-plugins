package agy

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadTailLinesShortRead(t *testing.T) {
	t.Parallel()
	const data = "first\nsecond"
	// Stale size larger than actual reader length simulates truncation between Stat and ReadAt.
	lines := readTailLines(bytes.NewReader([]byte(data)), int64(len(data)+32), contextTail)
	if len(lines) != 2 || string(lines[0]) != "first" || string(lines[1]) != "second" {
		t.Fatalf("off=0 short read = %q, want [\"first\" \"second\"]", lines)
	}

	// Partial read with off > 0 drops the cut first line and leaves no trailing zero bytes.
	const bigger = "head\nkeep1\nkeep2"
	lines = readTailLines(bytes.NewReader([]byte(bigger)), int64(len(bigger)+10), 24)
	if len(lines) != 2 || string(lines[0]) != "keep1" || string(lines[1]) != "keep2" {
		t.Fatalf("off>0 short read = %q, want [\"keep1\" \"keep2\"]", lines)
	}

	// File truncated before off yields no zero bytes.
	lines = readTailLines(bytes.NewReader([]byte("x")), 100, 10)
	for _, l := range lines {
		if bytes.Contains(l, []byte{0}) {
			t.Fatalf("truncated past off returned zero bytes: %q", lines)
		}
	}
}

func TestReadUsageSkipsLongLines(t *testing.T) {
	t.Parallel()
	var a Agy
	p := filepath.Join(t.TempDir(), "transcript.jsonl")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	line1 := `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-06T23:10:18Z","model":"gemini-4-neon-medium","input_tokens":1000,"cache_read_tokens":0,"output_tokens":100}` + "\n"
	line2 := `{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-06T23:10:19Z","model":"gemini-4-neon-medium","input_tokens":2000,"cache_read_tokens":0,"output_tokens":200}` + "\n"
	if _, err := f.WriteString(line1); err != nil {
		t.Fatal(err)
	}
	chunk := strings.Repeat("x", 1<<20)
	for range 17 {
		if _, err := f.WriteString(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.WriteString("\n" + line2); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := a.ReadUsage(p, 0, nil)
	if err != nil {
		t.Fatalf("ReadUsage: %v", err)
	}
	if len(got.Calls) != 2 || got.Calls[0].Tokens.Input != 1000 || got.Calls[1].Tokens.Input != 2000 {
		t.Errorf("Calls = %+v, want 2 calls around oversized line", got.Calls)
	}
}

func TestBrainDir(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		transcript  string
		wantBrain   string
		wantSession string
	}{
		{
			name:        "standard transcript",
			transcript:  "/state/brain/conv-a/.system_generated/logs/transcript.jsonl",
			wantBrain:   "/state/brain",
			wantSession: "conv-a",
		},
		{
			name:        "full transcript",
			transcript:  "/state/brain/conv-a/.system_generated/logs/transcript_full.jsonl",
			wantBrain:   "/state/brain",
			wantSession: "conv-a",
		},
		{
			name:        "custom parent directory",
			transcript:  "/tmp/dir/conv-a/.system_generated/logs/transcript.jsonl",
			wantBrain:   "/tmp/dir",
			wantSession: "conv-a",
		},
		{
			name:       "empty",
			transcript: "",
		},
		{
			name:       "outside layout",
			transcript: "/elsewhere/transcript.jsonl",
		},
		{
			name:       "wrong subdirs",
			transcript: "/state/brain/conv-a/other/logs/transcript.jsonl",
		},
		{
			name:       "missing session at root",
			transcript: "/.system_generated/logs/transcript.jsonl",
		},
		{
			name:       "missing session relative",
			transcript: ".system_generated/logs/transcript.jsonl",
		},
		{
			name:       "parent traversal session",
			transcript: "../.system_generated/logs/transcript.jsonl",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotBrain, gotSession := brainDir(tc.transcript)
			if gotBrain != tc.wantBrain || gotSession != tc.wantSession {
				t.Errorf("brainDir(%q) = (%q, %q), want (%q, %q)", tc.transcript, gotBrain, gotSession, tc.wantBrain, tc.wantSession)
			}
		})
	}
}
