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

// The planner tags the Clamp fix hard. The cheap worker writes a plausible but
// wrong fix that still builds; the strong worker writes the right one. Only
// the hidden tests can tell them apart, so the -no-routing ablation must lose
// exactly this task.
func TestRoutingAblation(t *testing.T) {
	in := clampInstance(t)
	edit := func(id, replacement string) agent.Agent {
		return agent.Func{ID: id, F: func(_ context.Context, r agent.Request) (agent.Result, error) {
			p := filepath.Join(r.Dir, "calc.go")
			b, err := os.ReadFile(p)
			if err != nil {
				return agent.Result{}, err
			}
			src := strings.Replace(string(b), "return lo // bug: should be hi", replacement, 1)
			return agent.Result{Output: "done"}, os.WriteFile(p, []byte(src), 0o644)
		}}
	}
	cheap, kimi, strong := edit("cheap", "return hi - 1"), edit("kimi", "return hi - 1"), edit("strong", "return hi")
	hardPlan := `{"summary":"fix clamp","tasks":[{"id":"t1","title":"fix Clamp upper bound","instructions":"x","acceptance":"y","difficulty":"hard"}]}`
	cfg := &config.Config{MaxAttempts: 1, Parallel: 1, MaxRounds: 1,
		Gates:   []config.Gate{{Name: "build", Run: "go build ./..."}},
		Routing: config.Routing{Pool: []string{"cheap", "kimi"}, RotateOnRetry: true, ByDifficulty: map[string]string{"hard": "strong"}}}
	roles := func(context.Context) (config.RoleAgents, error) {
		return config.RoleAgents{Planner: scripted("planner", hardPlan), Worker: cheap, Verifier: scripted("planner", verdictPass),
			Pool: []agent.Agent{cheap, kimi}, Routes: map[string]agent.Agent{"hard": strong}}, nil
	}
	solvers, err := Ablations(context.Background(), "relay", cfg, roles)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range solvers {
		names = append(names, s.Name())
	}
	for _, want := range []string{"relay-single-worker", "relay-no-rotation", "relay-no-routing"} {
		if !strings.Contains(strings.Join(names, " "), want) {
			t.Fatalf("ablations %v missing %s", names, want)
		}
	}
	recs, err := Eval(context.Background(), []Instance{in}, solvers, EvalOptions{Out: filepath.Join(t.TempDir(), "r.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Record{}
	for _, r := range recs {
		got[r.Solver] = r
	}
	if r := got["relay"]; !r.Resolved || r.Orchestration.Routed != 1 || r.Orchestration.LandedBy["strong"] != 1 {
		t.Fatalf("relay: %s %+v", r.Status, r.Orchestration)
	}
	if r := got["relay-no-routing"]; r.Resolved || r.Orchestration.LandedBy["cheap"] != 1 {
		t.Fatalf("no-routing should land the cheap, wrong fix: %s %+v", r.Status, r.Orchestration)
	}
	rep := Report(recs, 1)
	for _, want := range []string{"| relay | strong 1 | 1 |", "| relay-no-routing | cheap 1 | 0 |", "| relay | relay-no-routing | 1 | 1 | 0 |"} {
		if !strings.Contains(rep, want) {
			t.Errorf("report missing %q\n%s", want, rep)
		}
	}
}
