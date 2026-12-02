package bench

import (
	"context"
	"time"
)

// Attempt is what a solver reports. Patch may be left empty, in which case
// the harness takes the solver's changes from the checkout.
type Attempt struct {
	Patch    string
	CostUSD  float64
	Duration time.Duration
	Err      error
	Note     string
	Orch     *Orchestration // set by orchestrating solvers
}

// Solver is anything that can attempt a task in a checkout of its base commit.
// The checkout contains no history past the base, and never the hidden tests.
type Solver interface {
	Name() string
	Solve(ctx context.Context, in *Instance, dir string, seed int) Attempt
}
