package pipeline

// Resilience: every agent call goes through call(), which retries failures
// with exponential backoff and jitter, moves to the agent's configured
// fallback when retries run out, and trips a per-agent circuit breaker after
// repeated consecutive failures so a dead endpoint stops costing time.
//
// What resilience never does is turn a failure into a pass: a task whose
// agents all fail is reported failed, and a run with an unlanded task is not
// reported as passed (see Run).

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/chasehammett/relay/internal/agent"
)

// ErrBreakerOpen marks a call refused because the agent was taken out of the run.
var ErrBreakerOpen = errors.New("circuit breaker open")

// ResilienceStats is what the resilience layer did during a run.
type ResilienceStats struct {
	CallRetries   int      `json:"call_retries"`
	Fallbacks     int      `json:"fallbacks"`
	BreakerTrips  int      `json:"breaker_trips"`
	AgentsTripped []string `json:"agents_tripped,omitempty"`
}

type resilienceState struct {
	mu          sync.Mutex
	consecutive map[string]int             // agent -> consecutive counted failures
	streakTasks map[string]map[string]bool // agent -> tasks in the current streak
	open        map[string]bool
	stats       ResilienceStats
}

func (s *resilienceState) isOpen(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open[name]
}

func (s *resilienceState) success(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.consecutive, name)
	delete(s.streakTasks, name)
}

// failure records a failed call and reports whether it tripped the breaker.
//
// The breaker exists to stop calling a dead endpoint, not to punish an agent
// for a hard task. So a transport failure (timeout, 5xx, throttling,
// connection error, crash) always counts, but a plain failure, such as a CLI
// agent exiting 1, trips the breaker only when the streak spans at least two
// different tasks: an agent that is really broken fails on everything, while
// one task it cannot do should not take it out of the rest of the run.
//
// A rate limit (429) does not count: the endpoint answered, it only asked
// for less traffic, and the retry already waits as long as it said. Taking
// it out would turn a busy provider into a failed run. Found by the
// multi-agent simulation (examples/sim, flaky-provider).
func (s *resilienceState) failure(name, task string, err error, threshold int) bool {
	var he *agent.HTTPError
	if errors.As(err, &he) && he.Status == http.StatusTooManyRequests {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.consecutive == nil {
		s.consecutive, s.open, s.streakTasks = map[string]int{}, map[string]bool{}, map[string]map[string]bool{}
	}
	s.consecutive[name]++
	if s.streakTasks[name] == nil {
		s.streakTasks[name] = map[string]bool{}
	}
	s.streakTasks[name][task] = true
	broken := agent.Transport(err) || len(s.streakTasks[name]) >= 2
	if s.consecutive[name] >= threshold && broken && !s.open[name] {
		s.open[name] = true
		s.stats.BreakerTrips++
		s.stats.AgentsTripped = append(s.stats.AgentsTripped, name)
		return true
	}
	return false
}

func (s *resilienceState) count(f func(*ResilienceStats)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.stats)
}

func (s *resilienceState) snapshot() ResilienceStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.stats
	out.AgentsTripped = append([]string(nil), s.stats.AgentsTripped...)
	sort.Strings(out.AgentsTripped)
	return out
}

// callInfo describes one logical agent call.
type callInfo struct {
	role, task  string
	attempt     int
	prompt, dir string
	try         int    // 0 for the first try, then 1, 2, ... for retries
	fallbackFor string // set when this agent is standing in for another
	// check runs the gates in dir; relay's harness uses it to fix a broken
	// attempt inside the call. nil for planner and verifier calls.
	check func(ctx context.Context) (string, bool)
}

// call runs a logical agent call with retries, fallbacks and the breaker.
// The returned Result's Agent field says which agent actually answered.
func (p *Pipeline) call(ctx context.Context, a agent.Agent, role, task string, attempt int, prompt, dir string) (agent.Result, error) {
	return p.callChecked(ctx, a, role, task, attempt, prompt, dir, nil)
}

// callChecked is call with the gates available to the agent's own loop.
func (p *Pipeline) callChecked(ctx context.Context, a agent.Agent, role, task string, attempt int, prompt, dir string, check func(context.Context) (string, bool)) (agent.Result, error) {
	retries := p.Cfg.Resilience.Retries()
	threshold := p.Cfg.Resilience.Threshold()
	var lastErr error
	for i, ag := range p.chain(a) {
		if p.resilience.isOpen(ag.Name()) {
			lastErr = fmt.Errorf("agent %s: %w after repeated failures", ag.Name(), ErrBreakerOpen)
			continue
		}
		c := callInfo{role: role, task: task, attempt: attempt, prompt: prompt, dir: dir, check: check}
		if i > 0 {
			c.fallbackFor = a.Name()
			p.resilience.count(func(s *ResilienceStats) { s.Fallbacks++ })
			p.logf("  [%s] %s unavailable, falling back to %s", label(role, task), a.Name(), ag.Name())
		}
		for try := 0; try <= retries; try++ {
			if try > 0 {
				p.resilience.count(func(s *ResilienceStats) { s.CallRetries++ })
				if err := p.wait(ctx, p.retryDelay(try, lastErr)); err != nil {
					return agent.Result{}, err
				}
			}
			c.try = try
			res, err := p.callOnce(ctx, ag, c)
			if err == nil {
				p.resilience.success(ag.Name())
				return res, nil
			}
			if errors.Is(err, ErrBudget) || ctx.Err() != nil {
				return res, err
			}
			lastErr = err
			if p.resilience.failure(ag.Name(), task, err, threshold) {
				p.logf("  [%s] %s failed %d times in a row; taking it out of this run", label(role, task), ag.Name(), threshold)
				break
			}
			if !agent.Retryable(err) {
				// A 401, a 400 or a validation error fails the same way
				// every time: go straight to the fallback, if any.
				p.logf("  [%s] %s: not retryable: %s", label(role, task), ag.Name(), firstLine(err.Error()))
				break
			}
		}
	}
	return agent.Result{}, lastErr
}

// chain is the agent followed by its fallbacks, in order.
func (p *Pipeline) chain(a agent.Agent) []agent.Agent {
	out := []agent.Agent{a}
	seen := map[string]bool{a.Name(): true}
	for cur := a; ; {
		next, ok := p.Fallbacks[cur.Name()]
		if !ok || next == nil || seen[next.Name()] {
			return out
		}
		out = append(out, next)
		seen[next.Name()] = true
		cur = next
	}
}

// backoff doubles from the configured base, with up to 50% jitter so parallel
// workers retrying the same endpoint do not all hit it at once. No single
// delay exceeds max_backoff_seconds (default 60).
func (p *Pipeline) backoff(try int) time.Duration {
	base := time.Duration(p.Cfg.Resilience.Backoff() * float64(time.Second))
	ceiling := time.Duration(p.Cfg.Resilience.MaxBackoff() * float64(time.Second))
	d := base
	for i := 1; i < try && d < ceiling; i++ { // doubling without overflow
		d *= 2
	}
	d += time.Duration(rand.Int64N(int64(d)/2 + 1))
	return min(d, ceiling)
}

// retryDelay is the backoff, or longer if the server asked for it with
// Retry-After, never more than max_backoff_seconds.
func (p *Pipeline) retryDelay(try int, lastErr error) time.Duration {
	d := p.backoff(try)
	ceiling := time.Duration(p.Cfg.Resilience.MaxBackoff() * float64(time.Second))
	if ra := agent.RetryAfter(lastErr); ra > d {
		d = min(ra, ceiling)
	}
	return d
}

func (p *Pipeline) wait(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func label(role, task string) string {
	if task != "" {
		return task
	}
	return role
}
