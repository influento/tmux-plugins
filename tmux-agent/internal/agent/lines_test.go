package agent

import (
	"bufio"
	"slices"
	"strings"
	"testing"
)

func TestEachLineSkipsLongLines(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", MaxLine+10)
	multiChunk := strings.Repeat("y", 5<<10)
	in := "one\n" + long + "\ntwo\n" + multiChunk + "\nlast"
	var got []string
	err := EachLine(bufio.NewReaderSize(strings.NewReader(in), 4<<10), func(l []byte) {
		got = append(got, strings.TrimSuffix(string(l), "\n"))
	})
	want := []string{"one", "two", multiChunk, "last"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("lines = %d %.40q (%v), want %d", len(got), got, err, len(want))
	}
}

func TestEachLineUntilStopsEarly(t *testing.T) {
	t.Parallel()
	in := "one\ntwo\nthree\n"
	var got []string
	err := EachLineUntil(bufio.NewReaderSize(strings.NewReader(in), 16), func(l []byte) bool {
		got = append(got, strings.TrimSuffix(string(l), "\n"))
		return len(got) < 2
	})
	want := []string{"one", "two"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("lines = %q (%v), want %q", got, err, want)
	}
}

func TestDiscardLine(t *testing.T) {
	t.Parallel()
	r := bufio.NewReaderSize(strings.NewReader(strings.Repeat("a", 100)+"\nnext\n"), 16)
	DiscardLine(r)
	var got []string
	if err := EachLine(r, func(l []byte) {
		got = append(got, strings.TrimSuffix(string(l), "\n"))
	}); err != nil {
		t.Fatalf("EachLine: %v", err)
	}
	if !slices.Equal(got, []string{"next"}) {
		t.Errorf("got = %q, want [next]", got)
	}
}
