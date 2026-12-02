// Package pipeline runs planner -> parallel workers -> verifier, looping on
// verifier findings until the change passes or the round limit is hit.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/gates"
	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/workspace"
)

// Status of a task at the end of a run.
const (
	StatusMerged    = "merged"
	StatusNoChanges = "no_changes"
	StatusFailed    = "failed"
	StatusSkipped   = "skipped" // a dependency failed
)

type Outcome struct {
	Task     Task   `json:"task"`
	Round    int    `json:"round"`
	Status   string `json:"status"`
	Agent    string `json:"agent,omitempty"`
	Attempts int    `json:"attempts"`
	Branch   string `json:"branch,omitempty"`
	Error    string `json:"error,omitempty"`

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
	GatesPassed bool      `json:"gates_passed"`
	Verdict     Verdict   `json:"verdict"`
	Passed      bool      `json:"passed"`
	CostUSD     float64   `json:"metered_cost_usd"`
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

	goal  string
	logMu sync.Mutex
}

func (p *Pipeline) logf(format string, args ...any) {
	if p.Log == nil {
		return
	}
	p.logMu.Lock()
	defer p.logMu.Unlock()
	fmt.Fprintf(p.Log, format+"\n", args...)
}

// call runs an agent, records it in the ledger, and enforces the budget.
func (p *Pipeline) call(ctx context.Context, a agent.Agent, role, task string, attempt int, prompt, dir string) (agent.Result, error) {
	if b := p.Cfg.BudgetUSD; b > 0 && p.Ledger.Total() >= b {
		return agent.Result{}, fmt.Errorf("%w ($%.2f of $%.2f)", ErrBudget, p.Ledger.Total(), b)
	}
	res, err := a.Run(ctx, agent.Request{Role: role, Prompt: prompt, Dir: dir})
	e := ledger.Entry{Role: role, Agent: a.Name(), Task: task, Attempt: attempt,
		DurationMS: res.Duration.Milliseconds(), InTokens: res.InputTokens,
		OutTokens: res.OutputTokens, CostUSD: res.CostUSD, OK: err == nil}
	if err != nil {
		e.Note = firstLine(err.Error())
	}
	p.Ledger.Add(e)
	return res, err
}

// PlanOnly asks the planner for a validated plan without running anything else.
func (p *Pipeline) PlanOnly(ctx context.Context, goal string) (Plan, error) {
	files, err := p.Repo.Files(ctx)
	if err != nil {
		return Plan{}, err
	}
	prompt := plannerPrompt(goal, truncate(files, 20000))
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		res, err := p.call(ctx, p.Planner, "planner", "", attempt, prompt, p.Repo.IntegDir)
		if err != nil {
			return Plan{}, err
		}
		var plan Plan
		if err := decodeJSON(res.Output, &plan); err != nil {
			lastErr = fmt.Errorf("planner output was not valid JSON: %w", err)
		} else if err := plan.Validate(); err != nil {
			lastErr = fmt.Errorf("planner produced an invalid plan: %w", err)
		} else {
			return plan, nil
		}
		prompt += "\n\nYour previous reply was rejected: " + lastErr.Error() + "\nReply again with only valid JSON."
	}
	return Plan{}, lastErr
}

// Run executes the whole pipeline.
func (p *Pipeline) Run(ctx context.Context, goal string) (*Report, error) {
	p.goal = goal
	rep := &Report{RunID: p.Repo.RunID, Goal: goal, Base: p.Repo.Base, Integration: p.Repo.Integration}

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

	tasks := plan.Tasks
	for round := 1; round <= p.Cfg.MaxRounds; round++ {
		rep.Rounds = round
		p.logf("round %d: %d task(s)", round, len(tasks))
		outs, err := p.execute(ctx, round, tasks)
		rep.Outcomes = append(rep.Outcomes, outs...)
		if err != nil {
			rep.CostUSD = p.Ledger.Total()
			return rep, err
		}

		p.logf("round %d: running gates on merged result", round)
		gres, ok := gates.Run(ctx, p.Repo.IntegDir, p.Cfg.Gates)
		rep.GatesPassed = ok
		diff, err := p.Repo.Diff(ctx)
		if err != nil {
			return rep, err
		}

		p.logf("round %d: verifying with %s", round, p.Verifier.Name())
		verdict, err := p.verify(ctx, round, goal, plan, rep.Outcomes, gates.Report(gres), diff)
		if err != nil {
			rep.CostUSD = p.Ledger.Total()
			return rep, err
		}
		rep.Verdict = verdict
		p.logf("round %d: verifier pass=%v gates=%v: %s", round, verdict.Pass, ok, verdict.Summary)
		if verdict.Pass && ok {
			rep.Passed = true
			break
		}
		tasks = fixTasks(round+1, verdict, ok, gres)
	}
	rep.CostUSD = p.Ledger.Total()
	return rep, nil
}

