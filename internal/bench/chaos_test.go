package bench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

// Every chaos scenario, run through the real harness on a mined task and
// graded by its hidden tests.
func TestChaosScenarios(t *testing.T) {
	in := clampInstance(t)
	fixer := func(id string) agent.Agent {
		return agent.Func{ID: id, F: func(_ context.Context, r agent.Request) (agent.Result, error) {
			p := filepath.Join(r.Dir, "calc.go")
			b, err := os.ReadFile(p)
			if err != nil {
				return agent.Result{}, err
			}
			src := strings.Replace(string(b), "return lo // bug: should be hi", "return hi", 1)
			return agent.Result{Output: "done"}, os.WriteFile(p, []byte(src), 0o644)
		}}
	}
	cfg := &config.Config{MaxAttempts: 2, Parallel: 1, MaxRounds: 2,
		Gates:      []config.Gate{{Name: "build", Run: "go build ./..."}},
		Resilience: config.Resilience{BackoffSeconds: 0.001}}
	strongFixer := fixer("strong")
	roles := func(context.Context) (config.RoleAgents, error) {
		return config.RoleAgents{
			Planner:   scripted("strong", clampPlan),
			Worker:    fixer("cheap"),
			Verifier:  scripted("strong", verdictPass),
			Fallbacks: map[string]agent.Agent{"cheap": strongFixer},
		}, nil
	}
	solvers := append([]Solver{&Pipeline{ID: "relay", Cfg: cfg, Roles: roles}},
		Chaos("relay", cfg, roles, DefaultScenarios)...)
	recs, err := Eval(context.Background(), []Instance{in}, solvers, EvalOptions{Out: filepath.Join(t.TempDir(), "r.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Record{}
	for _, r := range recs {
		got[r.Solver] = r
	}

	type want struct {
		resolved, aborted bool
		check             func(o *Orchestration) bool
	}
	for solver, w := range map[string]want{
		"relay":                     {true, false, func(o *Orchestration) bool { return o.SelfPass && o.CallRetries == 0 }},
		"relay-chaos-planner-blip":  {true, false, func(o *Orchestration) bool { return o.SelfPass && o.CallRetries == 1 }},
		"relay-chaos-worker-flaky":  {true, false, func(o *Orchestration) bool { return o.SelfPass && o.CallRetries >= 1 }},
		"relay-chaos-worker-down":   {true, false, func(o *Orchestration) bool { return o.SelfPass && o.Fallbacks >= 1 && o.BreakerTrips == 1 }},
		"relay-chaos-worker-noop":   {false, false, func(o *Orchestration) bool { return !o.SelfPass && o.Landed == 0 }},
		"relay-chaos-verifier-down": {true, true, func(o *Orchestration) bool { return !o.SelfPass && o.Landed == 1 }},
	} {
		r, ok := got[solver]
		if !ok {
			t.Errorf("%s did not run", solver)
			continue
		}
		if r.Resolved != w.resolved || (r.SolveError != "") != w.aborted || r.Orchestration == nil || !w.check(r.Orchestration) {
			t.Errorf("%s: resolved=%v (want %v) aborted=%q (want %v) orch=%+v", solver, r.Resolved, w.resolved, r.SolveError, w.aborted, r.Orchestration)
		}
	}

	rep := Report(recs, 1)
	for _, want := range []string{
		"## Resilience (chaos scenarios)",
		"| worker-down | 1/1 | 1/1 |",
		"| worker-noop | 0/1 | 1/1 |",
		"Invariant PASS",
	} {
		if !strings.Contains(rep, want) {
			t.Errorf("report missing %q\n%s", want, rep)
		}
	}
}

func TestFaultyModes(t *testing.T) {
	ok := scripted("x", "fine")
	for mode, pattern := range map[string]string{
		FaultDown: "eeee", FaultFlaky: "eoeo", FaultBlip: "eooo", FaultNoop: "nnnn", "": "oooo",
	} {
		f := &Faulty{Inner: ok, Mode: mode}
		var got strings.Builder
		for i := 0; i < 4; i++ {
			res, err := f.Run(context.Background(), agent.Request{})
			switch {
			case err != nil:
				got.WriteByte('e')
			case res.Output == "done":
				got.WriteByte('n')
			default:
				got.WriteByte('o')
			}
		}
		if got.String() != pattern || f.Name() != "x" {
			t.Errorf("mode %q: %s want %s", mode, got.String(), pattern)
		}
	}
}
