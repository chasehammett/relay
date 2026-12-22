// Worker stage: run tasks wave by wave, each in its own worktree, through
// the retry and escalation ladder, then merge into the integration branch.

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/gates"
	"github.com/chasehammett/relay/internal/redact"
	"github.com/chasehammett/relay/internal/telemetry"
	"github.com/chasehammett/relay/internal/workspace"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// execute runs tasks wave by wave. Within a wave, up to Cfg.Parallel workers
// run at once. onDone sees each outcome as soon as the task finishes, one at a
// time, so the run can checkpoint it before anything else happens.
func (p *Pipeline) execute(ctx context.Context, round int, tasks []Task, onDone func(Outcome)) ([]Outcome, error) {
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
		var doneMu sync.Mutex
		done := func(o Outcome) {
			if onDone != nil {
				doneMu.Lock()
				defer doneMu.Unlock()
				onDone(o)
			}
		}
		for i, t := range wave {
			if blocked := failedDep(t, status); blocked != "" {
				outs[i] = Outcome{Task: t, Round: round, Status: StatusSkipped, Error: "dependency " + blocked + " did not land"}
				p.logf("  [%s] skipped: dependency %s did not land", t.ID, blocked)
				p.taskTo(ctx, round, t.ID, StatusSkipped, outs[i].Error)
				done(outs[i])
				continue
			}
			wg.Add(1)
			go func(i int, t Task, slot int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				outs[i] = p.runTask(ctx, round, t, slot)
				done(outs[i])
			}(i, t, p.nextSlot)
			p.nextSlot++ // assigned in plan order, so runs are reproducible
		}
		wg.Wait()
		for _, i := range p.overwritten(ctx, outs) {
			p.taskTo(ctx, round, outs[i].Task.ID, StatusOverwritten, outs[i].Error)
			done(outs[i]) // replaces the merged outcome recorded a moment ago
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
		o.Error = redact.String(o.Error)
		p.taskTo(ctx, round, t.ID, o.Status, firstLine(o.Error))
		span.SetAttributes(telemetry.Status.String(o.Status), telemetry.Attempt.Int(o.Attempts),
			telemetry.Escalated.Bool(o.Escalated), attribute.Bool("relay.redone", o.Redone))
		if o.Status == StatusFailed {
			span.SetStatus(codes.Error, firstLine(o.Error))
		}
		span.End()
	}()
	p.taskTo(ctx, round, t.ID, TaskRunning, "")
	o = Outcome{Task: t, Round: round, Status: StatusFailed}
	schedule, route := p.workerSchedule(t, slot)
	o.Route = route
	span.SetAttributes(attribute.String("relay.route", route), attribute.String("relay.difficulty", t.Difficulty))
	if p.Escalation != nil {
		for i := 0; i < p.Cfg.EscalationAttempts; i++ {
			schedule = append(schedule, p.Escalation)
		}
	}

	feedback := ""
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
		result, conflict := p.attempts(ctx, &o, t, dir, branch, schedule, feedback)
		p.Repo.RemoveWorktree(ctx, dir)
		if conflict == nil {
			return result
		}
		p.logf("  [%s] merge conflict in %s, redoing on the new integration tip", t.ID, strings.Join(conflict.Files, ", "))
		feedback = conflictFeedback(conflict.Files)
	}
	o.Status = StatusFailed
	return o
}

// attempts runs the attempt ladder. It returns the outcome, or a conflict if
// an attempt passed its gates but could not merge.
func (p *Pipeline) attempts(ctx context.Context, o *Outcome, t Task, dir, branch string, schedule []agent.Agent, feedback string) (Outcome, *workspace.ConflictError) {
	for i, a := range schedule {
		if ctx.Err() != nil {
			o.Error = ctx.Err().Error()
			return *o, nil
		}
		role := "worker"
		if i >= p.Cfg.MaxAttempts {
			role = "escalation"
		}
		result, fb, conflict := p.attempt(ctx, o, t, dir, branch, a, role, feedback, i+1)
		switch result {
		case attemptLanded:
			o.Status, o.Error, o.Escalated = StatusMerged, "", role == "escalation"
			p.logf("  [%s] merged", t.ID)
			return *o, nil
		case attemptConflict:
			return *o, conflict
		case attemptStop:
			return *o, nil
		}
		feedback = fb // attemptRetry: the next attempt sees why this one failed
	}
	o.Status = StatusFailed
	if feedback != "" {
		o.Error = "all attempts failed; last failure:\n" + agent.Tail(feedback, 2000)
	}
	p.logf("  [%s] failed after %d attempt(s)", t.ID, o.Attempts)
	return *o, nil
}

// conflictFeedback tells a redone task what happened, so it re-applies its
// change on top of the other work instead of overwriting it.
func conflictFeedback(files []string) string {
	return "Your previous attempt passed its checks but conflicted, when merged, with work another task " +
		"merged in the meantime (in " + strings.Join(files, ", ") + "). This checkout now contains that other " +
		"work. Keep it exactly as it is, and re-apply your own change on top of it, so both changes are present."
}

