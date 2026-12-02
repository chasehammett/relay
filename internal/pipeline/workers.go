// Worker stage: run tasks wave by wave, each in its own worktree, through
// the retry and escalation ladder, then merge into the integration branch.

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/gates"
	"github.com/chasehammett/relay/internal/telemetry"
	"github.com/chasehammett/relay/internal/workspace"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// execute runs tasks wave by wave. Within a wave, up to Cfg.Parallel workers run at once.
func (p *Pipeline) execute(ctx context.Context, round int, tasks []Task, onWave func([]Outcome)) ([]Outcome, error) {
	waves, err := Waves(tasks)
	if err != nil {
		return nil, err
	}
	status := map[string]string{}
	var all []Outcome
	for wi, wave := range waves {
		p.logf("  wave %d: %d task(s)", wi+1, len(wave))
		outs := make([]Outcome, len(wave))
		sem := make(chan struct{}, p.Cfg.Parallel)
		var wg sync.WaitGroup
		for i, t := range wave {
			if blocked := failedDep(t, status); blocked != "" {
				outs[i] = Outcome{Task: t, Round: round, Status: StatusSkipped, Error: "dependency " + blocked + " did not land"}
				p.logf("  [%s] skipped: dependency %s did not land", t.ID, blocked)
				continue
			}
			wg.Add(1)
			go func(i int, t Task, slot int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				outs[i] = p.runTask(ctx, round, t, slot)
			}(i, t, p.nextSlot)
			p.nextSlot++ // assigned in plan order, so runs are reproducible
		}
		wg.Wait()
		if onWave != nil {
			onWave(outs)
		}
		var budgetErr error
		for _, o := range outs {
			status[o.Task.ID] = o.Status
			all = append(all, o)
			if o.budgetHit {
				budgetErr = fmt.Errorf("%w during task %s", ErrBudget, o.Task.ID)
			}
		}
		if budgetErr != nil {
			return all, budgetErr
		}
		if err := ctx.Err(); err != nil {
			return all, err
		}
	}
	return all, nil
}

func failedDep(t Task, status map[string]string) string {
	for _, d := range t.DependsOn {
		if s, ok := status[d]; ok && s != StatusMerged {
			return d
		}
	}
	return ""
}

// runTask: worker attempts, then escalation attempts, each checked by the gates
// in an isolated worktree. A passing attempt is committed and merged. A merge
// conflict redoes the task once on the new integration tip.
func (p *Pipeline) runTask(ctx context.Context, round int, t Task, slot int) (o Outcome) {
	ctx, span := telemetry.Tracer().Start(ctx, "relay.task "+t.ID, trace.WithAttributes(
		telemetry.TaskID.String(t.ID), telemetry.Round.Int(round)))
	defer func() {
		if ctx.Err() != nil && o.Status != StatusMerged {
			o.Status = StatusInterrupted
		}
		span.SetAttributes(telemetry.Status.String(o.Status), telemetry.Attempt.Int(o.Attempts),
			telemetry.Escalated.Bool(o.Escalated), attribute.Bool("relay.redone", o.Redone))
		if o.Status == StatusFailed {
			span.SetStatus(codes.Error, firstLine(o.Error))
		}
		span.End()
	}()
	o = Outcome{Task: t, Round: round, Status: StatusFailed}
	schedule, route := p.workerSchedule(t, slot)
	o.Route = route
	span.SetAttributes(attribute.String("relay.route", route), attribute.String("relay.difficulty", t.Difficulty))
	if p.Escalation != nil {
		for i := 0; i < p.Cfg.EscalationAttempts; i++ {
			schedule = append(schedule, p.Escalation)
		}
	}

	for redo := 0; redo < 2; redo++ {
		name := t.ID
		if redo > 0 {
			name = fmt.Sprintf("%s-redo%d", t.ID, redo)
		}
		dir, branch, err := p.Repo.NewTask(ctx, name)
		if err != nil {
			o.Error = err.Error()
			return o
		}
		o.Branch = branch
		o.Redone = redo > 0
		result, conflict := p.attempts(ctx, &o, t, dir, branch, schedule)
		p.Repo.RemoveWorktree(ctx, dir)
		if !conflict {
			return result
		}
		p.logf("  [%s] merge conflict, redoing on the new integration tip", t.ID)
	}
	o.Status = StatusFailed
	return o
}

