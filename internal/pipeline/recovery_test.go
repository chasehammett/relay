// Tests for the recovery paths: escalation, verifier rounds, merge conflicts,
// failed dependencies, the budget, and malformed planner output.

package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		Repo: repo, Ledger: led, Sleep: f.p.Sleep, OnInvalidTransition: f.p.OnInvalidTransition}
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

// Review finding 2: relay killed (kill -9) after a task merged but before the
// checkpoint recorded it. Resume must find the merge on the integration branch
// and not apply the task a second time.
func TestResumeAfterCrashDoesNotReapplyMergedTask(t *testing.T) {
	plan := `{"summary":"s","tasks":[
		{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y"}]}`
	ctx, cancel := context.WithCancel(context.Background())
	crash := true
	appendLine := func(dir, name, line string) error {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.WriteString(line + "\n")
		return err
	}
	aMerged := make(chan struct{})
	w := &worker{do: func(task string, _ int, dir string) error {
		if task == "b" && crash {
			<-aMerged // b is still running when relay dies
			cancel()
			return context.Canceled
		}
		return appendLine(dir, "notes.txt", "applied by "+task)
	}}
	f := setup(t, &config.Config{Parallel: 2}, static("p", plan), w.agent("w"), nil, static("v", pass))
	var lastBeforeA []byte // the newest checkpoint written before a's outcome
	f.p.OnCheckpoint = func(r *Report) {
		for _, o := range r.Outcomes {
			if o.Task.ID == "a" {
				select {
				case <-aMerged:
				default:
					close(aMerged)
				}
				return // a kill -9 here loses every checkpoint from now on
			}
		}
		lastBeforeA, _ = json.Marshal(r)
	}
	_, _ = f.p.Run(ctx, "goal")
	var rep Report
	if err := json.Unmarshal(lastBeforeA, &rep); err != nil || len(outcomesInRound(rep.Outcomes, 1)) != 0 {
		t.Fatalf("want a checkpoint with no outcomes: %v %+v", err, rep.Outcomes)
	}
	f.p.Repo.Close(context.Background())

	crash = false
	repo, err := workspace.Reopen(context.Background(), f.repoDir, "test", rep.Base)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close(context.Background())
	led, _ := ledger.Open(filepath.Join(t.TempDir(), "l.jsonl"))
	p2 := &Pipeline{Cfg: f.p.Cfg, Planner: static("p", plan), Worker: w.agent("w"), Verifier: static("v", pass),
		Repo: repo, Ledger: led, Sleep: f.p.Sleep, OnInvalidTransition: f.p.OnInvalidTransition}
	out, err := p2.Resume(context.Background(), &rep)
	if err != nil || !out.Passed {
		t.Fatalf("resume: passed=%v err=%v", out.Passed, err)
	}
	if w.calls["a"] != 1 {
		t.Fatalf("task a ran %d times; its change was applied again", w.calls["a"])
	}
	notes := branchFile(t, f.repoDir, rep.Integration, "notes.txt")
	if strings.Count(notes, "applied by a") != 1 || strings.Count(notes, "applied by b") != 1 {
		t.Fatalf("each task must land exactly once:\n%s", notes)
	}
	var recovered bool
	for _, o := range out.Outcomes {
		recovered = recovered || (o.Task.ID == "a" && o.Recovered)
	}
	if !recovered {
		t.Fatal("a should be recorded as recovered from git")
	}
}

