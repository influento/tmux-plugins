package agy

import (
	"bytes"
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
