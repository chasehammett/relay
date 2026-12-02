package pipeline

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/workspace"
)

// These tests drive the real pipeline against a real git repository.
// Only the agents are fakes.

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q", "-b", "main")
	run(t, dir, "git", "config", "user.name", "Test Dev")
	run(t, dir, "git", "config", "user.email", "dev@example.com")
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# demo\n"), 0o644)
	run(t, dir, "git", "add", ".")
	run(t, dir, "git", "commit", "-q", "-m", "init")
	return dir
}

var taskRe = regexp.MustCompile(`TASK (\S+):`)

func taskID(prompt string) string {
	m := taskRe.FindStringSubmatch(prompt)
	if m == nil {
		return ""
	}
	return m[1]
}

func static(id, out string) agent.Agent {
	return agent.Func{ID: id, F: func(context.Context, agent.Request) (agent.Result, error) {
		return agent.Result{Output: out}, nil
	}}
}

// worker builds a fake worker from a per-task behaviour, counting calls.
type worker struct {
	mu    sync.Mutex
	calls map[string]int
	do    func(task string, call int, dir string) error
}

func (w *worker) agent(id string) agent.Agent {
	return agent.Func{ID: id, F: func(_ context.Context, r agent.Request) (agent.Result, error) {
		id := taskID(r.Prompt)
		w.mu.Lock()
		if w.calls == nil {
			w.calls = map[string]int{}
		}
		w.calls[id]++
		n := w.calls[id]
		w.mu.Unlock()
		return agent.Result{Output: "done", CostUSD: 0.01}, w.do(id, n, r.Dir)
	}}
}

func writeFile(dir, name, content string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
}

type fixture struct {
	repoDir string
	p       *Pipeline
}

func setup(t *testing.T, cfg *config.Config, planner, wk, esc, verifier agent.Agent) fixture {
	t.Helper()
	dir := newRepo(t)
	ctx := context.Background()
	repo, err := workspace.Open(ctx, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close(context.Background()) })
	led, _ := ledger.Open(filepath.Join(t.TempDir(), "ledger.jsonl"))
	t.Cleanup(func() { led.Close() })
	if cfg.MaxAttempts == 0 {
		cfg.MaxAttempts = 2
	}
	if cfg.Parallel == 0 {
		cfg.Parallel = 4
	}
	if cfg.MaxRounds == 0 {
		cfg.MaxRounds = 2
	}
	return fixture{dir, &Pipeline{Cfg: cfg, Planner: planner, Worker: wk, Escalation: esc, Verifier: verifier, Repo: repo, Ledger: led}}
}

func branchFile(t *testing.T, dir, branch, file string) string {
	t.Helper()
	cmd := exec.Command("git", "show", branch+":"+file)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

const pass = `{"pass": true, "summary": "looks right", "issues": []}`

func TestHappyPathWithRetryAndDependencies(t *testing.T) {
	plan := "Plan below.\n```json\n" + `{"summary":"two files","tasks":[
		{"id":"t1","title":"add a","instructions":"write a.txt","acceptance":"a.txt says A"},
		{"id":"t2","title":"add b","instructions":"write b.txt","acceptance":"b.txt","depends_on":["t1"]}]}` + "\n```"
	w := &worker{do: func(task string, call int, dir string) error {
		switch task {
		case "t1":
			if call == 1 {
				return writeFile(dir, "a.txt", "wrong\n") // gate rejects this
			}
			return writeFile(dir, "a.txt", "A\n")
		case "t2":
			// depends_on means t1's work must already be in this worktree
			if _, err := os.Stat(filepath.Join(dir, "a.txt")); err != nil {
				return errors.New("t2 started without t1's change")
			}
			return writeFile(dir, "b.txt", "B\n")
		}
		return errors.New("unexpected task " + task)
	}}
	cfg := &config.Config{Gates: []config.Gate{{Name: "content", Run: `test ! -f a.txt || grep -qx A a.txt`}}}
	f := setup(t, cfg, static("planner", plan), w.agent("cheap"), nil, static("verifier", pass))

	rep, err := f.p.Run(context.Background(), "make a and b")
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed || !rep.GatesPassed || rep.Rounds != 1 {
		t.Fatalf("report: %+v", rep)
	}
	if w.calls["t1"] != 2 || w.calls["t2"] != 1 {
		t.Fatalf("calls: %v", w.calls)
	}
	for _, o := range rep.Outcomes {
		if o.Status != StatusMerged {
			t.Fatalf("%s: %s %s", o.Task.ID, o.Status, o.Error)
		}
	}
	if branchFile(t, f.repoDir, rep.Integration, "a.txt") != "A\n" || branchFile(t, f.repoDir, rep.Integration, "b.txt") != "B\n" {
		t.Fatal("integration branch missing work")
	}
	// The user's branch is untouched and the worktree is clean.
	if branchFile(t, f.repoDir, "main", "a.txt") != "" {
		t.Fatal("main was modified")
	}
	if st := run(t, f.repoDir, "git", "status", "--porcelain"); st != "" {
		t.Fatalf("user checkout dirty: %q", st)
	}
	// Commits carry the developer as author and one Agent line, no co-author trailers.
	msg := run(t, f.repoDir, "git", "log", "-1", "--format=%an%n%B", "relay/test/t1")
	if !strings.HasPrefix(msg, "Test Dev\nadd a") || !strings.Contains(msg, "Agent: cheap completed relay task t1") || strings.Contains(msg, "Co-Authored-By") {
		t.Fatalf("commit: %q", msg)
	}
	if f.p.Ledger.Total() < 0.029 {
		t.Fatalf("ledger total %v", f.p.Ledger.Total())
	}
}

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
