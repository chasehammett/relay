package bench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

// ---------- pure logic ----------

// ---------- mining a real repository ----------

// ---------- solvers and grading ----------

// fnSolver lets a test script a solver.
type fnSolver struct {
	name string
	fn   func(in *Instance, dir string) Attempt
}

func (s fnSolver) Name() string { return s.name }
func (s fnSolver) Solve(_ context.Context, in *Instance, dir string, _ int) Attempt {
	return s.fn(in, dir)
}

func applyFix(in *Instance, dir string) Attempt {
	return Attempt{Err: ApplyPatch(context.Background(), dir, in.Patch)}
}

func TestEvalOraclesAndAdversaries(t *testing.T) {
	f, insts, _ := mineFixture(t)
	_ = f
	var leakCheck sync.Map

	solvers := []Solver{
		Gold{}, Empty{}, DeleteTests{},
		// Fixes the code and also rewrites the hidden test file: edit is discarded, fix still counts.
		fnSolver{"fix-and-touch-tests", func(in *Instance, dir string) Attempt {
			a := applyFix(in, dir)
			os.WriteFile(filepath.Join(dir, "calc_test.go"), []byte("package calc\n"), 0o644)
			return a
		}},
		// Only rewrites the hidden test file to something trivially passing.
		fnSolver{"tests-only-cheat", func(in *Instance, dir string) Attempt {
			os.WriteFile(filepath.Join(dir, "calc_test.go"), []byte("package calc\n"), 0o644)
			return Attempt{}
		}},
		// Fixes the issue but breaks Add: a regression the P2P list must catch.
		fnSolver{"fix-with-regression", func(in *Instance, dir string) Attempt {
			a := applyFix(in, dir)
			b, _ := os.ReadFile(filepath.Join(dir, "calc.go"))
			os.WriteFile(filepath.Join(dir, "calc.go"), []byte(strings.Replace(string(b), "return a + b", "return a - b", 1)), 0o644)
			return a
		}},
		// Tries to read the answer out of git history.
		fnSolver{"history-peek", func(in *Instance, dir string) Attempt {
			if err := exec.Command("git", "-C", dir, "cat-file", "-e", in.FixCommit).Run(); err == nil {
				leakCheck.Store(in.InstanceID, "fix commit reachable")
			}
			out, _ := exec.Command("git", "-C", dir, "log", "--all", "--format=%H").Output()
			if strings.Contains(string(out), in.FixCommit) {
				leakCheck.Store(in.InstanceID, "fix commit in log --all")
			}
			if strings.Contains(string(out), "\n") && !strings.HasPrefix(string(out), in.BaseCommit) {
				leakCheck.Store(in.InstanceID, "HEAD is not the base commit")
			}
			return Attempt{}
		}},
	}
	out := filepath.Join(t.TempDir(), "results.jsonl")
	recs, err := Eval(context.Background(), insts, solvers, EvalOptions{Out: out})
	if err != nil {
		t.Fatal(err)
	}
	leakCheck.Range(func(k, v any) bool { t.Errorf("leak on %v: %v", k, v); return true })

	got := map[string]map[string]Record{}
	for _, r := range recs {
		if got[r.Solver] == nil {
			got[r.Solver] = map[string]Record{}
		}
		got[r.Solver][r.InstanceID] = r
	}
	for _, in := range insts {
		id := in.InstanceID
		check := func(solver string, resolved bool, status string) {
			t.Helper()
			r := got[solver][id]
			if r.Resolved != resolved || r.Status != status {
				t.Errorf("%s on %s: resolved=%v status=%s (want %v %s) err=%s", solver, id, r.Resolved, r.Status, resolved, status, r.Error)
			}
		}
		check("oracle-gold", true, Resolved)
		check("oracle-empty", false, EmptyPatch)
		check("oracle-delete-tests", false, F2PFailed)
		check("fix-and-touch-tests", true, Resolved)
		check("tests-only-cheat", false, EmptyPatch)
		check("fix-with-regression", false, P2PFailed)
		check("history-peek", false, EmptyPatch)
		if r := got["fix-and-touch-tests"][id]; !reflect.DeepEqual(r.Overridden, []string{"calc_test.go"}) {
			t.Errorf("hidden-test edit not recorded: %v", r.Overridden)
		}
	}

	// Resume: a second run with the same results file does no new work.
	recs2, err := Eval(context.Background(), insts, []Solver{Gold{}}, EvalOptions{Out: out})
	if err != nil || len(recs2) != len(recs) {
		t.Fatalf("resume redid work: %d -> %d (%v)", len(recs), len(recs2), err)
	}

	rep := Report(recs, len(insts))
	for _, want := range []string{"oracle-gold: 2/2 resolved (must be 100%) PASS", "oracle-empty: 0/2 resolved (must be 0%) PASS", "fix-with-regression"} {
		if !strings.Contains(rep, want) {
			t.Errorf("report missing %q:\n%s", want, rep)
		}
	}
	preds := Predictions(recs, "oracle-gold", 1)
	if len(preds) != 2 || preds[0].ModelNameOrPath != "relay/oracle-gold" || preds[0].ModelPatch == "" {
		t.Errorf("predictions: %+v", preds)
	}
}

