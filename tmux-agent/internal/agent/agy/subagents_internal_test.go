package agy

import (
	"errors"
	"io"
	"strings"
	"testing"
)

type failAfterReader struct {
	data  string
	off   int
	reads int
}

func (r *failAfterReader) Read(p []byte) (int, error) {
	r.reads++
	if r.off >= len(r.data) {
		return 0, errors.New("unexpected read past first chunk")
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}

func TestReaderContainsStopsEarly(t *testing.T) {
	t.Parallel()
	// First chunk contains the match on line 1; subsequent reads would error
	// (simulating a huge file past the first buffer).
	r := &failAfterReader{
		data: "line 1 with Created the following subagent:\n" + strings.Repeat("filler\n", 100),
	}
	if !readerContains(r, createdSubagentMark) {
		t.Fatal("readerContains = false, want true")
	}
	if r.reads != 1 {
		t.Errorf("reads = %d, want 1 (should stop at first match)", r.reads)
	}

	// No match reads to EOF and returns false.
	if readerContains(io.NopCloser(strings.NewReader("no match here\nsecond line\n")), createdSubagentMark) {
		t.Fatal("readerContains(no match) = true, want false")
	}
}

func TestExtractCreatedSubagentID(t *testing.T) {
	t.Parallel()
	const id = "d677d80e-120d-4204-bd82-e4d767e596c5"
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "plain object",
			content: "Created the following subagent:\n{\"conversationId\": \"" + id + "\"}",
			want:    id,
		},
		{
			name:    "nested object before conversationId",
			content: "Created the following subagent:\n{\"meta\": {\"nested\": true}, \"conversationId\": \"" + id + "\"}\nextra",
			want:    id,
		},
		{
			name:    "closing brace inside string value",
			content: "Created the following subagent:\n{\"logAbsoluteUri\": \"file:///tmp/a}b/log\", \"conversationId\": \"" + id + "\"}",
			want:    id,
		},
		{
			name:    "truncated json",
			content: "Created the following subagent:\n{\"conversationId\": \"" + id + "\"",
			want:    "",
		},
		{
			name:    "missing marker",
			content: "{\"conversationId\": \"" + id + "\"}",
			want:    "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := extractCreatedSubagentID(tc.content); got != tc.want {
				t.Errorf("extractCreatedSubagentID = %q, want %q", got, tc.want)
			}
		})
	}
}