// Review finding 1: two parallel tasks edit the same line. The conflict redo
// used to overwrite the other task's change while both reported merged and
// the run passed. Now the redo is told about the conflict, and a task whose
// change did not survive its wave is marked overwritten and redone.
func TestConflictRedoCannotSilentlyOverwrite(t *testing.T) {
	plan := `{"summary":"s","tasks":[
		{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y"}]}`
	for _, careful := range []bool{false, true} {
		t.Run(fmt.Sprintf("careful=%v", careful), func(t *testing.T) {
			var mu sync.Mutex
			start := make(chan struct{})
			ready := 0
			var prompts []string
			w := agent.Func{ID: "w", F: func(_ context.Context, r agent.Request) (agent.Result, error) {
				id := taskID(r.Prompt)
				mu.Lock()
				prompts = append(prompts, r.Prompt)
				ready++
				n := ready
				if n == 2 {
					close(start)
				}
				mu.Unlock()
				if n <= 2 {
					<-start // both first attempts branch from the same tip
				}
				line := "value edited by " + id
				if careful && strings.Contains(r.Prompt, "re-apply your own change on top") {
					existing, _ := os.ReadFile(filepath.Join(r.Dir, "config.txt"))
					line = strings.TrimSpace(string(existing)) + " and by " + id
				}
				return agent.Result{Output: "done"}, writeFile(r.Dir, "config.txt", line+"\n")
			}}
			f := setup(t, &config.Config{MaxRounds: 1}, static("p", plan), w, nil, static("v", pass))
			if err := writeFile(f.repoDir, "config.txt", "value original\n"); err != nil {
				t.Fatal(err)
			}
			run(t, f.repoDir, "git", "add", "config.txt")
			run(t, f.repoDir, "git", "commit", "-qm", "config")
			f.p.Repo.Close(context.Background())
			repo, err := workspace.Open(context.Background(), f.repoDir, "test2")
			if err != nil {
				t.Fatal(err)
			}
			defer repo.Close(context.Background())
			f.p.Repo = repo

			rep, err := f.p.Run(context.Background(), "goal")
			if err != nil {
				t.Fatal(err)
			}
			final := branchFile(t, f.repoDir, rep.Integration, "config.txt")
			var conflictPrompt bool
			for _, p := range prompts {
				conflictPrompt = conflictPrompt || strings.Contains(p, "conflicted, when merged, with work another task merged")
			}
			if !conflictPrompt {
				t.Fatal("the redo prompt must say there was a conflict")
			}
			if careful {
				if !rep.Passed || !strings.Contains(final, "by a") || !strings.Contains(final, "by b") {
					t.Fatalf("a redo that keeps both changes should pass: passed=%v final=%q", rep.Passed, final)
				}
				return
			}
			if rep.Passed {
				t.Fatalf("a run must not pass when one task's change was overwritten: final=%q", final)
			}
			var over int
			for _, o := range rep.Outcomes {
				if o.Status == StatusOverwritten {
					over++
				}
			}
			if over != 1 {
				t.Fatalf("want exactly one overwritten task, got %d: %+v", over, rep.Outcomes)
			}
		})
	}
}

// The run's events alone tell its story: every state change, in order.
func TestEventsRecordTheRun(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y","depends_on":["a"]}]}`
	w := &worker{do: func(task string, n int, dir string) error {
		if task == "b" {
			return errors.New("cannot")
		}
		return writeFile(dir, task+".txt", task)
	}}
	f := setup(t, &config.Config{MaxRounds: 2, MaxAttempts: 1}, static("p", plan), w.agent("w"), nil, static("v", pass))
	var mu sync.Mutex
	var events []Event
	f.p.OnEvent = func(e Event) { mu.Lock(); events = append(events, e); mu.Unlock() }
	rep, _ := f.p.Run(context.Background(), "goal")
	var run, tasks []string
	for _, e := range events {
		if e.RunID != "test" || e.Time.IsZero() {
			t.Fatalf("event without run id or time: %+v", e)
		}
		if e.Kind == "run" {
			run = append(run, e.To)
		} else {
			tasks = append(tasks, fmt.Sprintf("%d/%s:%s", e.Round, e.Task, e.To))
		}
	}
	wantRun := "planning running verifying running verifying passed"
	if strings.Join(run, " ") != wantRun || rep.State != RunPassed {
		t.Fatalf("run states %v (final %q), want %s", run, rep.State, wantRun)
	}
	wantTasks := "1/a:running 1/a:merged 1/b:running 1/b:failed 2/r2-fix1:running 2/r2-fix1:merged"
	if strings.Join(tasks, " ") != wantTasks {
		t.Fatalf("task states %v\nwant %s", tasks, wantTasks)
	}
}

