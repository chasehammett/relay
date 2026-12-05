package pipeline

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

// Each test takes one agent down on purpose and checks two things: what
// relay recovered, and that it never reported a pass it had not earned.

var errDown error = &agent.HTTPError{Status: 503, URL: "http://model.test", Body: "service unavailable"}

// counting wraps an agent and fails its first n calls (n < 0: every call).
type counting struct {
	inner agent.Agent
	fail  int
	err   error // what a failing call returns; errDown if nil
	mu    sync.Mutex
	calls int
}

func (c *counting) Name() string { return c.inner.Name() }
func (c *counting) Run(ctx context.Context, r agent.Request) (agent.Result, error) {
	c.mu.Lock()
	c.calls++
	n := c.calls
	c.mu.Unlock()
	if c.fail < 0 || n <= c.fail {
		if c.err != nil {
			return agent.Result{}, c.err
		}
		return agent.Result{}, errDown
	}
	return c.inner.Run(ctx, r)
}

func (c *counting) count() int { c.mu.Lock(); defer c.mu.Unlock(); return c.calls }

const twoTasks = `{"summary":"s","tasks":[
	{"id":"a","title":"a","instructions":"x","acceptance":"y"},
	{"id":"b","title":"b","instructions":"x","acceptance":"y","depends_on":["a"]}]}`

func writer() *worker {
	return &worker{do: func(task string, _ int, dir string) error { return writeFile(dir, task+".txt", task+"\n") }}
}

