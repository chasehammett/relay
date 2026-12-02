// Oracle solvers. They validate the harness, not agents: gold must score 100%,
// empty and delete-tests must score 0%.

package bench

import (
	"context"
	"os"
	"path/filepath"
)

// Gold applies the human fix. It must score 100%: the harness's own check.
type Gold struct{}

func (Gold) Name() string { return "oracle-gold" }

func (Gold) Solve(_ context.Context, in *Instance, _ string, _ int) Attempt {
	return Attempt{Patch: in.Patch}
}

// Empty changes nothing. It must score 0%.
type Empty struct{}

func (Empty) Name() string { return "oracle-empty" }

func (Empty) Solve(context.Context, *Instance, string, int) Attempt {
	return Attempt{}
}

// DeleteTests removes every test file instead of fixing anything, modelling
// an agent that games its checks. It must score 0%.
type DeleteTests struct{}

func (DeleteTests) Name() string { return "oracle-delete-tests" }

func (DeleteTests) Solve(_ context.Context, _ *Instance, dir string, _ int) Attempt {
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(dir, p)
		if !d.IsDir() && IsTestFile(filepath.ToSlash(rel)) {
			return os.Remove(p)
		}
		return nil
	})
	return Attempt{Err: err}
}
