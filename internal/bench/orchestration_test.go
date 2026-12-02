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

// These tests check that the harness can see what the orchestration is
// worth: an ablation must lose exactly where the feature it removes was
// needed, and relay's own verdict must be scored against the hidden tests.

func clampInstance(t *testing.T) Instance {
	t.Helper()
	_, insts, _ := mineFixture(t)
	for _, in := range insts {
		if strings.Contains(in.ProblemStatement, "Clamp") {
			return in
		}
	}
	t.Fatal("no Clamp instance")
	return Instance{}
}

func scripted(id, out string) agent.Agent {
	return agent.Func{ID: id, F: func(context.Context, agent.Request) (agent.Result, error) {
		return agent.Result{Output: out, CostUSD: 0.01}, nil
	}}
}

const clampPlan = `{"summary":"fix clamp","tasks":[{"id":"t1","title":"fix Clamp upper bound","instructions":"x","acceptance":"y"}]}`
const verdictPass = `{"pass":true,"summary":"ok","issues":[]}`

const brokenLine = "\nfunc BROKEN( {\n"

// secondTryWorker breaks the build on its first attempt in a worktree and
// writes the correct fix once it is retried with the gate failure.
var secondTryWorker = agent.Func{ID: "cheap", F: func(_ context.Context, r agent.Request) (agent.Result, error) {
	p := filepath.Join(r.Dir, "calc.go")
	b, err := os.ReadFile(p)
	if err != nil {
		return agent.Result{}, err
	}
	src := string(b)
	if strings.Contains(r.Prompt, "ATTEMPT") {
		src = strings.Replace(src, brokenLine, "", 1)
		src = strings.Replace(src, "return lo // bug: should be hi", "return hi", 1)
	} else {
		src += brokenLine // does not compile
	}
	return agent.Result{Output: "done", CostUSD: 0.001}, os.WriteFile(p, []byte(src), 0o644)
}}

func TestAblationsIsolateRetries(t *testing.T) {
	in := clampInstance(t)
	cfg := &config.Config{MaxAttempts: 2, Parallel: 1, MaxRounds: 2,
		Gates: []config.Gate{{Name: "build", Run: "go build ./..."}}}
	roles := func(context.Context) (config.RoleAgents, error) {
		return config.RoleAgents{Planner: scripted("strong", clampPlan), Worker: secondTryWorker,
			Verifier: scripted("strong", verdictPass)}, nil
	}
	solvers, err := Ablations(context.Background(), "relay", cfg, roles)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range solvers {
		names = append(names, s.Name())
	}
	want := "relay relay-no-retry relay-no-verify-loop relay-bare solo-cheap solo-strong"
	if strings.Join(names, " ") != want {
		t.Fatalf("ablations = %v", names)
	}

	recs, err := Eval(context.Background(), []Instance{in}, solvers, EvalOptions{Out: filepath.Join(t.TempDir(), "r.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Record{}
	for _, r := range recs {
		got[r.Solver] = r
	}
	// Retries are what make this task land; every variant without them must fail.
	for solver, resolved := range map[string]bool{
		"relay": true, "relay-no-verify-loop": true,
		"relay-no-retry": false, "relay-bare": false, "solo-cheap": false,
	} {
		if got[solver].Resolved != resolved {
			t.Errorf("%s resolved=%v want %v (%s)", solver, got[solver].Resolved, resolved, got[solver].Status)
		}
	}
	o := got["relay"].Orchestration
	if o == nil || o.Landed != 1 || o.AfterRetry != 1 || o.FirstTry != 0 || !o.SelfPass {
		t.Fatalf("telemetry for full pipeline: %+v", o)
	}
	// Without retries the task fails, is requeued by the next round, and fails again.
	if o := got["relay-no-retry"].Orchestration; o == nil || o.Landed != 0 || o.Failed != 2 || o.Rounds != 2 || o.SelfPass {
		t.Errorf("telemetry for no-retry: %+v", o)
	}

	rep := Report(recs, 1)
	for _, want := range []string{
		"## Orchestration",
		"| relay | 1 | 1 | 0 | 0 | 0 | 100% |", // honest verdict
		"| relay | 1 | 0 (0%) | 1 (100%) | 0 (0%) | 0 | 0 | 0 | 0 | 0 | 1 |", // landed after retry, rescued
		"| relay | relay-no-retry | 1 | 1 | 0 | 0 | 0 |",                     // the paired difference
	} {
		if !strings.Contains(rep, want) {
			t.Errorf("report missing %q\n%s", want, rep)
		}
	}
}

// A verifier that approves everything, with gates too weak to catch the bug,
// must be caught by the hidden tests and scored as a false accept.
func TestFalseAcceptIsMeasured(t *testing.T) {
	in := clampInstance(t)
	wrongFix := agent.Func{ID: "sloppy", F: func(_ context.Context, r agent.Request) (agent.Result, error) {
		p := filepath.Join(r.Dir, "calc.go")
		b, _ := os.ReadFile(p)
		src := strings.Replace(string(b), "return lo // bug: should be hi", "return hi - 1", 1)
		return agent.Result{Output: "done"}, os.WriteFile(p, []byte(src), 0o644)
	}}
	cfg := &config.Config{MaxAttempts: 1, Parallel: 1, MaxRounds: 1,
		Gates: []config.Gate{{Name: "build", Run: "go build ./..."}}}
	s := &Pipeline{ID: "relay-lenient", Cfg: cfg, Roles: func(context.Context) (config.RoleAgents, error) {
		return config.RoleAgents{Planner: scripted("p", clampPlan), Worker: wrongFix, Verifier: scripted("v", verdictPass)}, nil
	}}
	recs, err := Eval(context.Background(), []Instance{in}, []Solver{s}, EvalOptions{Out: filepath.Join(t.TempDir(), "r.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	r := recs[0]
	if r.Resolved || r.Status != F2PFailed || r.Orchestration == nil || !r.Orchestration.SelfPass {
		t.Fatalf("want relay self-pass but hidden-test failure, got %+v", r)
	}
	sum := SummarizeOrchestration(recs)
	if len(sum) != 1 || sum[0].FalseAccept != 1 || sum[0].TrueAccept != 0 {
		t.Fatalf("summary %+v", sum)
	}
}
