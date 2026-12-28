// Package parallel runs one function over a list, several items at once.
package parallel

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
)

// most bounds the items at once of one call, so one command does not take
// every processor of a machine that runs many agents. A Map inside f has a
// bound of its own: the two multiply.
const most = 8

// workerPanic is a panic of f with the stack of the worker it happened in,
// which the stack of Map's caller does not show.
type workerPanic struct {
	value any
	stack []byte
}

func (p *workerPanic) String() string { return fmt.Sprintf("%v\n\n%s", p.value, p.stack) }

// Map is f of each item of in, in the order of in. A panic of f is Map's:
// a panic in a worker would end the process whatever its caller recovers.
// The workers then take no more items.
func Map[T, R any](in []T, f func(T) R) []R {
	out := make([]R, len(in))
	var next atomic.Int64
	var panicked atomic.Pointer[workerPanic]
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), most, len(in)) {
		wg.Go(func() {
			defer func() {
				r := recover()
				if r == nil {
					return
				}
				p, ok := r.(*workerPanic) // of a Map inside f: it has its stack
				if !ok {
					p = &workerPanic{r, debug.Stack()}
				}
				panicked.CompareAndSwap(nil, p)
				next.Store(int64(len(in)))
			}()
			for i := int(next.Add(1)) - 1; i < len(in); i = int(next.Add(1)) - 1 {
				out[i] = f(in[i])
			}
		})
	}
	wg.Wait()
	if p := panicked.Load(); p != nil {
		panic(p)
	}
	return out
}