func (p *Pipeline) verify(ctx context.Context, round int, goal string, plan Plan, outs []Outcome, gateReport, diff string) (Verdict, error) {
	prompt := verifierPrompt(goal, plan, outs, gateReport, truncate(diff, 80000))
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		res, err := p.call(ctx, p.Verifier, "verifier", fmt.Sprintf("round%d", round), attempt, prompt, p.Repo.IntegDir)
		if err != nil {
			return Verdict{}, err
		}
		var v Verdict
		if err := decodeJSON(res.Output, &v); err == nil {
			if v.Pass {
				v.Issues = nil
			}
			return v, nil
		} else {
			lastErr = err
		}
		prompt += "\n\nYour previous reply was not valid JSON (" + lastErr.Error() + "). Reply with only the JSON."
	}
	return Verdict{}, fmt.Errorf("verifier output was not valid JSON: %w", lastErr)
}

// fixTasks turns verifier issues (and gate failures it may not have itemised)
// into the next round's work. Fix tasks run sequentially: they usually touch
// the same code, so parallel merges would just conflict.
func fixTasks(round int, v Verdict, gatesOK bool, gres []gates.Result) []Task {
	var out []Task
	prev := ""
	add := func(title, instr string) {
		id := fmt.Sprintf("r%d-fix%d", round, len(out)+1)
		t := Task{ID: id, Title: title, Instructions: instr,
			Acceptance: "The issue is resolved and all gates pass."}
		if prev != "" {
			t.DependsOn = []string{prev}
		}
		out = append(out, t)
		prev = id
	}
	for _, is := range v.Issues {
		add(is.Title, is.Instructions)
	}
	if !gatesOK && len(out) == 0 {
		add("Make the gates pass", "The merged result fails its checks:\n"+gates.Report(gres))
	}
	if len(out) == 0 { // verifier failed it without saying why
		add("Address verifier concerns", "The verifier rejected the change: "+v.Summary)
	}
	return out
}

// execute runs tasks wave by wave. Within a wave, up to Cfg.Parallel workers run at once.
func (p *Pipeline) execute(ctx context.Context, round int, tasks []Task) ([]Outcome, error) {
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
			go func(i int, t Task) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				outs[i] = p.runTask(ctx, round, t)
			}(i, t)
		}
		wg.Wait()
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
		if s, ok := status[d]; ok && s != StatusMerged && s != StatusNoChanges {
			return d
		}
	}
	return ""
}

// runTask: worker attempts, then escalation attempts, each checked by the gates
// in an isolated worktree. A passing attempt is committed and merged. A merge
// conflict redoes the task once on the new integration tip.
func (p *Pipeline) runTask(ctx context.Context, round int, t Task) Outcome {
	o := Outcome{Task: t, Round: round, Status: StatusFailed}
	schedule := make([]agent.Agent, 0, p.Cfg.MaxAttempts+p.Cfg.EscalationAttempts)
	for i := 0; i < p.Cfg.MaxAttempts; i++ {
		schedule = append(schedule, p.Worker)
	}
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
		o.Attempts++
		o.Agent = a.Name()
		role := "worker"
		if i >= p.Cfg.MaxAttempts {
			role = "escalation"
		}
		p.logf("  [%s] attempt %d with %s (%s)", t.ID, o.Attempts, a.Name(), role)
		_, err := p.call(ctx, a, role, t.ID, o.Attempts, workerPrompt(p.goal, t, feedback, i+1), dir)
		if err != nil {
			if errors.Is(err, ErrBudget) {
				o.Error = err.Error()
				o.budgetHit = true
				return *o, false
			}
			feedback = "The agent itself errored: " + agent.Tail(err.Error(), 3000)
			p.logf("  [%s] agent error: %s", t.ID, firstLine(err.Error()))
			continue
		}
		gres, ok := gates.Run(ctx, dir, p.Cfg.Gates)
		if !ok {
			feedback = gates.Report(gres)
			p.logf("  [%s] gates failed (%s)", t.ID, gres[len(gres)-1].Name)
			continue
		}
		msg := fmt.Sprintf("%s\n\nAgent: %s completed relay task %s (run %s, attempt %d)", t.Title, a.Name(), t.ID, p.Repo.RunID, o.Attempts)
		committed, err := workspace.Commit(ctx, dir, msg)
		if err != nil {
			o.Error = err.Error()
			return *o, false
		}
		if !committed {
			o.Status = StatusNoChanges
			o.Error = ""
			p.logf("  [%s] passed with no changes", t.ID)
			return *o, false
		}
		if err := p.Repo.Merge(ctx, branch, "Merge relay task "+t.ID+": "+t.Title); err != nil {
			if errors.Is(err, workspace.ErrConflict) {
				return *o, true
			}
			o.Error = err.Error()
			return *o, false
		}
		o.Status = StatusMerged
		o.Error = ""
		p.logf("  [%s] merged", t.ID)
		return *o, false
	}
	o.Status = StatusFailed
	if feedback != "" {
		o.Error = "all attempts failed; last failure:\n" + agent.Tail(feedback, 2000)
	}
	p.logf("  [%s] failed after %d attempt(s)", t.ID, o.Attempts)
	return *o, false
}
