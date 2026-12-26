package factory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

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

// scripted is an agent whose answers come from a function, recording every
// prompt it was given.
type scripted struct {
	mu      sync.Mutex
	prompts []string
	answer  func(n int, req agent.Request) (string, error)
}

func (s *scripted) agent(id string) agent.Agent {
	return agent.Func{ID: id, F: func(_ context.Context, req agent.Request) (agent.Result, error) {
		s.mu.Lock()
		s.prompts = append(s.prompts, req.Prompt)
		n := len(s.prompts)
		s.mu.Unlock()
		out, err := s.answer(n, req)
		return agent.Result{Output: out, CostUSD: 0.01}, err
	}}
}

func (s *scripted) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prompts[len(s.prompts)-1]
}

// fakeRelay builds by committing a file on a new integration branch, and
// records the jobs it was given.
type fakeRelay struct {
	t      *testing.T
	repo   string
	mu     sync.Mutex
	jobs   []RelayJob
	passed bool
}

func (r *fakeRelay) run(ctx context.Context, job RelayJob) (RelayResult, error) {
	r.mu.Lock()
	r.jobs = append(r.jobs, job)
	r.mu.Unlock()
	branch := "relay/" + job.RunID + "/integration"
	wt := filepath.Join(r.t.TempDir(), "wt")
	run(r.t, r.repo, "git", "worktree", "add", "-q", "-b", branch, wt, job.From)
	os.WriteFile(filepath.Join(wt, job.RunID+".txt"), []byte(job.Goal), 0o644)
	run(r.t, wt, "git", "add", ".")
	run(r.t, wt, "git", "commit", "-q", "-m", "build "+job.RunID)
	run(r.t, r.repo, "git", "worktree", "remove", "--force", wt)
	return RelayResult{Branch: branch, Passed: r.passed, Summary: "built " + job.RunID, CostUSD: 0.5}, nil
}

type rig struct {
	repo   string
	f      *Foreman
	agents map[string]*scripted
	relay  *fakeRelay
}

