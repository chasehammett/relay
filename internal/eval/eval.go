package eval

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

type Options struct {
	Seeds   int // repeat each (instance, solver) this many times; default 1
	Out     string
	Timeout time.Duration // per test run
	Log     io.Writer
}

// Run runs every solver on every instance, grades each attempt against the
// hidden tests, and appends records to opts.Out. Existing records are kept
// and their combinations skipped.
func Run(ctx context.Context, insts []Instance, solvers []Solver, o Options) (all []Record, err error) {
	if o.Seeds <= 0 {
		o.Seeds = 1
	}
	all, done, err := loadResults(o.Out)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(o.Out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr // the results file is the deliverable; a failed flush must surface
		}
	}()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)

	for seed := 1; seed <= o.Seeds; seed++ {
		for i := range insts {
			for _, s := range solvers {
				if err := ctx.Err(); err != nil {
					return all, err
				}
				key := Record{InstanceID: insts[i].InstanceID, Solver: s.Name(), Seed: seed}.key()
				if done[key] {
					continue
				}
				rec := runOne(ctx, &insts[i], s, seed, o.Timeout)
				o.logRecord(rec)
				if err := enc.Encode(rec); err != nil {
					return all, err
				}
				all = append(all, rec)
			}
		}
	}
	return all, nil
}

// loadResults reads an existing results file so a rerun skips finished work.
func loadResults(path string) ([]Record, map[string]bool, error) {
	done := map[string]bool{}
	prev, err := ReadJSONL[Record](path)
	if os.IsNotExist(err) {
		return nil, done, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, r := range prev {
		done[r.key()] = true
	}
	return prev, done, nil
}

func (o Options) logRecord(r Record) {
	if o.Log == nil {
		return
	}
	fmt.Fprintf(o.Log, "%-28s %-22s seed %d  %-20s f2p %d/%d p2p %d/%d  $%.4f\n",
		r.InstanceID, r.Solver, r.Seed, r.Status, r.F2PPassed, r.F2PTotal, r.P2PPassed, r.P2PTotal, r.CostUSD)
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
