package revive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/influento/tmux-plugins/internal/lockfile"
	"github.com/influento/tmux-plugins/internal/typein"
)

// typeParallel is how many panes are typed into at once: shells in restored
// panes start together and can be slow.
const typeParallel = 8

// typeAll types each task's command into its pane, several panes at once.
// It returns how many were typed, and the labels of those that were not, in
// the order of tasks.
func (r *Reviver) typeAll(ctx context.Context, todo typing) (typed int, failed []string) {
	tasks := todo.Tasks
	var (
		wg   sync.WaitGroup
		sem  = make(chan struct{}, typeParallel)
		errs = make([]error, len(tasks))
	)
	for i, t := range tasks {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			errs[i] = typein.Shell(ctx, r.Tmux, t.Pane, t.Text, todo.Shell)
		})
	}
	wg.Wait()
	for i, t := range tasks {
		if errs[i] != nil {
			failed = append(failed, t.Label)
			r.logf("not typed into %s (%s): %v", t.Label, t.Pane, errs[i])
			continue
		}
		typed++
	}
	return typed, failed
}

// unfinished is a restore whose layout exists, as attach hands it to the
// process that types its commands.
type unfinished struct {
	Report Report
	Typing typing
	Err    string // what failed so far, for the log
}

// handOff gives the typing of a restore to TypeLater, with save, the file
// that holds the save lock.
func (r *Reviver) handOff(save *os.File, rep Report, todo typing, err error) error {
	u := unfinished{Report: rep, Typing: todo}
	if err != nil {
		u.Err = err.Error()
	}
	rest, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return r.TypeLater(save, rest)
}

// FinishRestore is the end of a restore that Attach handed to this process
// through TypeLater: it types the commands, logs the restore and saves.
// lock is the file that holds the save lock, as this process inherited it;
// rest is what TypeLater got.
func (r *Reviver) FinishRestore(ctx context.Context, lock uintptr, rest []byte) error {
	unlock, err := lockfile.Inherit(lock, r.lockPath("save"))
	if err != nil {
		return fmt.Errorf("finish restore: %w", err)
	}
	var u unfinished
	if err := json.Unmarshal(rest, &u); err != nil {
		unlock()
		return fmt.Errorf("finish restore: %w", err)
	}
	u.Report.Typed, u.Report.NotTyped = r.typeAll(ctx, u.Typing)
	unlock()
	var failed error
	if u.Err != "" {
		failed = errors.New(u.Err)
	}
	r.logRestore(u.Report, failed)
	return r.saveRestored(ctx)
}
