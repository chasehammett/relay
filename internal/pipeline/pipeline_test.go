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
	"time"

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
	noSleep := func(context.Context, time.Duration) error { return nil }
	// Every pipeline test also checks the state machine: any illegal
	// transition fails the test.
	invalid := func(e Event) {
		t.Errorf("illegal %s transition %q -> %q (task %s, round %d)", e.Kind, e.From, e.To, e.Task, e.Round)
	}
	return fixture{dir, &Pipeline{Cfg: cfg, Planner: planner, Worker: wk, Escalation: esc, Verifier: verifier,
		Repo: repo, Ledger: led, Sleep: noSleep, OnInvalidTransition: invalid}}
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

// A scoped gate sees only the files its task changed; the merged result gets
// the full run.
func TestScopedGatesSeeOnlyTheirTask(t *testing.T) {
	log := filepath.Join(t.TempDir(), "gate.log")
	plan := `{"summary":"s","tasks":[
		{"id":"a","title":"a","instructions":"x","acceptance":"y"},
		{"id":"b","title":"b","instructions":"x","acceptance":"y","depends_on":["a"]}]}`
	w := &worker{do: func(task string, _ int, dir string) error { return writeFile(dir, task+".txt", task+"\n") }}
	cfg := &config.Config{Gates: []config.Gate{{Name: "scoped", Run: "echo {files} >> " + log, Scope: config.ScopeChanged}}}
	f := setup(t, cfg, static("p", plan), w.agent("w"), nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil || !rep.Passed {
		t.Fatalf("passed=%v err=%v", rep.Passed, err)
	}
	b, _ := os.ReadFile(log)
	if got := string(b); got != "a.txt\nb.txt\n.\n" {
		t.Fatalf("gate invocations:\n%s", got)
	}
}

// Workers get the gates as Request.Check, so relay's harness can fix a broken
// change inside one call; the gates still decide after the call.
func TestWorkersCanRunTheGatesInsideTheirCall(t *testing.T) {
	plan := `{"summary":"one","tasks":[{"id":"t1","title":"add a","instructions":"write a.txt","acceptance":"A"}]}`
	var outputs []string
	wk := agent.Func{ID: "w", F: func(ctx context.Context, r agent.Request) (agent.Result, error) {
		if r.Check == nil {
			return agent.Result{}, errors.New("worker request has no Check")
		}
		writeFile(r.Dir, "a.txt", "wrong\n")
		out, ok := r.Check(ctx)
		outputs = append(outputs, out)
		if ok {
			return agent.Result{}, errors.New("the check passed a wrong change")
		}
		writeFile(r.Dir, "a.txt", "A\n")
		if _, ok := r.Check(ctx); !ok {
			return agent.Result{}, errors.New("the check failed a right change")
		}
		return agent.Result{Output: "done"}, nil
	}}
	var verifierHadCheck bool
	ver := agent.Func{ID: "v", F: func(_ context.Context, r agent.Request) (agent.Result, error) {
		verifierHadCheck = r.Check != nil
		return agent.Result{Output: pass}, nil
	}}
	cfg := &config.Config{Gates: []config.Gate{{Name: "content", Run: `grep -qx A a.txt`}}}
	f := setup(t, cfg, static("planner", plan), wk, nil, ver)
	rep, err := f.p.Run(context.Background(), "make a")
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed || rep.Outcomes[0].Attempts != 1 {
		t.Fatalf("one attempt should land: %+v", rep.Outcomes[0])
	}
	if len(outputs) != 1 || !strings.Contains(outputs[0], "content") {
		t.Errorf("check output should name the failing gate: %q", outputs)
	}
	if verifierHadCheck {
		t.Error("only workers get the gates")
	}
}