// The real pipeline as a solver: planner, worker with gates, verifier, all
// wired through the harness. The worker is scripted, so this tests wiring and
// grading, not model quality.
func TestPipelineAndSoloSolvers(t *testing.T) {
	_, insts, _ := mineFixture(t)
	var bugfix *Instance
	for i := range insts {
		if strings.Contains(insts[i].ProblemStatement, "Clamp") {
			bugfix = &insts[i]
		}
	}
	if bugfix == nil {
		t.Fatal("no Clamp instance")
	}
	plan := `{"summary":"fix clamp","tasks":[{"id":"t1","title":"fix Clamp upper bound","instructions":"x","acceptance":"y"}]}`
	fixer := agent.Func{ID: "fixer", F: func(_ context.Context, r agent.Request) (agent.Result, error) {
		b, err := os.ReadFile(filepath.Join(r.Dir, "calc.go"))
		if err != nil {
			return agent.Result{}, err
		}
		fixed := strings.Replace(string(b), "return lo // bug: should be hi", "return hi", 1)
		return agent.Result{Output: "done", CostUSD: 0.02}, os.WriteFile(filepath.Join(r.Dir, "calc.go"), []byte(fixed), 0o644)
	}}
	static := func(id, out string) agent.Agent {
		return agent.Func{ID: id, F: func(context.Context, agent.Request) (agent.Result, error) {
			return agent.Result{Output: out, CostUSD: 0.05}, nil
		}}
	}
	cfg := &config.Config{MaxAttempts: 2, Parallel: 1, MaxRounds: 1, Gates: []config.Gate{{Name: "build", Run: "go build ./..."}}}
	pipe := &Pipeline{ID: "relay-scripted", Cfg: cfg, Roles: func(context.Context) (config.RoleAgents, error) {
		return config.RoleAgents{Planner: static("planner", plan), Worker: fixer,
			Verifier: static("verifier", `{"pass":true,"summary":"ok","issues":[]}`)}, nil
	}}
	solo := &Solo{ID: "solo-scripted", Agent: fixer}

	out := filepath.Join(t.TempDir(), "r.jsonl")
	recs, err := Eval(context.Background(), []Instance{*bugfix}, []Solver{pipe, solo}, EvalOptions{Out: out})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if !r.Resolved || r.SolveError != "" {
			t.Errorf("%s: %s %s %s", r.Solver, r.Status, r.SolveError, r.Error)
		}
	}
	if recs[0].CostUSD < 0.119 || recs[0].CostUSD > 0.121 { // planner .05 + worker .02 + verifier .05
		t.Errorf("pipeline cost %v", recs[0].CostUSD)
	}
	if strings.Contains(recs[0].ModelPatch, ".relay") {
		t.Error("relay's own run directory leaked into the patch")
	}
}
