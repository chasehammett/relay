package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

// Record is one (instance, solver, seed) result. Results files are JSONL and
// append-only, so an interrupted sweep resumes where it stopped.
type Record struct {
	InstanceID string    `json:"instance_id"`
	Solver     string    `json:"solver"`
	Seed       int       `json:"seed"`
	Time       time.Time `json:"time"`
	GradeResult
	CostUSD    float64 `json:"cost_usd"`
	SolveMS    int64   `json:"solve_ms"`
	SolveError string  `json:"solve_error,omitempty"`
	Note       string  `json:"note,omitempty"`
	ModelPatch string  `json:"model_patch"`

	Orchestration *Orchestration `json:"orchestration,omitempty"`
}

func (r Record) key() string { return fmt.Sprintf("%s\x00%s\x00%d", r.InstanceID, r.Solver, r.Seed) }

type EvalOptions struct {
	Seeds   int // repeat each (instance, solver) this many times; default 1
	Out     string
	Timeout time.Duration // per test run
	Log     io.Writer
}

// Eval runs every solver on every instance, grades each attempt against the
// hidden tests, and appends records to opts.Out. Existing records are kept
// and their combinations skipped.
func Eval(ctx context.Context, insts []Instance, solvers []Solver, o EvalOptions) ([]Record, error) {
	if o.Seeds <= 0 {
		o.Seeds = 1
	}
	done := map[string]bool{}
	var all []Record
	if prev, err := ReadJSONL[Record](o.Out); err == nil {
		for _, r := range prev {
			done[r.key()] = true
		}
		all = prev
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	f, err := os.OpenFile(o.Out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	logf := func(format string, args ...any) {
		if o.Log != nil {
			fmt.Fprintf(o.Log, format+"\n", args...)
		}
	}

	for seed := 1; seed <= o.Seeds; seed++ {
		for i := range insts {
			in := &insts[i]
			for _, s := range solvers {
				if err := ctx.Err(); err != nil {
					return all, err
				}
				rec := Record{InstanceID: in.InstanceID, Solver: s.Name(), Seed: seed}
				if done[rec.key()] {
					continue
				}
				rec = runOne(ctx, in, s, seed, o.Timeout)
				logf("%-28s %-22s seed %d  %-20s f2p %d/%d p2p %d/%d  $%.4f",
					in.InstanceID, s.Name(), seed, rec.Status, rec.F2PPassed, rec.F2PTotal, rec.P2PPassed, rec.P2PTotal, rec.CostUSD)
				if err := enc.Encode(rec); err != nil {
					return all, err
				}
				all = append(all, rec)
			}
		}
	}
	return all, nil
}

func runOne(ctx context.Context, in *Instance, s Solver, seed int, timeout time.Duration) Record {
	rec := Record{InstanceID: in.InstanceID, Solver: s.Name(), Seed: seed, Time: time.Now()}
	co, err := NewSolverCheckout(ctx, in.Repo, in.BaseCommit)
	if err != nil {
		rec.Status, rec.Error = HarnessError, err.Error()
		return rec
	}
	start := time.Now()
	a := s.Solve(ctx, in, co.Dir, seed)
	if a.Duration == 0 {
		a.Duration = time.Since(start)
	}
	patch := a.Patch
	if patch == "" {
		patch, err = WorkingDiff(ctx, co.Dir, in.BaseCommit)
	}
	co.Close()
	rec.CostUSD, rec.SolveMS, rec.Note, rec.ModelPatch = a.CostUSD, a.Duration.Milliseconds(), a.Note, patch
	rec.Orchestration = a.Orch
	if a.Err != nil {
		rec.SolveError = a.Err.Error()
	}
	if err != nil {
		rec.Status, rec.Error = HarnessError, err.Error()
		return rec
	}
	// A solver error does not skip grading: partial work is still graded.
	rec.GradeResult = Grade(ctx, in, patch, timeout)
	return rec
}

// Prediction is the official SWE-bench predictions format.
type Prediction struct {
	InstanceID      string `json:"instance_id"`
	ModelNameOrPath string `json:"model_name_or_path"`
	ModelPatch      string `json:"model_patch"`
}

// Predictions exports one solver's patches for independent grading.
func Predictions(recs []Record, solver string, seed int) []Prediction {
	var out []Prediction
	for _, r := range recs {
		if r.Solver == solver && r.Seed == seed {
			out = append(out, Prediction{InstanceID: r.InstanceID, ModelNameOrPath: "relay/" + solver, ModelPatch: r.ModelPatch})
		}
	}
	return out
}
