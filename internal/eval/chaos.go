package eval

// Chaos experiments: the full pipeline with one agent deliberately broken,
// graded on the same hidden tests as everything else. They answer "what
// happens when an agent fails?" with numbers instead of assumptions:
// how much the resolve rate drops, whether fallbacks recover it, and, most
// important, whether relay ever reports success it did not earn.

import (
	"context"
	"fmt"
	"sync"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

// Fault modes for a broken agent.
const (
	FaultDown  = "down"  // every call errors, like a dead endpoint
	FaultFlaky = "flaky" // every other call errors, like an overloaded one
	FaultBlip  = "blip"  // only the first call errors, like a transient 503
	FaultNoop  = "noop"  // every call "succeeds" but does nothing: a silent failure
)

// ErrInjected is returned by a Faulty agent when it fails on purpose.
var ErrInjected = fmt.Errorf("injected fault: %w", agent.ErrUnavailable)

// Faulty wraps an agent and breaks it according to Mode. It keeps the inner
// agent's name, so configured fallbacks for that agent still apply.
type Faulty struct {
	Inner agent.Agent
	Mode  string

	mu    sync.Mutex
	calls int
}

func (f *Faulty) Name() string { return f.Inner.Name() }

func (f *Faulty) Run(ctx context.Context, r agent.Request) (agent.Result, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.mu.Unlock()
	switch f.Mode {
	case FaultDown:
		return agent.Result{}, ErrInjected
	case FaultFlaky:
		if n%2 == 1 {
			return agent.Result{}, ErrInjected
		}
	case FaultBlip:
		if n == 1 {
			return agent.Result{}, ErrInjected
		}
	case FaultNoop:
		return agent.Result{Output: "done"}, nil
	}
	return f.Inner.Run(ctx, r)
}

// Scenario breaks one role in one way.
type Scenario struct {
	Name string // becomes the solver suffix, e.g. "worker-down"
	Role string // planner, worker, verifier, escalation
	Mode string
}

// DefaultScenarios covers each role going down plus the subtler failures.
var DefaultScenarios = []Scenario{
	{"planner-blip", "planner", FaultBlip},
	{"worker-flaky", "worker", FaultFlaky},
	{"worker-down", "worker", FaultDown},
	{"worker-noop", "worker", FaultNoop},
	{"verifier-down", "verifier", FaultDown},
}

// Chaos returns one pipeline solver per scenario, named <name>-chaos-<scenario>.
// Each attempt gets freshly wrapped agents, so fault counters never leak
// between attempts.
func Chaos(name string, cfg *config.Config, roles RolesFactory, scenarios []Scenario) []Solver {
	var out []Solver
	for _, sc := range scenarios {
		sc := sc
		out = append(out, &RelaySolver{ID: name + "-chaos-" + sc.Name, Cfg: cfg, Roles: func(ctx context.Context) (config.RoleAgents, error) {
			r, err := roles(ctx)
			if err != nil {
				return r, err
			}
			wrap := func(a agent.Agent) agent.Agent {
				if a == nil {
					return nil
				}
				return &Faulty{Inner: a, Mode: sc.Mode}
			}
			switch sc.Role {
			case "planner":
				r.Planner = wrap(r.Planner)
			case "worker":
				// Break the primary worker wherever it appears: as the worker and in the pool.
				name := r.Worker.Name()
				r.Worker = wrap(r.Worker)
				pool := make([]agent.Agent, len(r.Pool))
				for i, a := range r.Pool {
					if a.Name() == name {
						a = r.Worker
					}
					pool[i] = a
				}
				r.Pool = pool
			case "verifier":
				r.Verifier = wrap(r.Verifier)
			case "escalation":
				r.Escalation = wrap(r.Escalation)
			}
			return r, nil
		}})
	}
	return out
}
