// Tests for the recovery paths: escalation, verifier rounds, merge conflicts,
// failed dependencies, the budget, and malformed planner output.

package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/workspace"
)

func TestEscalationAfterWorkerFails(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"t1","title":"hard","instructions":"x","acceptance":"y"}]}`
	cheap := &worker{do: func(_ string, _ int, dir string) error { return writeFile(dir, "f.txt", "bad\n") }}
	strong := &worker{do: func(_ string, _ int, dir string) error { return writeFile(dir, "f.txt", "good\n") }}
	cfg := &config.Config{MaxAttempts: 2, EscalationAttempts: 1, Gates: []config.Gate{{Name: "g", Run: "grep -qx good f.txt"}}}
	f := setup(t, cfg, static("p", plan), cheap.agent("cheap"), strong.agent("strong"), static("v", pass))

	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	o := rep.Outcomes[0]
	if !rep.Passed || o.Status != StatusMerged || o.Agent != "strong" || o.Attempts != 3 {
		t.Fatalf("%+v", o)
	}
	if cheap.calls["t1"] != 2 || strong.calls["t1"] != 1 {
		t.Fatalf("cheap=%v strong=%v", cheap.calls, strong.calls)
	}
}

func TestVerifierFindingsBecomeNextRound(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"t1","title":"feature","instructions":"x","acceptance":"y"}]}`
	w := &worker{do: func(task string, _ int, dir string) error {
		if task == "t1" {
			return writeFile(dir, "feature.txt", "v1\n")
		}
		return writeFile(dir, "docs.txt", "documented\n") // the fix task
	}}
	verdicts := 0
	verifier := agent.Func{ID: "v", F: func(_ context.Context, r agent.Request) (agent.Result, error) {
		verdicts++
		if !strings.Contains(r.Prompt, "docs.txt") {
			return agent.Result{Output: `{"pass":false,"summary":"undocumented","issues":[{"title":"add docs","instructions":"write docs.txt"}]}`}, nil
		}
		return agent.Result{Output: pass}, nil
	}}
	f := setup(t, &config.Config{}, static("p", plan), w.agent("w"), nil, verifier)
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed || rep.Rounds != 2 || verdicts != 2 {
		t.Fatalf("passed=%v rounds=%d verdicts=%d", rep.Passed, rep.Rounds, verdicts)
	}
	if last := rep.Outcomes[len(rep.Outcomes)-1]; last.Task.ID != "r2-fix1" || last.Status != StatusMerged {
		t.Fatalf("%+v", last)
	}
}

func TestMergeConflictIsRedoneOnNewTip(t *testing.T) {
	// Two parallel tasks create the same file; the second merge conflicts and
	// must be redone from the tip that already contains the first.
	plan := `{"summary":"s","tasks":[
		{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y"}]}`
	var mu sync.Mutex
	start := make(chan struct{})
	ready := 0
	w := &worker{do: func(task string, _ int, dir string) error {
		mu.Lock()
		ready++
		if ready == 2 {
			close(start)
		}
		mu.Unlock()
		<-start // both first attempts branch from the same tip
		existing, _ := os.ReadFile(filepath.Join(dir, "shared.txt"))
		return writeFile(dir, "shared.txt", string(existing)+task+"\n")
	}}
	f := setup(t, &config.Config{}, static("p", plan), w.agent("w"), nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range rep.Outcomes {
		if o.Status != StatusMerged {
			t.Fatalf("%s: %s %s", o.Task.ID, o.Status, o.Error)
		}
	}
	got := branchFile(t, f.repoDir, rep.Integration, "shared.txt")
	if got != "a\nb\n" && got != "b\na\n" {
		t.Fatalf("shared.txt = %q, want both lines", got)
	}
	redone := false
	for _, o := range rep.Outcomes {
		redone = redone || strings.Contains(o.Branch, "-redo1")
	}
	if !redone {
		t.Fatal("expected one task to be redone after a conflict")
	}
}

func TestFailedDependencySkipsDependents(t *testing.T) {
	plan := `{"summary":"s","tasks":[
		{"id":"base","title":"b","instructions":"x","acceptance":"y"},
		{"id":"top","title":"t","instructions":"x","acceptance":"y","depends_on":["base"]}]}`
	w := &worker{do: func(_ string, _ int, dir string) error { return errors.New("model fell over") }}
	f := setup(t, &config.Config{MaxRounds: 1}, static("p", plan), w.agent("w"), nil,
		static("v", `{"pass":false,"summary":"nothing landed","issues":[]}`))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed || rep.Outcomes[0].Status != StatusFailed || rep.Outcomes[1].Status != StatusSkipped {
		t.Fatalf("%+v", rep.Outcomes)
	}
	if w.calls["top"] != 0 {
		t.Fatal("dependent task should not have run")
	}
}

func TestBudgetStopsRun(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"t1","title":"x","instructions":"x","acceptance":"y"}]}`
	pricey := agent.Func{ID: "pricey", F: func(context.Context, agent.Request) (agent.Result, error) {
		return agent.Result{Output: plan, CostUSD: 5}, nil
	}}
	w := &worker{do: func(_ string, _ int, dir string) error { return writeFile(dir, "x", "x") }}
	f := setup(t, &config.Config{BudgetUSD: 1}, pricey, w.agent("w"), nil, static("v", pass))
	_, err := f.p.Run(context.Background(), "goal")
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("want budget error, got %v", err)
	}
	if w.calls["t1"] != 0 {
		t.Fatal("worker ran after budget was spent")
	}
}

func TestPlannerGetsSecondChanceOnBadJSON(t *testing.T) {
	calls := 0
	planner := agent.Func{ID: "p", F: func(_ context.Context, r agent.Request) (agent.Result, error) {
		calls++
		if calls == 1 {
			return agent.Result{Output: "I think we should refactor everything."}, nil
		}
		if !strings.Contains(r.Prompt, "previous reply was rejected") {
			return agent.Result{}, errors.New("retry prompt missing feedback")
		}
		return agent.Result{Output: `{"summary":"s","tasks":[{"id":"t1","title":"x","instructions":"x","acceptance":"y"}]}`}, nil
	}}
	f := setup(t, &config.Config{}, planner, nil, nil, nil)
	plan, err := f.p.PlanOnly(context.Background(), "goal")
	if err != nil || len(plan.Tasks) != 1 || calls != 2 {
		t.Fatalf("plan=%+v err=%v calls=%d", plan, err, calls)
	}
}

func TestOpenRefusesDirtyTree(t *testing.T) {
	dir := newRepo(t)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("edited\n"), 0o644)
	if _, err := workspace.Open(context.Background(), dir, "x"); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("want dirty-tree error, got %v", err)
	}
}

// The verifier and the gates only see what merged. If a planned task never
// landed, relay must not report success just because they approved the rest.
func TestVerifierPassDoesNotHideUnlandedTask(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"t1","title":"x","instructions":"x","acceptance":"y"}]}`
	w := &worker{do: func(string, int, string) error { return errors.New("model fell over") }}
	f := setup(t, &config.Config{MaxRounds: 2}, static("p", plan), w.agent("w"), nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed {
		t.Fatal("reported success with a task that never landed")
	}
	if rep.Rounds != 2 || rep.Outcomes[len(rep.Outcomes)-1].Task.Title != "Retry: x" {
		t.Fatalf("unlanded task was not requeued: rounds=%d %+v", rep.Rounds, rep.Outcomes)
	}
}