func TestPlannerBlipIsRetried(t *testing.T) {
	planner := &counting{inner: static("planner", twoTasks), fail: 2}
	f := setup(t, &config.Config{}, planner, writer().agent("cheap"), nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil || !rep.Passed {
		t.Fatalf("passed=%v err=%v", rep.Passed, err)
	}
	if planner.count() != 3 || rep.Resilience.CallRetries != 2 || rep.Resilience.BreakerTrips != 0 {
		t.Fatalf("calls=%d stats=%+v", planner.count(), rep.Resilience)
	}
}

func TestDeadWorkerFallsBackAndBreakerTrips(t *testing.T) {
	cheap := &counting{inner: writer().agent("cheap"), fail: -1}
	strong := writer().agent("strong")
	f := setup(t, &config.Config{}, static("p", twoTasks), cheap, nil, static("v", pass))
	f.p.Fallbacks = map[string]agent.Agent{"cheap": strong}

	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil || !rep.Passed {
		t.Fatalf("passed=%v err=%v", rep.Passed, err)
	}
	for _, o := range rep.Outcomes {
		if o.Status != StatusMerged || o.Agent != "strong" {
			t.Fatalf("%s landed by %q (%s)", o.Task.ID, o.Agent, o.Status)
		}
	}
	// Three consecutive failures trip the breaker; task b never calls cheap again.
	if cheap.count() != 3 {
		t.Fatalf("dead worker called %d times, want 3", cheap.count())
	}
	r := rep.Resilience
	if r.BreakerTrips != 1 || len(r.AgentsTripped) != 1 || r.AgentsTripped[0] != "cheap" || r.Fallbacks != 2 {
		t.Fatalf("stats %+v", r)
	}
	msg := run(t, f.repoDir, "git", "log", "-1", "--format=%B", "relay/test/a")
	if !strings.Contains(msg, "Agent: strong completed") {
		t.Fatalf("commit should credit the agent that did the work: %q", msg)
	}
}

func TestDeadWorkerWithoutFallbackFailsSafely(t *testing.T) {
	cheap := &counting{inner: writer().agent("cheap"), fail: -1}
	f := setup(t, &config.Config{MaxRounds: 2}, static("p", twoTasks), cheap, nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatalf("a dead worker should not crash the run: %v", err)
	}
	if rep.Passed {
		t.Fatal("reported success with no worker")
	}
	if rep.Outcomes[0].Status != StatusFailed || rep.Outcomes[1].Status != StatusSkipped {
		t.Fatalf("%+v", rep.Outcomes)
	}
	if !strings.Contains(rep.Outcomes[0].Error, "circuit breaker open") && !strings.Contains(rep.Outcomes[0].Error, "503") {
		t.Fatalf("failure reason lost: %q", rep.Outcomes[0].Error)
	}
}

func TestDeadVerifierNeverPasses(t *testing.T) {
	verifier := &counting{inner: static("v", pass), fail: -1}
	f := setup(t, &config.Config{}, static("p", twoTasks), writer().agent("cheap"), nil, verifier)
	rep, err := f.p.Run(context.Background(), "goal")
	if err == nil || rep == nil || rep.Passed {
		t.Fatalf("want an error and no pass, got passed=%v err=%v", rep != nil && rep.Passed, err)
	}
	// The work that did land is kept for the human to review.
	if branchFile(t, f.repoDir, rep.Integration, "a.txt") != "a\n" {
		t.Fatal("landed work was lost")
	}
}

func TestDeadVerifierWithFallback(t *testing.T) {
	verifier := &counting{inner: static("flaky-verifier", pass), fail: -1}
	f := setup(t, &config.Config{}, static("p", twoTasks), writer().agent("cheap"), nil, verifier)
	f.p.Fallbacks = map[string]agent.Agent{"flaky-verifier": static("backup-verifier", pass)}
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil || !rep.Passed || rep.Resilience.Fallbacks != 1 {
		t.Fatalf("passed=%v err=%v stats=%+v", rep.Passed, err, rep.Resilience)
	}
}

func TestBackoffDoublesWithJitter(t *testing.T) {
	var waits []time.Duration
	planner := &counting{inner: static("planner", twoTasks), fail: 2}
	f := setup(t, &config.Config{Resilience: config.Resilience{BackoffSeconds: 1}}, planner, writer().agent("w"), nil, static("v", pass))
	f.p.Sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	if _, err := f.p.Run(context.Background(), "goal"); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 2 || waits[0] < time.Second || waits[0] > 1500*time.Millisecond ||
		waits[1] < 2*time.Second || waits[1] > 3*time.Second {
		t.Fatalf("waits %v, want ~1s then ~2s with up to 50%% jitter", waits)
	}
}

func TestRetriesCanBeDisabled(t *testing.T) {
	zero := 0
	planner := &counting{inner: static("planner", twoTasks), fail: 1}
	f := setup(t, &config.Config{Resilience: config.Resilience{CallRetries: &zero}}, planner, writer().agent("w"), nil, static("v", pass))
	if _, err := f.p.Run(context.Background(), "goal"); err == nil {
		t.Fatal("with retries off, one planner failure should end the run")
	}
	if planner.count() != 1 {
		t.Fatalf("planner called %d times", planner.count())
	}
}

// A worker that claims success but writes nothing must be retried like a
// failure and must never let the run pass.
func TestSilentNoopWorkerNeverPasses(t *testing.T) {
	noop := agent.Func{ID: "noop", F: func(context.Context, agent.Request) (agent.Result, error) {
		return agent.Result{Output: "All done!"}, nil
	}}
	f := setup(t, &config.Config{MaxAttempts: 2, MaxRounds: 2}, static("p", twoTasks), noop, nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed {
		t.Fatal("passed on a run where nothing was written")
	}
	if o := rep.Outcomes[0]; o.Status != StatusFailed || o.Attempts != 2 {
		t.Fatalf("no-op attempts should count as failures: %+v", o)
	}
}

// The same silent worker is rescued when an escalation agent is configured.
func TestSilentNoopWorkerIsEscalated(t *testing.T) {
	noop := agent.Func{ID: "noop", F: func(context.Context, agent.Request) (agent.Result, error) {
		return agent.Result{Output: "All done!"}, nil
	}}
	cfg := &config.Config{MaxAttempts: 1, EscalationAttempts: 1}
	f := setup(t, cfg, static("p", twoTasks), noop, writer().agent("strong"), static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil || !rep.Passed {
		t.Fatalf("passed=%v err=%v", rep.Passed, err)
	}
	for _, o := range rep.Outcomes {
		if !o.Escalated || o.Agent != "strong" {
			t.Fatalf("%+v", o)
		}
	}
}
