// The relay pipeline as a solver, its orchestration telemetry, and ablations.

package bench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/pipeline"
	"github.com/chasehammett/relay/internal/workspace"
)

// Orchestration is what relay did inside one attempt, read from its own
// report. Set against the hidden-test result, it shows which parts of the
// orchestration earned their cost and whether relay's own verdict is honest.
type Orchestration struct {
	Rounds      int  `json:"rounds"`
	Planned     int  `json:"planned_tasks"`
	FixTasks    int  `json:"fix_tasks"` // created by the verifier after round 1
	Landed      int  `json:"landed"`
	FirstTry    int  `json:"landed_first_try"`
	AfterRetry  int  `json:"landed_after_retry"` // worker, attempt > 1
	Escalated   int  `json:"landed_via_escalation"`
	Failed      int  `json:"failed"`
	Skipped     int  `json:"skipped"`
	Redone      int  `json:"conflict_redos"`
	GatesPass   bool `json:"gates_pass"`
	VerdictPass bool `json:"verifier_pass"`
	SelfPass    bool `json:"self_pass"` // relay's own final verdict: gates and verifier both passed

	CallRetries  int `json:"call_retries"`
	Fallbacks    int `json:"fallbacks"`
	BreakerTrips int `json:"breaker_trips"`
}

func orchestrationFrom(rep *pipeline.Report) *Orchestration {
	o := &Orchestration{Rounds: rep.Rounds, Planned: len(rep.Plan.Tasks), GatesPass: rep.GatesPassed,
		VerdictPass: rep.Verdict.Pass, SelfPass: rep.Passed, CallRetries: rep.Resilience.CallRetries,
		Fallbacks: rep.Resilience.Fallbacks, BreakerTrips: rep.Resilience.BreakerTrips}
	for _, t := range rep.Outcomes {
		if t.Round > 1 {
			o.FixTasks++
		}
		if t.Redone {
			o.Redone++
		}
		switch t.Status {
		case pipeline.StatusMerged:
			o.Landed++
			switch {
			case t.Escalated:
				o.Escalated++
			case t.Attempts > 1:
				o.AfterRetry++
			default:
				o.FirstTry++
			}
		case pipeline.StatusSkipped:
			o.Skipped++
		default:
			o.Failed++
		}
	}
	return o
}

// RolesFactory builds the agents for one attempt.
type RolesFactory func(ctx context.Context) (config.RoleAgents, error)

// ConfigRoles builds roles from a relay.json.
func ConfigRoles(cfg *config.Config) RolesFactory {
	return func(ctx context.Context) (config.RoleAgents, error) { return config.BuildRoles(ctx, cfg) }
}

// Pipeline is relay itself: planner, workers with gates and retries, verifier.
type Pipeline struct {
	ID    string
	Cfg   *config.Config
	Roles RolesFactory
}

func (s *Pipeline) Name() string { return s.ID }

func (s *Pipeline) Solve(ctx context.Context, in *Instance, dir string, seed int) Attempt {
	start := time.Now()
	roles, err := s.Roles(ctx)
	if err != nil {
		return Attempt{Err: err}
	}
	repo, err := workspace.Open(ctx, dir, fmt.Sprintf("eval-%d", seed))
	if err != nil {
		return Attempt{Err: err}
	}
	defer repo.Close(context.Background())
	if err := os.MkdirAll(repo.RunDir(), 0o755); err != nil {
		return Attempt{Err: err}
	}
	led, err := ledger.Open(filepath.Join(repo.RunDir(), "ledger.jsonl"))
	if err != nil {
		return Attempt{Err: err}
	}
	defer led.Close()
	p := &pipeline.Pipeline{Cfg: s.Cfg, Planner: roles.Planner, Worker: roles.Worker,
		Escalation: roles.Escalation, Verifier: roles.Verifier, Fallbacks: roles.Fallbacks, Repo: repo, Ledger: led}
	rep, runErr := p.Run(ctx, in.ProblemStatement)
	a := Attempt{CostUSD: led.Total(), Duration: time.Since(start), Err: runErr}
	if rep != nil {
		a.Orch = orchestrationFrom(rep)
	}
	// Whatever landed on the integration branch is the answer, passed or not:
	// the hidden tests, not relay's own verdict, decide.
	a.Patch, err = git(ctx, dir, "diff", "--binary", in.BaseCommit, repo.Integration)
	if err != nil && a.Err == nil {
		a.Err = err
	}
	return a
}

// Ablations returns the full pipeline, one variant per orchestration feature
// switched off, and single-agent baselines for the worker and the strongest
// configured agent. Run them on the same tasks and the paired comparisons
// show what each piece of the orchestration contributes.
func Ablations(ctx context.Context, name string, cfg *config.Config, roles RolesFactory) ([]Solver, error) {
	variant := func(suffix string, mod func(c *config.Config)) Solver {
		c := *cfg
		mod(&c)
		return &Pipeline{ID: name + suffix, Cfg: &c, Roles: roles}
	}
	out := []Solver{
		variant("", func(*config.Config) {}),
		variant("-no-retry", func(c *config.Config) { c.MaxAttempts = 1 }),
		variant("-no-verify-loop", func(c *config.Config) { c.MaxRounds = 1 }),
		variant("-bare", func(c *config.Config) { c.MaxAttempts, c.EscalationAttempts, c.MaxRounds = 1, 0, 1 }),
	}
	r, err := roles(ctx)
	if err != nil {
		return nil, err
	}
	if r.Escalation != nil && cfg.EscalationAttempts > 0 {
		out = append(out, variant("-no-escalation", func(c *config.Config) { c.EscalationAttempts = 0 }))
	}
	out = append(out, &Solo{ID: "solo-" + r.Worker.Name(), Agent: r.Worker})
	strong := r.Escalation
	if strong == nil {
		strong = r.Planner
	}
	if strong.Name() != r.Worker.Name() {
		out = append(out, &Solo{ID: "solo-" + strong.Name(), Agent: strong})
	}
	return out, nil
}
