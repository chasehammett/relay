package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

const threeTasks = `{"summary":"s","tasks":[
	{"id":"t1","title":"one","instructions":"x","acceptance":"y"},
	{"id":"t2","title":"two","instructions":"x","acceptance":"y"},
	{"id":"t3","title":"three","instructions":"x","acceptance":"y"}]}`

func agentsByTask(rep *Report) map[string]string {
	m := map[string]string{}
	for _, o := range rep.Outcomes {
		m[o.Task.ID] = o.Agent
	}
	return m
}

// Tasks are spread round robin in plan order, even when they run in parallel.
func TestPoolRoundRobinIsDeterministic(t *testing.T) {
	for i := 0; i < 3; i++ {
		f := setup(t, &config.Config{Parallel: 3}, static("p", threeTasks), nil, nil, static("v", pass))
		f.p.Pool = []agent.Agent{writer().agent("ergo"), writer().agent("kimi")}
		rep, err := f.p.Run(context.Background(), "goal")
		if err != nil || !rep.Passed {
			t.Fatalf("passed=%v err=%v", rep.Passed, err)
		}
		got := agentsByTask(rep)
		if got["t1"] != "ergo" || got["t2"] != "kimi" || got["t3"] != "ergo" {
			t.Fatalf("run %d: assignment %v", i, got)
		}
		for _, o := range rep.Outcomes {
			if o.Route != "pool" {
				t.Fatalf("route %q", o.Route)
			}
		}
	}
}

// With rotation, a retry goes to the next model; without it, the same model
// keeps failing.
func TestRotateOnRetry(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"t1","title":"x","instructions":"x","acceptance":"y"}]}`
	bad := &worker{do: func(_ string, _ int, dir string) error { return writeFile(dir, "f.txt", "bad\n") }}
	good := &worker{do: func(_ string, _ int, dir string) error { return writeFile(dir, "f.txt", "good\n") }}
	gate := []config.Gate{{Name: "g", Run: "grep -qx good f.txt"}}

	for _, rotate := range []bool{true, false} {
		cfg := &config.Config{MaxAttempts: 2, MaxRounds: 1, Gates: gate, Routing: config.Routing{RotateOnRetry: rotate}}
		f := setup(t, cfg, static("p", plan), nil, nil, static("v", pass))
		f.p.Pool = []agent.Agent{bad.agent("weak"), good.agent("other")}
		rep, err := f.p.Run(context.Background(), "goal")
		if err != nil {
			t.Fatal(err)
		}
		o := rep.Outcomes[0]
		if rotate && (!rep.Passed || o.Agent != "other" || o.Attempts != 2) {
			t.Errorf("rotate: passed=%v agent=%s attempts=%d", rep.Passed, o.Agent, o.Attempts)
		}
		if !rotate && (rep.Passed || o.Status != StatusFailed) {
			t.Errorf("no rotate: the same failing model should not land it: %+v", o)
		}
	}
}

// Tasks the planner tags hard go straight to the routed agent.
func TestDifficultyRouting(t *testing.T) {
	plan := `{"summary":"s","tasks":[
		{"id":"easy1","title":"x","instructions":"x","acceptance":"y","difficulty":"easy"},
		{"id":"hard1","title":"x","instructions":"x","acceptance":"y","difficulty":"hard"},
		{"id":"plain","title":"x","instructions":"x","acceptance":"y"}]}`
	f := setup(t, &config.Config{}, static("p", plan), writer().agent("ergo"), nil, static("v", pass))
	f.p.Routes = map[string]agent.Agent{"hard": writer().agent("claude")}
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil || !rep.Passed {
		t.Fatalf("passed=%v err=%v", rep.Passed, err)
	}
	got := agentsByTask(rep)
	if got["easy1"] != "ergo" || got["hard1"] != "claude" || got["plain"] != "ergo" {
		t.Fatalf("assignment %v", got)
	}
	for _, o := range rep.Outcomes {
		want := "pool"
		if o.Task.ID == "hard1" {
			want = "difficulty:hard"
		}
		if o.Route != want {
			t.Errorf("%s route %q want %q", o.Task.ID, o.Route, want)
		}
	}
}

func TestPlannerIsAskedForDifficultyAndBadValuesRejected(t *testing.T) {
	if !strings.Contains(plannerPrompt("g", "f"), `"difficulty": "easy"`) {
		t.Error("planner prompt does not ask for difficulty")
	}
	p := Plan{Tasks: []Task{{ID: "a", Instructions: "x", Difficulty: "impossible"}}}
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "difficulty") {
		t.Fatalf("got %v", err)
	}
}
