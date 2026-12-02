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
	consecutive map[string]int // agent -> consecutive failures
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
}

// failure records a failed call and reports whether it tripped the breaker.
func (s *resilienceState) failure(name string, threshold int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.consecutive == nil {
		s.consecutive, s.open = map[string]int{}, map[string]bool{}
	}
	s.consecutive[name]++
	if s.consecutive[name] >= threshold && !s.open[name] {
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
}

// call runs a logical agent call with retries, fallbacks and the breaker.
// The returned Result's Agent field says which agent actually answered.
func (p *Pipeline) call(ctx context.Context, a agent.Agent, role, task string, attempt int, prompt, dir string) (agent.Result, error) {
	retries := p.Cfg.Resilience.Retries()
	threshold := p.Cfg.Resilience.Threshold()
	var lastErr error
	for i, ag := range p.chain(a) {
		if p.resilience.isOpen(ag.Name()) {
			lastErr = fmt.Errorf("agent %s: %w after repeated failures", ag.Name(), ErrBreakerOpen)
			continue
		}
		c := callInfo{role: role, task: task, attempt: attempt, prompt: prompt, dir: dir}
		if i > 0 {
			c.fallbackFor = a.Name()
			p.resilience.count(func(s *ResilienceStats) { s.Fallbacks++ })
			p.logf("  [%s] %s unavailable, falling back to %s", label(role, task), a.Name(), ag.Name())
		}
		for try := 0; try <= retries; try++ {
			if try > 0 {
				p.resilience.count(func(s *ResilienceStats) { s.CallRetries++ })
				if err := p.wait(ctx, p.backoff(try)); err != nil {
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
			if p.resilience.failure(ag.Name(), threshold) {
				p.logf("  [%s] %s failed %d times in a row; taking it out of this run", label(role, task), ag.Name(), threshold)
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
// workers retrying the same endpoint do not all hit it at once.
func (p *Pipeline) backoff(try int) time.Duration {
	base := time.Duration(p.Cfg.Resilience.Backoff() * float64(time.Second))
	d := base << (try - 1)
	return d + time.Duration(rand.Int64N(int64(d)/2+1))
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