// An interrupted run resumes from its checkpoint: landed tasks are not redone,
// the rest run, and the run can still pass.
func TestResumeAfterInterruption(t *testing.T) {
	plan := `{"summary":"s","tasks":[
		{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y","depends_on":["a"]}]}`
	ctx, cancel := context.WithCancel(context.Background())
	interrupt := true
	w := &worker{do: func(task string, _ int, dir string) error {
		if task == "b" && interrupt {
			cancel() // Ctrl-C while b is being worked on
			return context.Canceled
		}
		return writeFile(dir, task+".txt", task+"\n")
	}}
	f := setup(t, &config.Config{}, static("p", plan), w.agent("w"), nil, static("v", pass))
	var saved []byte
	f.p.OnCheckpoint = func(r *Report) { saved, _ = json.Marshal(r) }

	if _, err := f.p.Run(ctx, "goal"); !errors.Is(err, context.Canceled) {
		t.Fatalf("want an interrupted run, got %v", err)
	}
	var rep Report
	if err := json.Unmarshal(saved, &rep); err != nil || len(rep.Plan.Tasks) != 2 {
		t.Fatalf("checkpoint: %v %+v", err, rep)
	}
	if last := rep.Outcomes[len(rep.Outcomes)-1]; last.Task.ID != "b" || last.Status != StatusInterrupted {
		t.Fatalf("b should be checkpointed as interrupted, not failed: %+v", last)
	}
	f.p.Repo.Close(context.Background()) // the interrupted process exits

	interrupt = false
	repo, err := workspace.Reopen(context.Background(), f.repoDir, "test", rep.Base)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close(context.Background())
	led, _ := ledger.Open(filepath.Join(t.TempDir(), "l.jsonl"))
	p2 := &Pipeline{Cfg: f.p.Cfg, Planner: static("p", plan), Worker: w.agent("w"), Verifier: static("v", pass),
		Repo: repo, Ledger: led, Sleep: f.p.Sleep}
	out, err := p2.Resume(context.Background(), &rep)
	if err != nil || !out.Passed {
		t.Fatalf("resume: passed=%v err=%v", out.Passed, err)
	}
	if w.calls["a"] != 1 {
		t.Fatalf("task a was redone (%d calls)", w.calls["a"])
	}
	if out.Rounds != 1 {
		t.Fatalf("b should finish in round 1, not as a round-%d retry", out.Rounds)
	}
	for _, o := range out.Outcomes {
		if o.Status == StatusInterrupted {
			t.Fatalf("interrupted outcome left in the final report: %+v", o)
		}
	}
	if branchFile(t, f.repoDir, rep.Integration, "a.txt") != "a\n" || branchFile(t, f.repoDir, rep.Integration, "b.txt") != "b\n" {
		t.Fatal("integration branch is missing work")
	}
}

func TestPendingTasksCascadeSkips(t *testing.T) {
	rep := &Report{Rounds: 1,
		RoundTasks: []Task{{ID: "c", DependsOn: []string{"b"}}, {ID: "b", DependsOn: []string{"a"}}, {ID: "a"}, {ID: "d", DependsOn: []string{"x"}}, {ID: "x"}},
		Outcomes:   []Outcome{{Task: Task{ID: "a"}, Round: 1, Status: StatusFailed}, {Task: Task{ID: "x"}, Round: 1, Status: StatusMerged}}}
	pending, skipped := pendingTasks(rep)
	if len(skipped) != 2 || skipped[0].Task.ID != "b" || skipped[1].Task.ID != "c" {
		t.Fatalf("skipped %+v", skipped)
	}
	if len(pending) != 1 || pending[0].ID != "d" || len(pending[0].DependsOn) != 0 {
		t.Fatalf("pending %+v (d's landed dependency should be dropped)", pending)
	}
}
