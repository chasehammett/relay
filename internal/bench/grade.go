package bench

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Grade outcomes, most specific first.
const (
	Resolved        = "resolved"
	EmptyPatch      = "empty_patch"       // solver changed nothing
	ApplyFailed     = "apply_failed"      // solver patch does not apply to base
	TestPatchFailed = "test_patch_failed" // hidden tests do not apply on top (harness/instance problem)
	F2PFailed       = "fail_to_pass_failed"
	P2PFailed       = "pass_to_pass_failed" // fixed the issue but broke something else
	HarnessError    = "harness_error"
)

type GradeResult struct {
	Resolved   bool     `json:"resolved"`
	Status     string   `json:"status"`
	F2PPassed  int      `json:"f2p_passed"`
	F2PTotal   int      `json:"f2p_total"`
	P2PPassed  int      `json:"p2p_passed"`
	P2PTotal   int      `json:"p2p_total"`
	FailedF2P  []string `json:"failed_f2p,omitempty"`
	FailedP2P  []string `json:"failed_p2p,omitempty"`
	Overridden []string `json:"overridden_test_files,omitempty"` // solver edits to hidden test files, discarded
	Error      string   `json:"error,omitempty"`
}

// Grade applies the solver's patch and then the hidden tests to a fresh
// checkout of the base commit, runs the tests, and checks both lists.
// Nothing from the solver's workspace is reused.
func Grade(ctx context.Context, in *Instance, modelPatch string, timeout time.Duration) GradeResult {
	r := GradeResult{F2PTotal: len(in.FailToPass), P2PTotal: len(in.PassToPass)}
	co, err := NewCheckout(ctx, in.Repo, in.BaseCommit)
	if err != nil {
		r.Status, r.Error = HarnessError, err.Error()
		return r
	}
	defer co.Close()

	kept, dropped := FilterHiddenTests(modelPatch, in.TestPatch)
	r.Overridden = dropped
	if err := ApplyPatch(ctx, co.Dir, kept); err != nil {
		r.Status, r.Error = ApplyFailed, err.Error()
		return r
	}
	if err := ApplyPatch(ctx, co.Dir, in.TestPatch); err != nil {
		r.Status, r.Error = TestPatchFailed, err.Error()
		return r
	}
	run, err := RunTests(ctx, co.Dir, in.testCmd(), in.parser(), timeout)
	if err != nil {
		r.Status, r.Error = HarnessError, fmt.Sprintf("running tests: %v", err)
		return r
	}
	for _, t := range in.FailToPass {
		if run.Results[t] == Pass {
			r.F2PPassed++
		} else {
			r.FailedF2P = append(r.FailedF2P, t)
		}
	}
	for _, t := range in.PassToPass {
		if run.Results[t] == Pass {
			r.P2PPassed++
		} else {
			r.FailedP2P = append(r.FailedP2P, t)
		}
	}
	switch {
	case r.F2PPassed == r.F2PTotal && r.P2PPassed == r.P2PTotal:
		r.Resolved, r.Status = true, Resolved
	case strings.TrimSpace(kept) == "":
		r.Status = EmptyPatch
	case r.F2PPassed < r.F2PTotal:
		r.Status = F2PFailed
	default:
		r.Status = P2PFailed
	}
	return r
}
