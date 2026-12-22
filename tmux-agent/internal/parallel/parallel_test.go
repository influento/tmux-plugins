package parallel

import (
	"slices"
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