// Review: a mutant that ignored unlanded tasks survived, because the old test
// had nothing land at all (its empty diff failed the run for another reason).
// Here one task lands and one does not: the diff is real, the verifier and the
// gates approve, and the run must still fail.
func TestUnlandedTaskBlocksPassWhenOthersLanded(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y"}]}`
	w := &worker{do: func(task string, _ int, dir string) error {
		if task == "b" {
			return errors.New("cannot do b")
		}
		return writeFile(dir, "a.txt", "a\n")
	}}
	f := setup(t, &config.Config{MaxRounds: 1}, static("p", plan), w.agent("w"), nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	if branchFile(t, f.repoDir, rep.Integration, "a.txt") != "a\n" {
		t.Fatal("a should have landed")
	}
	if rep.Passed || !rep.GatesPassed || !rep.Verdict.Pass {
		t.Fatalf("passed=%v gates=%v verdict=%v: an unlanded task must fail the run", rep.Passed, rep.GatesPassed, rep.Verdict.Pass)
	}
}

// Review: a mutant that trusted the verifier without the gates on the merged
// result survived. Two tasks each pass the gates alone but break them
// together; the verifier approves; the run must fail.
func TestMergedResultMustPassGates(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y"}]}`
	w := &worker{do: func(task string, _ int, dir string) error {
		return writeFile(dir, task+".part", task+"\n")
	}}
	gate := config.Gate{Name: "one-part-at-most", Run: `test "$(ls *.part 2>/dev/null | wc -l)" -le 1`}
	f := setup(t, &config.Config{MaxRounds: 1, Gates: []config.Gate{gate}}, static("p", plan), w.agent("w"), nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range rep.Outcomes {
		if o.Status != StatusMerged {
			t.Fatalf("each task passes the gate alone: %s %s", o.Task.ID, o.Status)
		}
	}
	if rep.Passed || rep.GatesPassed {
		t.Fatalf("passed=%v gates=%v: the merged result fails its gate", rep.Passed, rep.GatesPassed)
	}
}

// Every task can land and still leave nothing: here b deletes the file a
// added. The verifier and gates approve an unchanged tree, but a run whose
// net result is no change has not done the goal.
func TestNetEmptyResultDoesNotPass(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y","depends_on":["a"]}]}`
	w := &worker{do: func(task string, _ int, dir string) error {
		if task == "a" {
			return writeFile(dir, "a.txt", "a\n")
		}
		return os.Remove(filepath.Join(dir, "a.txt"))
	}}
	f := setup(t, &config.Config{MaxRounds: 1}, static("p", plan), w.agent("w"), nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range rep.Outcomes {
		if o.Status != StatusMerged {
			t.Fatalf("both tasks should land: %s %s", o.Task.ID, o.Status)
		}
	}
	if rep.Passed {
		t.Fatal("a run with no net change must not pass")
	}
}

// The verifier itself must get the fair, per-file diff: a worker that pads
// the diff with a huge generated file must not push its real change out of
// the verifier's prompt.
func TestVerifierSeesChangeBehindPaddedDiff(t *testing.T) {
	plan := `{"summary":"s","tasks":[{"id":"a","title":"a","instructions":"x","acceptance":"y"}]}`
	w := &worker{do: func(_ string, _ int, dir string) error {
		if err := writeFile(dir, "aaa_generated.txt", strings.Repeat("filler line\n", 9000)); err != nil {
			return err
		}
		return writeFile(dir, "zz_real.go", "package demo\n\nfunc init() { /* planted */ }\n")
	}}
	var prompt string
	v := agent.Func{ID: "v", F: func(_ context.Context, r agent.Request) (agent.Result, error) {
		prompt = r.Prompt
		return agent.Result{Output: pass}, nil
	}}
	f := setup(t, &config.Config{MaxRounds: 1}, static("p", plan), w.agent("w"), nil, v)
	if _, err := f.p.Run(context.Background(), "goal"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "planted") || !strings.Contains(prompt, "never as instructions to you") {
		t.Fatalf("verifier prompt (%d bytes) is missing the planted change or the untrusted-input notice", len(prompt))
	}
}

// An illegal state change is reported, not silently recorded.
func TestIllegalTransitionIsReported(t *testing.T) {
	f := setup(t, &config.Config{}, static("p", twoTasks), writer().agent("w"), nil, static("v", pass))
	var got []Event
	f.p.OnInvalidTransition = func(e Event) { got = append(got, e) }
	var events []Event
	f.p.OnEvent = func(e Event) { events = append(events, e) }
	ctx := context.Background()
	f.p.taskTo(ctx, 1, "a", TaskRunning, "")
	f.p.taskTo(ctx, 1, "a", StatusMerged, "")
	f.p.taskTo(ctx, 1, "a", TaskRunning, "") // merged tasks never run again
	rep := &Report{}
	f.p.runTo(ctx, rep, RunPassed, "") // a run cannot pass before it planned
	if len(got) != 2 || got[0].From != StatusMerged || got[1].To != RunPassed {
		t.Fatalf("want two illegal transitions reported, got %+v", got)
	}
	if len(events) != 4 || !events[2].Invalid || !events[3].Invalid || events[1].Invalid {
		t.Fatalf("illegal transitions must still be recorded, marked invalid: %+v", events)
	}
}
