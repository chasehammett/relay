// Throwaway clones: full ones for mining and grading, history-truncated ones for solvers.

package bench

import (
	"context"
	"os"
	"path/filepath"
)

// Checkout is a throwaway clone of the source repo at one commit. Clones
// (not worktrees) keep every branch a solver creates out of the source repo.
type Checkout struct {
	Dir  string
	root string
}

// NewCheckout clones src (sharing its object store, so it is fast) and
// detaches at commit. The clone gets a neutral identity so solvers can commit.
func NewCheckout(ctx context.Context, src, commit string) (*Checkout, error) {
	root, err := os.MkdirTemp("", "relay-bench-*")
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "repo")
	co := &Checkout{Dir: dir, root: root}
	steps := [][]string{
		{"clone", "-q", "--shared", "--no-checkout", src, dir},
	}
	for _, s := range steps {
		if _, err := git(ctx, "", s...); err != nil {
			co.Close()
			return nil, err
		}
	}
	for _, s := range [][]string{
		{"checkout", "-q", "--detach", commit},
		{"config", "user.name", "relay-bench"},
		{"config", "user.email", "relay-bench@localhost"},
	} {
		if _, err := git(ctx, dir, s...); err != nil {
			co.Close()
			return nil, err
		}
	}
	return co, nil
}

func (c *Checkout) Close() { _ = os.RemoveAll(c.root) }

// NewSolverCheckout builds the workspace a solver sees: the base commit and
// its ancestors only. Objects are copied, not shared, so commits after the
// base (which include the human fix) do not exist in it at all. A plain clone
// would let an agent read the answer with `git log --all`.
func NewSolverCheckout(ctx context.Context, src, base string) (*Checkout, error) {
	root, err := os.MkdirTemp("", "relay-solve-*")
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "repo")
	co := &Checkout{Dir: dir, root: root}
	if _, err := git(ctx, "", "init", "-q", "-b", "main", dir); err != nil {
		co.Close()
		return nil, err
	}
	steps := [][]string{
		{"fetch", "-q", "--no-tags", "--upload-pack", "git -c uploadpack.allowAnySHA1InWant=true upload-pack", src, base},
		{"checkout", "-q", "-B", "main", "FETCH_HEAD"},
		{"config", "user.name", "relay-bench"},
		{"config", "user.email", "relay-bench@localhost"},
	}
	for _, s := range steps {
		if _, err := git(ctx, dir, s...); err != nil {
			co.Close()
			return nil, err
		}
	}
	_ = os.Remove(filepath.Join(dir, ".git", "FETCH_HEAD"))
	return co, nil
}
