// Package parallel runs one function over a list, several items at once.
package parallel

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// most bounds the items at once, so one command does not take every
// processor of a machine that runs many agents.
const most = 8

// Map is f of each item of in, in the order of in.
func Map[T, R any](in []T, f func(T) R) []R {
	out := make([]R, len(in))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), most, len(in)) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < len(in); i = int(next.Add(1)) - 1 {
				out[i] = f(in[i])
			}
		})
	}
	wg.Wait()
	return out
}
