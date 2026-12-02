// The pipeline type, its report, and the round loop.

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/gates"
	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/telemetry"
	"github.com/chasehammett/relay/internal/workspace"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Status of a task at the end of a run.
const (
	StatusMerged  = "merged"
	StatusFailed  = "failed"
	StatusSkipped = "skipped" // a dependency failed
	// StatusInterrupted marks a task cut off by cancellation (Ctrl-C). It is
	// not a failure: Resume runs it again.
	StatusInterrupted = "interrupted"
)

type Outcome struct {
	Task     Task   `json:"task"`
	Round    int    `json:"round"`
	Status   string `json:"status"`
	Agent    string `json:"agent,omitempty"`
	Attempts int    `json:"attempts"`
	Branch   string `json:"branch,omitempty"`
	Error    string `json:"error,omitempty"`
	// Escalated is true when the attempt that landed came from the escalation agent.
	Escalated bool `json:"escalated,omitempty"`
	// Redone is true when a merge conflict forced the task to restart on a newer tip.
	Redone bool `json:"redone,omitempty"`
	// Route says how the worker was chosen: "pool" or "difficulty:<level>".
	Route string `json:"route,omitempty"`

	budgetHit bool
}

type Report struct {
	RunID       string    `json:"run_id"`
	Goal        string    `json:"goal"`
	Base        string    `json:"base"`
	Integration string    `json:"integration_branch"`
	Plan        Plan      `json:"plan"`
	Outcomes    []Outcome `json:"outcomes"`
	Rounds      int       `json:"rounds"`
	// RoundTasks are the tasks of the current round, kept so an interrupted
	// run can be resumed exactly where it stopped.
	RoundTasks  []Task          `json:"round_tasks,omitempty"`
	GatesPassed bool            `json:"gates_passed"`
	Verdict     Verdict         `json:"verdict"`
	Passed      bool            `json:"passed"`
	Resilience  ResilienceStats `json:"resilience"`
	CostUSD     float64         `json:"metered_cost_usd"`
}

// ErrBudget stops the run once metered spend reaches the configured budget.
var ErrBudget = errors.New("budget exhausted")

type Pipeline struct {
	Cfg        *config.Config
	Planner    agent.Agent
	Worker     agent.Agent
	Escalation agent.Agent // may be nil
	Verifier   agent.Agent
	Repo       *workspace.Repo
	Ledger     *ledger.Ledger
	Log        io.Writer

	// Fallbacks maps an agent's name to the agent that replaces it when it
	// keeps failing. Sleep is the backoff wait; tests replace it.
	Fallbacks map[string]agent.Agent
	// Pool is the set of workers tasks are spread across (default: Worker).
	// Routes sends tasks of a given difficulty to a specific worker.
	Pool   []agent.Agent
	Routes map[string]agent.Agent
	// OnCheckpoint, if set, is called with the report whenever it changes
	// meaningfully: after planning, after each wave, and at the end.
	OnCheckpoint func(*Report)
	Sleep        func(context.Context, time.Duration) error

	goal       string
	nextSlot   int // round-robin position in the worker pool
	logMu      sync.Mutex
	resilience resilienceState
}

func (p *Pipeline) logf(format string, args ...any) {
	if p.Log == nil {
		return
	}
	p.logMu.Lock()
	defer p.logMu.Unlock()
	fmt.Fprintf(p.Log, format+"\n", args...)
}

// callOnce runs one agent call, records it in the ledger and a trace span,
// and enforces the budget. Resilience (retries, fallbacks, breaker) wraps it
// in resilience.go.
func (p *Pipeline) callOnce(ctx context.Context, a agent.Agent, c callInfo) (agent.Result, error) {
	if b := p.Cfg.BudgetUSD; b > 0 && p.Ledger.Total() >= b {
		return agent.Result{}, fmt.Errorf("%w ($%.2f of $%.2f)", ErrBudget, p.Ledger.Total(), b)
	}
	ctx, span := startAgentSpan(ctx, a, c)
	res, err := a.Run(ctx, agent.Request{Role: c.role, Prompt: c.prompt, Dir: c.dir})
	endAgentSpan(span, res, err)
	res.Agent = a.Name()
	e := ledger.Entry{Role: c.role, Agent: a.Name(), Task: c.task, Attempt: c.attempt,
		DurationMS: res.Duration.Milliseconds(), InTokens: res.InputTokens,
		OutTokens: res.OutputTokens, CostUSD: res.CostUSD, OK: err == nil}
	if err != nil {
		e.Note = firstLine(err.Error())
	}
	p.Ledger.Add(e)
	return res, err
}