func newRig(t *testing.T, bp config.Factory, agents map[string]*scripted) *rig {
	t.Helper()
	retryDelay = 20 * time.Millisecond
	repo := newRepo(t)
	cfg := &config.Config{Agents: map[string]config.AgentSpec{}, Roles: config.Roles{Planner: "w", Worker: "w", Verifier: "w"}, Factory: &bp,
		Parallel: 2, MaxAttempts: 2, MaxRounds: 1, MaxTasks: 10, MaxFixTasks: 5,
		Resilience: config.Resilience{BackoffSeconds: 0.001, MaxBackoffSeconds: 0.01}}
	agents["w"] = &scripted{answer: func(int, agent.Request) (string, error) { return "unused", nil }}
	for name := range agents {
		cfg.Agents[name] = config.AgentSpec{Type: "cli", Command: []string{"true"}}
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	build := func(c *config.Config) *config.Builder {
		return config.NewBuilder(context.Background(), c, func(name string, _ func() (agent.Agent, error)) (agent.Agent, error) {
			return agents[name].agent(name), nil
		})
	}
	store, err := OpenStore(filepath.Join(repo, ".relay", "factory"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	f, err := NewForeman(repo, cfg, "", store, build)
	if err != nil {
		t.Fatal(err)
	}
	fr := &fakeRelay{t: t, repo: repo, passed: true}
	f.Relay = fr.run
	f.Every = 10 * time.Millisecond
	return &rig{repo: repo, f: f, agents: agents, relay: fr}
}

func (r *rig) idle(t *testing.T) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return r.f.RunUntilIdle(ctx)
}

func answers(list ...string) *scripted {
	return &scripted{answer: func(n int, _ agent.Request) (string, error) {
		return list[min(n, len(list))-1], nil
	}}
}

func zstackLine() config.Factory {
	return config.Factory{Stages: []config.Stage{
		{Name: "office-hours", Kind: config.StageAgent, Agent: "small"},
		{Name: "build", Kind: config.StageRelay, Cascade: []string{"small", "big"}},
		{Name: "review", Kind: config.StageAgent, Agent: "big", Pass: config.PassVerdict, OnFail: "build"},
		{Name: "qa", Kind: config.StageGate, Run: "test -f README.md"},
		{Name: "ship", Kind: config.StageHuman},
	}}
}

// An item walks every kind of stage, and waits for the human at the end.
func TestItemWalksTheLine(t *testing.T) {
	small := answers("# Brief\nSmallest version: a greeting.")
	big := answers("Every criterion met.\nVERDICT: PASS")
	r := newRig(t, zstackLine(), map[string]*scripted{"small": small, "big": big})
	it, err := r.f.Add("Add a greeting", "Say hello on start.")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Waiting || got.Stage != "ship" {
		t.Fatalf("item should wait at ship, is %s at %s (%s)", got.Status, got.Stage, got.Reason)
	}
	if !strings.HasPrefix(got.Branch, "relay/f-") {
		t.Fatalf("branch = %q", got.Branch)
	}
	// The build was handed the brief, and the reviewer saw the diff.
	if g := r.relay.jobs[0].Goal; !strings.Contains(g, "Smallest version: a greeting.") {
		t.Errorf("build goal lacks the brief:\n%s", g)
	}
	if p := big.last(); !strings.Contains(p, "```diff") || !strings.Contains(p, "VERDICT: PASS") {
		t.Errorf("review prompt lacks the diff or the verdict rule:\n%s", p)
	}
	if _, err := r.f.Decide(it.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	got, _ = r.f.Store.Get(it.ID)
	if got.Status != Done {
		t.Fatalf("status after approval = %s", got.Status)
	}
	if got.CostUSD < 0.52 {
		t.Errorf("cost = %v, want stage costs summed", got.CostUSD)
	}
	if a, _ := r.f.Store.ReadArtifact(it.ID, "office-hours-1.md"); !strings.Contains(a, "playbook: built-in:office-hours") {
		t.Errorf("artifact should record its playbook:\n%s", a)
	}
}

// A failing review sends the item back to build with the review as
// feedback, and the rework goes to the next model in the cascade.
func TestReworkEscalatesThroughTheCascade(t *testing.T) {
	small := answers("brief")
	big := answers("Missing the error case on empty input.\nVERDICT: FAIL", "Fixed.\nVERDICT: PASS")
	r := newRig(t, zstackLine(), map[string]*scripted{"small": small, "big": big})
	it, _ := r.f.Add("Parse input", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	if len(r.relay.jobs) != 2 {
		t.Fatalf("builds = %d, want 2", len(r.relay.jobs))
	}
	first, second := r.relay.jobs[0], r.relay.jobs[1]
	if first.Worker.Name() != "small" || second.Worker.Name() != "big" {
		t.Errorf("workers = %s, %s; want small then big", first.Worker.Name(), second.Worker.Name())
	}
	if !strings.Contains(second.Goal, "Missing the error case on empty input.") {
		t.Errorf("rework goal lacks the review feedback:\n%s", second.Goal)
	}
	if !strings.HasPrefix(second.From, "relay/"+first.RunID) {
		t.Errorf("rework should build on the first attempt's branch, starts from %q", second.From)
	}
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Waiting || got.Feedback != "" {
		t.Errorf("status %s feedback %q", got.Status, got.Feedback)
	}
}

// Past the rework limit the item fails, with the reason.
func TestReworkLimit(t *testing.T) {
	bp := zstackLine()
	bp.Stages[2].MaxRework = 1
	small := answers("brief")
	big := answers("Still wrong.\nVERDICT: FAIL")
	r := newRig(t, bp, map[string]*scripted{"small": small, "big": big})
	a, _ := r.f.Add("First", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	got, _ := r.f.Store.Get(a.ID)
	if got.Status != Failed || !strings.Contains(got.Reason, "rework limit is 1") || len(r.relay.jobs) != 2 {
		t.Errorf("%s %q after %d builds", got.Status, got.Reason, len(r.relay.jobs))
	}
}

// Enough failures in a row stop the line in front of the next item. One
// station with WIP 1 makes the order certain: items run one at a time.
func TestAndonStopsTheLine(t *testing.T) {
	bp := config.Factory{WIP: 1, StopAfterFailures: 2, Stages: []config.Stage{
		{Name: "review", Kind: config.StageAgent, Agent: "big", Pass: config.PassVerdict}}}
	r := newRig(t, bp, map[string]*scripted{"big": answers("Wrong.\nVERDICT: FAIL")})
	a, _ := r.f.Add("First", "")
	b, _ := r.f.Add("Second", "")
	c, _ := r.f.Add("Third", "")
	err := r.idle(t)
	if err == nil || !strings.Contains(err.Error(), "line stopped") {
		t.Fatalf("want the line stopped, got %v", err)
	}
	for _, id := range []string{a.ID, b.ID} {
		if got, _ := r.f.Store.Get(id); got.Status != Failed {
			t.Errorf("%s: %s", id, got.Status)
		}
	}
	if got, _ := r.f.Store.Get(c.ID); got.Status != Queued || len(got.History) != 0 {
		t.Errorf("the third item should never have started: %s, %d visits", got.Status, len(got.History))
	}
	r.f.Start()
	if stopped, _ := r.f.Line(); stopped {
		t.Error("Start should clear the stop")
	}
}

// A crashing agent is retried twice, then the item fails with the error.
func TestStationErrorsAreRetriedThenFail(t *testing.T) {
	bp := config.Factory{StopAfterFailures: -1, Stages: []config.Stage{{Name: "spec", Kind: config.StageAgent, Agent: "flaky"}}}
	flaky := &scripted{answer: func(int, agent.Request) (string, error) { return "", errors.New("connection refused") }}
	r := newRig(t, bp, map[string]*scripted{"flaky": flaky})
	it, _ := r.f.Add("Anything", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Failed || len(got.History) != 3 || !strings.Contains(got.Reason, "connection refused") {
		t.Fatalf("status %s, %d visits, reason %q", got.Status, len(got.History), got.Reason)
	}
	// Retries wait: 20ms, then 40ms (retryDelay is shortened for tests).
	if gap := got.History[2].Started.Sub(got.History[1].Ended); gap < 40*time.Millisecond {
		t.Errorf("the second retry came %v after the error; it should back off", gap)
	}
	if _, err := r.f.Retry(it.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = r.f.Store.Get(it.ID)
	if got.Status != Queued {
		t.Errorf("retried item is %s", got.Status)
	}
}

// A verdict stage with no VERDICT line is a station error, not a pass.
func TestMissingVerdictIsNotAPass(t *testing.T) {
	bp := config.Factory{StopAfterFailures: -1, Stages: []config.Stage{{Name: "review", Kind: config.StageAgent, Agent: "r", Pass: config.PassVerdict}}}
	r := newRig(t, bp, map[string]*scripted{"r": answers("Looks fine to me.")})
	it, _ := r.f.Add("x", "")
	_ = r.idle(t)
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Failed || got.History[0].Result != "error" {
		t.Fatalf("status %s, first result %s", got.Status, got.History[0].Result)
	}
}

// A failing gate sends work back; its output is the feedback.
func TestGateFailureIsFeedback(t *testing.T) {
	bp := config.Factory{Stages: []config.Stage{
		{Name: "build", Kind: config.StageRelay},
		{Name: "qa", Kind: config.StageGate, Run: `test "$(ls *.txt | wc -l)" -ge 2 || { echo "need two builds, branch {branch}"; exit 1; }`, OnFail: "build"},
	}}
	r := newRig(t, bp, map[string]*scripted{})
	it, _ := r.f.Add("two builds", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Done || len(r.relay.jobs) != 2 {
		t.Fatalf("status %s after %d builds", got.Status, len(r.relay.jobs))
	}
	if !strings.Contains(r.relay.jobs[1].Goal, "need two builds, branch 'relay/") {
		t.Errorf("gate output should reach the rework, with {branch} filled in:\n%s", r.relay.jobs[1].Goal)
	}
	if r.relay.jobs[1].Worker != nil {
		t.Error("a relay stage with no agent should use roles.worker")
	}
}

// Rejecting at a human stage reworks with the operator's note.
func TestHumanRejectReworks(t *testing.T) {
	bp := config.Factory{Stages: []config.Stage{
		{Name: "spec", Kind: config.StageAgent, Agent: "s"},
		{Name: "approve", Kind: config.StageHuman, OnFail: "spec"},
	}}
	s := answers("spec v1", "spec v2")
	r := newRig(t, bp, map[string]*scripted{"s": s})
	it, _ := r.f.Add("x", "")
	_ = r.idle(t)
	if _, err := r.f.Decide(it.ID, false, "Cover the offline case."); err != nil {
		t.Fatal(err)
	}
	_ = r.idle(t)
	if p := s.last(); !strings.Contains(p, "Cover the offline case.") {
		t.Errorf("respec prompt lacks the note:\n%s", p)
	}
	if _, err := r.f.Decide(it.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.f.Decide(it.ID, true, ""); err == nil {
		t.Error("deciding twice should fail")
	}
}

// Every item's prompt at a station starts with the same text, so a local
// server's prefix cache covers the playbook for all of them.
func TestStationPromptsShareAPrefix(t *testing.T) {
	bp := config.Factory{Stages: []config.Stage{{Name: "spec", Kind: config.StageAgent, Agent: "s"}}}
	s := answers("ok")
	r := newRig(t, bp, map[string]*scripted{"s": s})
	r.f.Add("Alpha feature", "first")
	r.f.Add("Beta feature", "second")
	_ = r.idle(t)
	a, b := s.prompts[0], s.prompts[1]
	cut := strings.Index(a, "## Work item")
	if cut < 200 || a[:cut] != b[:cut] {
		t.Fatalf("prompts differ before the work item (cut %d)", cut)
	}
	if !strings.Contains(a[:cut], "# Spec") {
		t.Error("the shared prefix should hold the playbook")
	}
}

// WIP limits cap how many items a stage works on at once.
func TestWIPLimit(t *testing.T) {
	bp := config.Factory{WIP: 2, Stages: []config.Stage{{Name: "spec", Kind: config.StageAgent, Agent: "s"}}}
	var mu sync.Mutex
	inflight, peak := 0, 0
	s := &scripted{answer: func(int, agent.Request) (string, error) {
		mu.Lock()
		inflight++
		peak = max(peak, inflight)
		both := peak >= 2
		mu.Unlock()
		for end := time.Now().Add(5 * time.Second); !both && time.Now().Before(end); { // the first waits for company
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			both = peak >= 2
			mu.Unlock()
		}
		time.Sleep(20 * time.Millisecond) // long enough for a third to show up
		mu.Lock()
		inflight--
		mu.Unlock()
		return "ok", nil
	}}
	r := newRig(t, bp, map[string]*scripted{"s": s})
	for i := range 5 {
		r.f.Add(fmt.Sprintf("item %d", i), "")
	}
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	if peak != 2 {
		t.Errorf("peak in flight = %d, want 2", peak)
	}
}

// Canceling stops a running stage.
func TestCancelStopsARunningStage(t *testing.T) {
	bp := config.Factory{Stages: []config.Stage{{Name: "spec", Kind: config.StageAgent, Agent: "s"}}}
	started := make(chan struct{})
	s := &scripted{}
	r := newRig(t, bp, map[string]*scripted{"s": s})
	s.answer = func(int, agent.Request) (string, error) { return "", nil }
	r.agents["s"] = s
	block := agent.Func{ID: "s", F: func(ctx context.Context, _ agent.Request) (agent.Result, error) {
		close(started)
		<-ctx.Done()
		return agent.Result{}, ctx.Err()
	}}
	r.f.newB = func(c *config.Config) *config.Builder {
		return config.NewBuilder(context.Background(), c, func(string, func() (agent.Agent, error)) (agent.Agent, error) { return block, nil })
	}
	cfg, _ := r.f.Config()
	r.f.SetConfig(cfg)
	it, _ := r.f.Add("slow", "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.f.Run(ctx); close(done) }()
	<-started
	if _, err := r.f.Cancel(it.ID); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Canceled {
		t.Fatalf("status %s", got.Status)
	}
}

// Reopening after a crash puts running items back in the queue, and a
// second process cannot open the same store.
func TestStoreRecoversAndLocks(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	it, _ := s.Add("crash me", "", "spec")
	s.Update(it.ID, func(x *Item) error {
		x.Status = Running
		x.History = append(x.History, Step{Stage: "spec", Visit: 1, Started: time.Now()})
		return nil
	})
	if _, err := OpenStore(dir); err == nil || !strings.Contains(err.Error(), "already open") {
		t.Fatalf("second open: %v", err)
	}
	// Simulate a crash: the lock names a pid that no longer exists.
	os.WriteFile(filepath.Join(dir, "lock"), []byte("999999999\n"), 0o644)
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, _ := s2.Get(it.ID)
	if got.Status != Queued || got.History[0].Result != interrupted {
		t.Fatalf("recovered item: %s %q", got.Status, got.History[0].Result)
	}
	if _, err := s2.ReadArtifact(it.ID, "../../lock"); err == nil {
		t.Error("artifact names must not escape the item directory")
	}
}

func TestVerdict(t *testing.T) {
	for in, want := range map[string]string{
		"text\nVERDICT: PASS":                 "pass",
		"**Verdict:** fail":                   "fail",
		"VERDICT: PASS\nlater\nVERDICT: FAIL": "fail",
		"verdict - Pass":                      "pass",
	} {
		if got, ok := verdict(in); !ok || got != want {
			t.Errorf("verdict(%q) = %q, %v", in, got, ok)
		}
	}
	if _, ok := verdict("no decision here"); ok {
		t.Error("no verdict line should report none")
	}
}

func TestStats(t *testing.T) {
	now := time.Now()
	items := []*Item{
		{Status: Done, Created: now.Add(-time.Hour), Updated: now, CostUSD: 2, History: []Step{
			{Stage: "build", Agent: "small", Started: now, Ended: now.Add(time.Minute), Result: "pass"},
			{Stage: "review", Agent: "big", Started: now, Ended: now.Add(time.Minute), Result: "fail"},
			{Stage: "review", Agent: "big", Started: now, Ended: now.Add(time.Minute), Result: "pass"},
		}},
		{Status: Done, Created: now.Add(-time.Hour), Updated: now, CostUSD: 1, History: []Step{
			{Stage: "build", Agent: "small", Started: now, Ended: now.Add(3 * time.Minute), Result: "pass"},
		}},
		{Status: Queued, Stage: "review"},
	}
	s := Compute(items, []string{"build", "review"})
	if s.Done != 2 || s.Active != 1 || s.CostPerDone != 1.5 || s.FirstPassRate != 0.5 {
		t.Fatalf("%+v", s)
	}
	if s.Stages[0].Stage != "build" || s.Stages[0].AvgTime != 2*time.Minute {
		t.Errorf("build stats %+v", s.Stages[0])
	}
	if s.Stages[0].SentBack != 0 {
		t.Errorf("without a following step the rework target is unknown: %+v", s.Stages[0])
	}
	items[0].History = append(items[0].History[:2:2], Step{Stage: "build", Agent: "big", Started: now, Ended: now.Add(time.Minute), Result: "pass"}, items[0].History[2])
	s = Compute(items, []string{"build", "review"})
	if s.ByAgent[1].Agent != "small" || s.ByAgent[1].SentBack != 1 || s.ByAgent[0].SentBack != 0 {
		t.Errorf("the first build should count as sent back: %+v", s.ByAgent)
	}
	if s.Stages[1].PassRate != 0.5 || s.Stages[1].InStage != 1 {
		t.Errorf("review stats %+v", s.Stages[1])
	}
}

func TestBlueprintValidation(t *testing.T) {
	base := func() *config.Config {
		return &config.Config{Agents: map[string]config.AgentSpec{"a": {Type: "cli", Command: []string{"x"}}},
			Roles: config.Roles{Planner: "a", Worker: "a", Verifier: "a"}}
	}
	for want, f := range map[string]config.Factory{
		"needs at least one stage":   {},
		"duplicate stage name":       {Stages: []config.Stage{{Name: "x", Kind: "human"}, {Name: "x", Kind: "human"}}},
		"unknown agent":              {Stages: []config.Stage{{Name: "x", Kind: "agent", Agent: "nope"}}},
		"gate stages need run":       {Stages: []config.Stage{{Name: "x", Kind: "gate"}}},
		"point back to an earlier":   {Stages: []config.Stage{{Name: "x", Kind: "human", OnFail: "y"}, {Name: "y", Kind: "human"}}},
		"unknown kind":               {Stages: []config.Stage{{Name: "x", Kind: "robot"}}},
		"may not contain spaces":     {Stages: []config.Stage{{Name: "a b", Kind: "human"}}},
		"agent stages need an agent": {Stages: []config.Stage{{Name: "x", Kind: "agent"}}},
	} {
		c := base()
		c.Factory = &f
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
	c := base()
	f := DefaultBlueprint("a", "a")
	c.Factory = &f
	if err := c.Validate(); err != nil {
		t.Errorf("default blueprint: %v", err)
	}
}

func TestPlaybookFromSkillsRepo(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "skills", "g", "review"), 0o755)
	os.WriteFile(filepath.Join(dir, "skills", "g", "review", "SKILL.md"), []byte("---\nname: review\n---\n\n# Their review\nBe strict."), 0o644)
	pb := ResolvePlaybook("zstack:review", "code-review", dir, "")
	if pb.Text != "# Their review\nBe strict." || !strings.HasSuffix(pb.Source, "SKILL.md") {
		t.Fatalf("%+v", pb)
	}
	if pb := ResolvePlaybook("zstack:spec", "spec", dir, ""); pb.Source != "built-in:spec" {
		t.Errorf("missing skill should fall back to built-in, got %s", pb.Source)
	}
	if pb := ResolvePlaybook("", "weird-station", dir, ""); pb.Source != "built-in:generic" {
		t.Errorf("got %s", pb.Source)
	}
}

// The real relay stage: plan, a worker in a worktree, merge, verify, on a
// branch the next station reads.
func TestRealRelayStage(t *testing.T) {
	bp := config.Factory{Stages: []config.Stage{
		{Name: "build", Kind: config.StageRelay},
		{Name: "qa", Kind: config.StageGate, Run: "grep -q 'built by w' feature.txt"},
	}}
	w := &scripted{answer: func(_ int, req agent.Request) (string, error) {
		switch {
		case strings.Contains(req.Prompt, "You are the PLANNER"):
			return `{"summary":"one","tasks":[{"id":"t1","title":"write it","instructions":"create feature.txt","acceptance":"exists"}]}`, nil
		case strings.Contains(req.Prompt, "You are a WORKER"):
			return "done", os.WriteFile(filepath.Join(req.Dir, "feature.txt"), []byte("built by w\n"), 0o644)
		case strings.Contains(req.Prompt, "You are the VERIFIER"):
			return `{"pass": true, "summary": "ok", "issues": []}`, nil
		}
		return "", errors.New("unexpected prompt")
	}}
	r := newRig(t, bp, map[string]*scripted{})
	r.agents["w"] = w
	r.f.Relay = nil // the real pipeline
	it, _ := r.f.Add("Feature", "make feature.txt")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Done || !strings.HasSuffix(got.Branch, "/integration") || len(got.RunIDs) != 1 {
		t.Fatalf("%s at %s, branch %q, reason %q", got.Status, got.Stage, got.Branch, got.Reason)
	}
	if out := run(t, r.repo, "git", "show", got.Branch+":feature.txt"); out != "built by w" {
		t.Errorf("branch content %q", out)
	}
	if _, err := os.Stat(filepath.Join(r.repo, ".relay", "runs", got.RunIDs[0], "report.json")); err != nil {
		t.Errorf("the run should leave its report for relay view: %v", err)
	}
	if list := run(t, r.repo, "git", "worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Errorf("worktrees left behind:\n%s", list)
	}
}
