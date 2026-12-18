package revive

import (
	"context"
	"sync"

	"github.com/influento/tmux-plugins/internal/typein"
)

// typeParallel is how many panes are typed into at once: shells in restored
// panes start together and can be slow.
const typeParallel = 8

// typeAll types each task's command into its pane, several panes at once.
// It returns how many were typed, and the labels of those that were not.
func (r *Reviver) typeAll(ctx context.Context, tasks []typeTask, shell string) (typed int, failed []string) {
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, typeParallel)
	)
	for _, t := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			err := typein.Shell(ctx, r.Tmux, t.pane, t.text, shell)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = append(failed, t.label)
				r.logf("not typed into %s (%s): %v", t.label, t.pane, err)
				return
			}
			typed++
		}()
	}
	wg.Wait()
	return typed, failed
}
