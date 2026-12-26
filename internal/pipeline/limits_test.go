package pipeline

// Tests for the limits the independent review found leaking: the budget
// inside a tool loop, retries of errors that can never succeed, Retry-After,
// the backoff ceiling, and a breaker tripped by one hard task.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

const abc = `{"summary":"s","tasks":[
	{"id":"a","title":"a","instructions":"x","acceptance":"y"},
	{"id":"b","title":"b","instructions":"x","acceptance":"y"},
	{"id":"c","title":"c","instructions":"x","acceptance":"y"}]}`

// loopAgent imitates an API agent: turns model turns, each costing perTurn,
// reporting spend after each one the way the Bedrock and OpenAI adapters do.
func loopAgent(id string, turns int, perTurn float64, calls *int, mu *sync.Mutex) agent.Agent {
	return agent.Func{ID: id, F: func(_ context.Context, r agent.Request) (agent.Result, error) {
		mu.Lock()
		*calls++
		mu.Unlock()
		res := agent.Result{}
		for i := 1; i <= turns; i++ {
			res.CostUSD = float64(i) * perTurn
			if r.Spend != nil {
				if err := r.Spend(res.CostUSD); err != nil {
					return res, fmt.Errorf("stopped after turn %d: %w", i, err)
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		return res, writeFile(r.Dir, taskID(r.Prompt)+".txt", "x\n")
	}}
}

// Review: a $1 budget spent $50 inside one 10-turn tool loop, because the
// budget was only checked between calls.
func TestBudgetHoldsInsideToolLoop(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	plan := `{"summary":"s","tasks":[{"id":"a","title":"a","instructions":"x","acceptance":"y"}]}`
	w := loopAgent("w", 10, 0.30, &calls, &mu)
	f := setup(t, &config.Config{BudgetUSD: 1}, static("p", plan), w, nil, static("v", pass))
	_, err := f.p.Run(context.Background(), "goal")
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("want budget error, got %v", err)
	}
	if spent := f.p.Ledger.Total(); spent > 1.0+0.30+1e-9 {
		t.Fatalf("spent $%.2f on a $1 budget; at most one turn past it is allowed", spent)
	}
}

// Parallel workers see each other's in-flight spend.
func TestBudgetCountsParallelCallsInFlight(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	w := loopAgent("w", 20, 0.05, &calls, &mu)
	f := setup(t, &config.Config{BudgetUSD: 1, Parallel: 3}, static("p", abc), w, nil, static("v", pass))
	_, err := f.p.Run(context.Background(), "goal")
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("want budget error, got %v", err)
	}
	// Three calls in flight can each be one turn past the check.
	if spent := f.p.Ledger.Total(); spent > 1.0+3*0.05+1e-9 {
		t.Fatalf("spent $%.2f on a $1 budget with 3 parallel workers", spent)
	}
}

// Review: a 401 was retried exactly like a 500. It cannot succeed, so the
// call goes straight to the fallback.
func TestNonRetryableErrorGoesStraightToFallback(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	unauthorized := agent.Func{ID: "keyless", F: func(context.Context, agent.Request) (agent.Result, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return agent.Result{}, &agent.HTTPError{Status: 401, URL: "http://model.test", Body: "bad key"}
	}}
	plan := `{"summary":"s","tasks":[{"id":"a","title":"a","instructions":"x","acceptance":"y"}]}`
	f := setup(t, &config.Config{}, static("p", plan), unauthorized, nil, static("v", pass))
	f.p.Fallbacks = map[string]agent.Agent{"keyless": writer().agent("backup")}
	var waits []time.Duration
	f.p.Sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil || !rep.Passed {
		t.Fatalf("passed=%v err=%v", rep.Passed, err)
	}
	if calls != 1 || len(waits) != 0 || rep.Resilience.CallRetries != 0 {
		t.Fatalf("a 401 should be tried once with no backoff: calls=%d waits=%v stats=%+v", calls, waits, rep.Resilience)
	}
}

// Review: Retry-After: 10 was ignored (retry came after 2.7 s). It is now
// honoured, up to max_backoff_seconds.
func TestRetryAfterIsHonouredAndCapped(t *testing.T) {
	for _, tc := range []struct {
		retryAfter, max float64
		want            time.Duration
	}{{10, 60, 10 * time.Second}, {600, 30, 30 * time.Second}} {
		planner := &counting{inner: static("p", twoTasks), fail: 1}
		planner.err = &agent.HTTPError{Status: 429, RetryAfter: time.Duration(tc.retryAfter) * time.Second}
		f := setup(t, &config.Config{Resilience: config.Resilience{BackoffSeconds: 1, MaxBackoffSeconds: tc.max}},
			planner, writer().agent("w"), nil, static("v", pass))
		var waits []time.Duration
		f.p.Sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
		if _, err := f.p.Run(context.Background(), "goal"); err != nil {
			t.Fatal(err)
		}
		if len(waits) != 1 || waits[0] != tc.want {
			t.Fatalf("Retry-After %vs with cap %vs: waits %v, want [%v]", tc.retryAfter, tc.max, waits, tc.want)
		}
	}
}

// Review: the delay doubled without limit, so call_retries: 10 waited over
// 17 minutes before the last try.
func TestBackoffIsCapped(t *testing.T) {
	f := setup(t, &config.Config{Resilience: config.Resilience{BackoffSeconds: 2, MaxBackoffSeconds: 60}},
		static("p", twoTasks), writer().agent("w"), nil, static("v", pass))
	for try := 1; try <= 40; try++ {
		if d := f.p.backoff(try); d <= 0 || d > 60*time.Second {
			t.Fatalf("try %d: delay %v outside (0, 60s]", try, d)
		}
	}
}

// Jitter must be present (a mutant without it survived the old test).
func TestBackoffHasJitter(t *testing.T) {
	f := setup(t, &config.Config{Resilience: config.Resilience{BackoffSeconds: 1}},
		static("p", twoTasks), writer().agent("w"), nil, static("v", pass))
	seen := map[time.Duration]bool{}
	for i := 0; i < 50; i++ {
		seen[f.p.backoff(2)] = true
	}
	if len(seen) < 5 {
		t.Fatalf("50 delays took only %d distinct values; jitter is missing", len(seen))
	}
}

// Review: one task the worker could not do (it exits 1, a task failure, not
// an outage) opened the breaker, so a healthy task failed without the worker
// ever running. Now only a streak across two different tasks, or transport
// failures, trip it.
func TestOneHardTaskDoesNotTripBreaker(t *testing.T) {
	// A real CLI agent: it exits 1 on task a and does the others.
	script := `id=$(printf '%s' "$1" | grep -o 'TASK [a-z]*' | head -1 | cut -d' ' -f2)
if [ "$id" = a ]; then echo "task a is beyond me" >&2; exit 1; fi
echo "$id" > "$id.txt"`
	w := &agent.CLI{ID: "w", Command: []string{"sh", "-c", script, "sh", agent.PromptPlaceholder}}
	f := setup(t, &config.Config{Parallel: 1, MaxRounds: 1, MaxAttempts: 3}, static("p", abc), w, nil, static("v", pass))
	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Resilience.BreakerTrips != 0 {
		t.Fatalf("breaker tripped on one hard task: %+v", rep.Resilience)
	}
	for _, o := range rep.Outcomes {
		want := StatusMerged
		if o.Task.ID == "a" {
			want = StatusFailed
		}
		if o.Status != want {
			t.Fatalf("%s: %s (%s), want %s", o.Task.ID, o.Status, firstLine(o.Error), want)
		}
	}
	if rep.Resilience.CallRetries != 0 {
		t.Fatalf("a clean non-zero exit is an answer, not a blip; it should not be re-called: %+v", rep.Resilience)
	}
}

// A CLI worker that fails on every task (say, it is not logged in) is still
// taken out of the run, after failing on two different tasks.
func TestAgentFailingEveryTaskStillTripsBreaker(t *testing.T) {
	log := filepath.Join(t.TempDir(), "calls")
	w := &agent.CLI{ID: "w", Command: []string{"sh", "-c", `echo x >> "` + log + `"; echo "not logged in" >&2; exit 1`}}
	f := setup(t, &config.Config{Parallel: 1, MaxRounds: 1, MaxAttempts: 3}, static("p", abc), w, nil, static("v", pass))
	rep, _ := f.p.Run(context.Background(), "goal")
	if rep.Resilience.BreakerTrips != 1 {
		t.Fatalf("a worker failing everywhere should trip the breaker: %+v", rep.Resilience)
	}
	b, _ := os.ReadFile(log)
	if calls := strings.Count(string(b), "x"); calls != 4 {
		t.Fatalf("want 3 calls on the first task and 1 on the second, then the breaker; got %d", calls)
	}
}

func TestPlanOverTaskCapIsRejected(t *testing.T) {
	var tasks []string
	for i := 0; i < 5; i++ {
		tasks = append(tasks, fmt.Sprintf(`{"id":"t%d","title":"t","instructions":"x","acceptance":"y"}`, i))
	}
	big := `{"summary":"s","tasks":[` + strings.Join(tasks, ",") + `]}`
	f := setup(t, &config.Config{MaxTasks: 3}, static("p", big), writer().agent("w"), nil, static("v", pass))
	_, err := f.p.PlanOnly(context.Background(), "goal")
	if err == nil || !strings.Contains(err.Error(), "at most 3") {
		t.Fatalf("want a task-cap error, got %v", err)
	}
}

func TestFixTasksAreCapped(t *testing.T) {
	var issues []Issue
	for i := 0; i < 25; i++ {
		issues = append(issues, Issue{Title: fmt.Sprintf("issue %d", i), Instructions: "fix"})
	}
	got := fixTasks(2, Verdict{Issues: issues}, true, nil, nil, 10)
	if len(got) != 10 || !strings.Contains(got[9].Instructions, "issue 24") {
		t.Fatalf("want 10 fix tasks with the overflow folded into the last, got %d", len(got))
	}
}

// A rate-limited worker is busy, not dead: 429s never trip the breaker,
// while the same number of 503s does. Found by the multi-agent simulation
// (examples/sim, flaky-provider), where a provider that throttled a few
// times in a row failed the whole build.
func TestRateLimitsDoNotTripBreaker(t *testing.T) {
	for _, tc := range []struct {
		status int
		trips  int
	}{{429, 0}, {503, 1}} {
		w := &counting{inner: writer().agent("w"), fail: 3, err: &agent.HTTPError{Status: tc.status}}
		f := setup(t, &config.Config{Parallel: 1, MaxRounds: 1, MaxAttempts: 2,
			Resilience: config.Resilience{BackoffSeconds: 0.001, MaxBackoffSeconds: 0.001}},
			static("p", twoTasks), w, nil, static("v", pass))
		f.p.Sleep = func(context.Context, time.Duration) error { return nil }
		rep, _ := f.p.Run(context.Background(), "goal")
		if rep.Resilience.BreakerTrips != tc.trips {
			t.Errorf("%d x3: %d breaker trips, want %d (%+v)", tc.status, rep.Resilience.BreakerTrips, tc.trips, rep.Resilience)
		}
		if tc.status == 429 && !rep.Passed {
			t.Errorf("a throttled worker should finish the run once the limit lifts")
		}
	}
}
