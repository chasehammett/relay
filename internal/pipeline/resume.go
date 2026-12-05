package pipeline

// Resume: continue an interrupted run from its last checkpoint.
//
// Run checkpoints the report after planning, after every wave and at the end.
// Resume reloads that report, keeps every outcome already recorded (landed
// work is already on the integration branch), and runs only the current
// round's tasks that have no outcome yet. From there it is the same loop as a
// fresh run.

import (
	"context"
	"fmt"
)

// Resume continues a run whose report was checkpointed. If the run stopped
// before a plan existed, it starts over from planning.
func (p *Pipeline) Resume(ctx context.Context, rep *Report) (*Report, error) {
	if len(rep.Plan.Tasks) == 0 {
		return p.Run(ctx, rep.Goal)
	}
	p.goal = rep.Goal
	rep.Passed = false
	rep.Outcomes = dropInterrupted(rep.Outcomes) // they run again
	if err := p.recoverLanded(ctx, rep); err != nil {
		return rep, err
	}
	ctx, end := p.startWorkflow(ctx, rep)
	defer end()
	p.logf("resuming run %s at round %d", rep.RunID, rep.Rounds)
	if rep.State == RunVerifying {
		rep.State = RunInterrupted // killed mid-verification: run the round's rest again
	}
	p.runTo(ctx, rep, RunRunning, "resumed")
	err := p.rounds(ctx, rep)
	p.finish(ctx, rep, err)
	return rep, err
}

// pendingTasks returns the current round's tasks that still need to run.
// Dependencies on tasks that already landed are dropped (that work is merged);
// a task whose dependency already failed is returned as a skipped outcome.
func pendingTasks(rep *Report) (pending []Task, skipped []Outcome) {
	status := map[string]string{}
	for _, o := range outcomesInRound(rep.Outcomes, rep.Rounds) {
		status[o.Task.ID] = o.Status
	}
	ordered := rep.RoundTasks
	if waves, err := Waves(rep.RoundTasks); err == nil {
		ordered = nil // visit in dependency order so skips cascade
		for _, w := range waves {
			ordered = append(ordered, w...)
		}
	}
	for _, t := range ordered {
		if _, done := status[t.ID]; done {
			continue
		}
		var deps []string
		blocked := ""
		for _, d := range t.DependsOn {
			switch s, ok := status[d]; {
			case !ok:
				deps = append(deps, d) // still to run in this pass
			case s != StatusMerged:
				blocked = d
			}
		}
		if blocked != "" {
			skipped = append(skipped, Outcome{Task: t, Round: rep.Rounds, Status: StatusSkipped,
				Error: "dependency " + blocked + " did not land"})
			status[t.ID] = StatusSkipped
			continue
		}
		t.DependsOn = deps
		pending = append(pending, t)
	}
	return pending, skipped
}

func dropInterrupted(all []Outcome) []Outcome {
	var out []Outcome
	for _, o := range all {
		if o.Status != StatusInterrupted {
			out = append(out, o)
		}
	}
	return out
}

// recoverLanded records tasks that merged after the last checkpoint. If relay
// was killed between a merge and the checkpoint, the report does not know the
// task landed, and running it again would apply its change twice. The merge
// commit's Relay-Task trailer settles it.
func (p *Pipeline) recoverLanded(ctx context.Context, rep *Report) error {
	landed, err := p.Repo.Landed(ctx)
	if err != nil {
		return err
	}
	has := map[string]bool{}
	for _, o := range outcomesInRound(rep.Outcomes, rep.Rounds) {
		has[o.Task.ID] = true
	}
	for _, t := range rep.RoundTasks {
		if !has[t.ID] && landed[fmt.Sprintf("%d/%s", rep.Rounds, t.ID)] {
			p.logf("  [%s] already merged before the interruption; not running it again", t.ID)
			p.taskTo(ctx, rep.Rounds, t.ID, StatusMerged, "recovered from the integration branch")
			rep.Outcomes = append(rep.Outcomes, Outcome{Task: t, Round: rep.Rounds, Status: StatusMerged, Recovered: true})
		}
	}
	return nil
}