func (p *Pipeline) attempts(ctx context.Context, o *Outcome, t Task, dir, branch string, schedule []agent.Agent) (Outcome, bool) {
	feedback := ""
	for i, a := range schedule {
		if ctx.Err() != nil {
			o.Error = ctx.Err().Error()
			return *o, false
		}
		role := "worker"
		if i >= p.Cfg.MaxAttempts {
			role = "escalation"
		}
		result, fb := p.attempt(ctx, o, t, dir, branch, a, role, feedback, i+1)
		switch result {
		case attemptLanded:
			o.Status, o.Error, o.Escalated = StatusMerged, "", role == "escalation"
			p.logf("  [%s] merged", t.ID)
			return *o, false
		case attemptConflict:
			return *o, true
		case attemptStop:
			return *o, false
		}
		feedback = fb // attemptRetry: the next attempt sees why this one failed
	}
	o.Status = StatusFailed
	if feedback != "" {
		o.Error = "all attempts failed; last failure:\n" + agent.Tail(feedback, 2000)
	}
	p.logf("  [%s] failed after %d attempt(s)", t.ID, o.Attempts)
	return *o, false
}

// attemptResult is what one attempt at a task came to.
type attemptResult int

const (
	attemptRetry    attemptResult = iota // failed; try again with the returned feedback
	attemptLanded                        // gates passed, committed and merged
	attemptConflict                      // passed but conflicted on merge; redo on the new tip
	attemptStop                          // budget spent or an infrastructure error; stop this task
)

// attempt runs one agent on the task: call it, check the gates, commit, merge.
func (p *Pipeline) attempt(ctx context.Context, o *Outcome, t Task, dir, branch string, a agent.Agent, role, feedback string, n int) (attemptResult, string) {
	o.Attempts++
	o.Agent = a.Name()
	p.logf("  [%s] attempt %d with %s (%s)", t.ID, o.Attempts, a.Name(), role)
	res, err := p.call(ctx, a, role, t.ID, o.Attempts, workerPrompt(p.goal, t, feedback, n), dir)
	if err != nil {
		if errors.Is(err, ErrBudget) {
			o.Error, o.budgetHit = err.Error(), true
			return attemptStop, ""
		}
		p.logf("  [%s] agent error: %s", t.ID, firstLine(err.Error()))
		return attemptRetry, "The agent itself errored: " + agent.Tail(err.Error(), 3000)
	}
	if res.Agent != "" {
		o.Agent = res.Agent // a fallback may have answered
	}
	changed, err := workspace.Changed(ctx, dir)
	if err != nil {
		o.Error = err.Error()
		return attemptStop, ""
	}
	if gres, ok := gates.RunScoped(ctx, dir, p.Cfg.Gates, changed); !ok {
		p.logf("  [%s] gates failed (%s)", t.ID, gres[len(gres)-1].Name)
		return attemptRetry, gates.Report(gres)
	}
	msg := fmt.Sprintf("%s\n\nAgent: %s completed relay task %s (run %s, attempt %d)", t.Title, o.Agent, t.ID, p.Repo.RunID, o.Attempts)
	committed, err := workspace.Commit(ctx, dir, msg)
	if err != nil {
		o.Error = err.Error()
		return attemptStop, ""
	}
	if !committed {
		// An agent that reports success but changes nothing is a silent
		// failure, the most dangerous kind: treat it as a failed attempt.
		p.logf("  [%s] attempt changed nothing; treating as a failure", t.ID)
		return attemptRetry, "Your attempt finished without changing any files. The task requires a code change; make it."
	}
	if err := p.Repo.Merge(ctx, branch, "Merge relay task "+t.ID+": "+t.Title); err != nil {
		if errors.Is(err, workspace.ErrConflict) {
			return attemptConflict, ""
		}
		o.Error = err.Error()
		return attemptStop, ""
	}
	return attemptLanded, ""
}