// Run executes the whole pipeline: plan, then rounds of tasks and
// verification. The report is checkpointed as it goes (see OnCheckpoint), so
// an interrupted run can be continued with Resume.
func (p *Pipeline) Run(ctx context.Context, goal string) (*Report, error) {
	p.goal = goal
	rep := &Report{RunID: p.Repo.RunID, Goal: goal, Base: p.Repo.Base, Integration: p.Repo.Integration}
	ctx, end := p.startWorkflow(ctx, rep)
	defer end()

	p.logf("planning with %s...", p.Planner.Name())
	plan, err := p.PlanOnly(ctx, goal)
	if err != nil {
		return rep, err
	}
	rep.Plan = plan
	p.logf("plan: %s (%d tasks)", plan.Summary, len(plan.Tasks))
	for _, t := range plan.Tasks {
		p.logf("  %s  %s  deps=%v", t.ID, t.Title, t.DependsOn)
	}
	rep.Rounds, rep.RoundTasks = 1, plan.Tasks
	p.checkpoint(rep)
	return rep, p.rounds(ctx, rep)
}

// startWorkflow opens the root trace span; the returned func closes it with
// the run's totals.
func (p *Pipeline) startWorkflow(ctx context.Context, rep *Report) (context.Context, func()) {
	ctx, span := telemetry.Tracer().Start(ctx, telemetry.OpInvokeWorkflow+" relay", trace.WithAttributes(
		telemetry.OperationName.String(telemetry.OpInvokeWorkflow),
		telemetry.AgentName.String("relay"),
		telemetry.RunID.String(p.Repo.RunID)))
	return ctx, func() {
		rep.Resilience = p.resilience.snapshot()
		rep.CostUSD = p.Ledger.Total()
		p.checkpoint(rep)
		span.SetAttributes(telemetry.Passed.Bool(rep.Passed), telemetry.CostUSD.Float64(rep.CostUSD),
			attribute.Int("relay.call_retries", rep.Resilience.CallRetries),
			attribute.Int("relay.fallbacks", rep.Resilience.Fallbacks),
			attribute.Int("relay.breaker_trips", rep.Resilience.BreakerTrips),
			attribute.Int("relay.rounds", rep.Rounds))
		span.End()
	}
}

// rounds runs rep.RoundTasks for round rep.Rounds, verifies, and repeats with
// fix tasks until the run passes or the round limit is reached. Tasks that
// already have an outcome in the current round (from before an interruption)
// are not run again.
func (p *Pipeline) rounds(ctx context.Context, rep *Report) error {
	for {
		round := rep.Rounds
		tasks, skipped := pendingTasks(rep)
		rep.Outcomes = append(rep.Outcomes, skipped...)
		p.logf("round %d: %d task(s)", round, len(tasks))
		_, err := p.execute(ctx, round, tasks, func(wave []Outcome) {
			rep.Outcomes = append(rep.Outcomes, wave...)
			p.checkpoint(rep)
		})
		if err != nil {
			return err
		}
		passed, next, err := p.verifyRound(ctx, rep)
		if err != nil {
			return err
		}
		if passed {
			rep.Passed = true
			return nil
		}
		if round >= p.Cfg.MaxRounds {
			return nil
		}
		rep.Rounds, rep.RoundTasks = round+1, next
		p.checkpoint(rep)
	}
}

// verifyRound gates and verifies the merged result. It reports whether the
// run passed and, if not, the next round's tasks.
func (p *Pipeline) verifyRound(ctx context.Context, rep *Report) (bool, []Task, error) {
	round := rep.Rounds
	p.logf("round %d: running gates on merged result", round)
	vctx, vspan := telemetry.Tracer().Start(ctx, "relay.verify", trace.WithAttributes(telemetry.Round.Int(round)))
	defer vspan.End()
	gres, ok := gates.Run(vctx, p.Repo.IntegDir, p.Cfg.Gates)
	rep.GatesPassed = ok
	diff, err := p.Repo.Diff(ctx)
	if err != nil {
		return false, nil, err
	}
	p.logf("round %d: verifying with %s", round, p.Verifier.Name())
	verdict, err := p.verify(vctx, round, rep.Goal, rep.Plan, rep.Outcomes, gates.Report(gres), diff)
	vspan.SetAttributes(attribute.Bool("relay.verifier.pass", verdict.Pass), telemetry.GatePass.Bool(ok))
	if err != nil {
		return false, nil, err
	}
	rep.Verdict = verdict
	unlanded := notLanded(outcomesInRound(rep.Outcomes, round))
	p.logf("round %d: verifier pass=%v gates=%v unlanded tasks=%d: %s", round, verdict.Pass, ok, len(unlanded), verdict.Summary)
	// The verifier and the gates only see what merged. A planned task that
	// never landed means the plan was not carried out, whatever they say.
	// A run that changed nothing cannot have achieved a code goal.
	changed := strings.TrimSpace(diff) != ""
	if verdict.Pass && ok && len(unlanded) == 0 && changed {
		return true, nil, nil
	}
	return false, fixTasks(round+1, verdict, ok, gres, unlanded), nil
}

func outcomesInRound(all []Outcome, round int) []Outcome {
	var out []Outcome
	for _, o := range all {
		if o.Round == round {
			out = append(out, o)
		}
	}
	return out
}

// checkpoint hands the report to OnCheckpoint, if set.
func (p *Pipeline) checkpoint(rep *Report) {
	if p.OnCheckpoint != nil {
		p.OnCheckpoint(rep)
	}
}
