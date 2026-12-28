package parallel

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestMapKeepsTheOrder(t *testing.T) {
	t.Parallel()
	in := make([]int, 1000)
	want := make([]int, len(in))
	for i := range in {
		in[i], want[i] = i, i*2
	}
	if got := Map(in, func(i int) int { return i * 2 }); !slices.Equal(got, want) {
		t.Errorf("Map = %v", got)
	}
	if got := Map(nil, func(i int) int { return i }); len(got) != 0 {
		t.Errorf("Map of nothing = %v", got)
	}
}

// caught is what Map panicked with; it fails the test when Map returned.
func caught(t *testing.T, in []int, f func(int) int) (r any) {
	t.Helper()
	defer func() {
		if r = recover(); r == nil {
			t.Fatal("Map returned after f panicked")
		}
	}()
	Map(in, f)
	return nil
}

func TestMapPassesAPanicToItsCaller(t *testing.T) {
	t.Parallel()
	boom := func(i int) int {
		if i == 2 {
			panic("boom")
		}
		return i
	}
	t.Run("with the worker's stack", func(t *testing.T) {
		t.Parallel()
		got := fmt.Sprint(caught(t, []int{1, 2, 3}, boom))
		for _, want := range []string{"boom", "TestMapPassesAPanicToItsCaller"} {
			if !strings.Contains(got, want) {
				t.Errorf("the panic %q does not name %q", got, want)
			}
		}
	})
	t.Run("once through a Map in a Map", func(t *testing.T) {
		t.Parallel()
		got := fmt.Sprint(caught(t, []int{1, 2, 3}, func(i int) int {
			return Map([]int{i}, boom)[0]
		}))
		if n := strings.Count(got, "[running]:"); n != 1 || !strings.Contains(got, "boom") {
			t.Errorf("the panic has %d stacks, want the one of boom's worker: %q", n, got)
		}
	})
}
