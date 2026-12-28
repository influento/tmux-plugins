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
// It returns how many were typed, and the labels of those that were not, in
// the order of tasks.
func (r *Reviver) typeAll(ctx context.Context, tasks []typeTask, shell string) (typed int, failed []string) {
	var (
		wg   sync.WaitGroup
		sem  = make(chan struct{}, typeParallel)
		errs = make([]error, len(tasks))
	)
	for i, t := range tasks {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			errs[i] = typein.Shell(ctx, r.Tmux, t.pane, t.text, shell)
		})
	}
	wg.Wait()
	for i, t := range tasks {
		if errs[i] != nil {
			failed = append(failed, t.label)
			r.logf("not typed into %s (%s): %v", t.label, t.pane, errs[i])
			continue
		}
		typed++
	}
	return typed, failed
}
