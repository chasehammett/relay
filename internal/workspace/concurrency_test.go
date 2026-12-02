package workspace

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

// Parallel workers create and remove worktrees at the same time. Git takes
// lock files for both, so unsynchronised calls fail intermittently under load.
func TestConcurrentWorktrees(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	r, err := Open(ctx, dir, "conc")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			wt, _, err := r.NewTask(ctx, fmt.Sprintf("t%d", i))
			if err != nil {
				errs <- err
				return
			}
			r.RemoveWorktree(ctx, wt)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