// gateCheck runs the task's gates on what the agent has changed so far, for
// relay's harness to call before it returns. The gates still run again
// after the call: the check helps an agent fix its work, it decides nothing.
func (p *Pipeline) gateCheck(dir string) func(context.Context) (string, bool) {
	if len(p.Cfg.Gates) == 0 {
		return nil
	}
	return func(ctx context.Context) (string, bool) {
		changed, err := workspace.Changed(ctx, dir)
		if err != nil {
			return err.Error(), false
		}
		gres, ok := gates.RunScoped(ctx, dir, p.Cfg.Gates, changed)
		return redact.String(gates.Report(gres)), ok
	}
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
func (p *Pipeline) attempt(ctx context.Context, o *Outcome, t Task, dir, branch string, a agent.Agent, role, feedback string, n int) (attemptResult, string, *workspace.ConflictError) {
	o.Attempts++
	o.Agent = a.Name()
	p.logf("  [%s] attempt %d with %s (%s)", t.ID, o.Attempts, a.Name(), role)
	res, err := p.callChecked(ctx, a, role, t.ID, o.Attempts, workerPrompt(p.goal, t, feedback, n), dir, p.gateCheck(dir))
	if err != nil {
		if errors.Is(err, ErrBudget) {
			o.Error, o.budgetHit = err.Error(), true
			return attemptStop, "", nil
		}
		p.logf("  [%s] agent error: %s", t.ID, firstLine(err.Error()))
		return attemptRetry, redact.String("The agent itself errored: " + agent.Tail(err.Error(), 3000)), nil
	}
	if res.Agent != "" {
		o.Agent = res.Agent // a fallback may have answered
	}
	changed, err := workspace.Changed(ctx, dir)
	if err != nil {
		o.Error = err.Error()
		return attemptStop, "", nil
	}
	if gres, ok := gates.RunScoped(ctx, dir, p.Cfg.Gates, changed); !ok {
		p.logf("  [%s] gates failed (%s)", t.ID, gres[len(gres)-1].Name)
		return attemptRetry, redact.String(gates.Report(gres)), nil
	}
	msg := fmt.Sprintf("%s\n\nAgent: %s completed relay task %s (run %s, attempt %d)", t.Title, o.Agent, t.ID, p.Repo.RunID, o.Attempts)
	committed, err := workspace.Commit(ctx, dir, msg)
	if err != nil {
		o.Error = err.Error()
		return attemptStop, "", nil
	}
	if !committed {
		// An agent that reports success but changes nothing is a silent
		// failure, the most dangerous kind: treat it as a failed attempt.
		p.logf("  [%s] attempt changed nothing; treating as a failure", t.ID)
		return attemptRetry, "Your attempt finished without changing any files. The task requires a code change; make it.", nil
	}
	if err := p.Repo.Merge(ctx, branch, workspace.MergeMessage(o.Round, t.ID, t.Title)); err != nil {
		var conflict *workspace.ConflictError
		if errors.As(err, &conflict) {
			return attemptConflict, "", conflict
		}
		o.Error = err.Error()
		return attemptStop, "", nil
	}
	return attemptLanded, "", nil
}

// overwritten finds tasks in a wave whose merged change did not survive the
// wave: a later merge (usually a conflict redo) replaced the lines they added.
// Tasks in one wave are independent, so none of them should remove another's
// work. Such a task is marked overwritten, which counts as not landed, so the
// next round redoes it with an explanation. Returns the indexes it changed.
func (p *Pipeline) overwritten(ctx context.Context, outs []Outcome) []int {
	merged := 0
	for _, o := range outs {
		if o.Status == StatusMerged {
			merged++
		}
	}
	if merged < 2 || ctx.Err() != nil {
		return nil
	}
	var changed []int
	for i, o := range outs {
		if o.Status != StatusMerged || o.Branch == "" {
			continue
		}
		added, err := p.Repo.AddedLines(ctx, o.Branch)
		if err != nil {
			continue
		}
		var lost []string
		for file, lines := range added {
			now := p.Repo.IntegFile(ctx, file)
			for _, l := range lines {
				if !strings.Contains(now, l) {
					lost = append(lost, file)
					break
				}
			}
		}
		if len(lost) == 0 {
			continue
		}
		sort.Strings(lost)
		outs[i].Status = StatusOverwritten
		outs[i].Error = "this task merged, but a later merge in the same wave replaced its change in " +
			strings.Join(lost, ", ") + ". Re-apply it while keeping the other change."
		p.logf("  [%s] its change in %s was overwritten by a later merge; it will be redone", o.Task.ID, strings.Join(lost, ", "))
		changed = append(changed, i)
	}
	return changed
}
