package pipeline

// Run and task state machines.
//
// Every state change goes through transition(), which checks it against the
// table below and emits an Event. Events are written to events.jsonl, one per
// line, each with the run ID and the trace and span IDs current at the time,
// so a run can be rebuilt from its events alone and joined to its trace and
// ledger. An illegal transition is a bug in relay: it is still recorded
// (marked invalid) and reported through OnInvalidTransition.
//
//	run:  planning -> running -> verifying -> passed
//	                     ^           |-----> running   (next round)
//	                     |           |-----> failed    (rounds used up)
//	      any active state -> failed | interrupted
//
//	task: pending -> running -> merged | failed | interrupted
//	      pending -> skipped                (a dependency did not land)
//	      pending -> merged                 (recovered from git on resume)
//	      merged  -> overwritten            (a later merge in its wave replaced it)

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// Run states.
const (
	RunPlanning    = "planning"
	RunRunning     = "running"
	RunVerifying   = "verifying"
	RunPassed      = "passed"
	RunFailed      = "failed"
	RunInterrupted = "interrupted"
)

// TaskPending and TaskRunning are the task states before an outcome; the
// final ones are the Status* values.
const (
	TaskPending = "pending"
	TaskRunning = "running"
)

var runTransitions = map[string][]string{
	"":             {RunPlanning, RunRunning}, // a fresh run plans; a resumed one continues
	RunPlanning:    {RunRunning, RunFailed, RunInterrupted},
	RunRunning:     {RunVerifying, RunFailed, RunInterrupted},
	RunVerifying:   {RunPassed, RunRunning, RunFailed, RunInterrupted},
	RunInterrupted: {RunRunning, RunPlanning},
	RunFailed:      {RunRunning}, // resumed, e.g. after a budget stop
}

var taskTransitions = map[string][]string{
	TaskPending:       {TaskRunning, StatusSkipped, StatusMerged},
	TaskRunning:       {StatusMerged, StatusFailed, StatusInterrupted},
	StatusMerged:      {StatusOverwritten},
	StatusInterrupted: {TaskRunning}, // resumed in the same process
}

// Event is one recorded state change.
type Event struct {
	Time    time.Time `json:"time"`
	RunID   string    `json:"run_id"`
	Kind    string    `json:"kind"` // run or task
	Task    string    `json:"task,omitempty"`
	Round   int       `json:"round,omitempty"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Detail  string    `json:"detail,omitempty"`
	TraceID string    `json:"trace_id,omitempty"`
	SpanID  string    `json:"span_id,omitempty"`
	Invalid bool      `json:"invalid,omitempty"`
}

func allowed(table map[string][]string, from, to string) bool {
	for _, s := range table[from] {
		if s == to {
			return true
		}
	}
	return false
}

// runTo moves the run to a new state.
func (p *Pipeline) runTo(ctx context.Context, rep *Report, to, detail string) {
	p.stateMu.Lock()
	from := rep.State
	rep.State = to
	p.stateMu.Unlock()
	if from == to {
		return
	}
	p.emit(ctx, Event{Kind: "run", Round: rep.Rounds, From: from, To: to, Detail: detail,
		Invalid: !allowed(runTransitions, from, to)})
}

// taskTo moves a task to a new state.
func (p *Pipeline) taskTo(ctx context.Context, round int, id, to, detail string) {
	key := fmt.Sprintf("%d/%s", round, id)
	p.stateMu.Lock()
	if p.taskState == nil {
		p.taskState = map[string]string{}
	}
	from, ok := p.taskState[key]
	if !ok {
		from = TaskPending
	}
	p.taskState[key] = to
	p.stateMu.Unlock()
	p.emit(ctx, Event{Kind: "task", Task: id, Round: round, From: from, To: to, Detail: detail,
		Invalid: !allowed(taskTransitions, from, to)})
}

func (p *Pipeline) emit(ctx context.Context, e Event) {
	e.Time, e.RunID = time.Now().UTC(), p.Repo.RunID
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		e.TraceID, e.SpanID = sc.TraceID().String(), sc.SpanID().String()
	}
	if e.Invalid {
		p.logf("  internal error: illegal %s transition %s -> %s %s", e.Kind, e.From, e.To, e.Task)
		if p.OnInvalidTransition != nil {
			p.OnInvalidTransition(e)
		}
	}
	if p.OnEvent != nil {
		p.eventMu.Lock()
		defer p.eventMu.Unlock()
		p.OnEvent(e)
	}
}

// finish settles the run's final state from how the rounds ended.
func (p *Pipeline) finish(ctx context.Context, rep *Report, err error) {
	switch {
	case rep.Passed:
		p.runTo(ctx, rep, RunPassed, "")
	case ctx.Err() != nil:
		p.runTo(ctx, rep, RunInterrupted, ctx.Err().Error())
	case err != nil:
		p.runTo(ctx, rep, RunFailed, firstLine(err.Error()))
	default:
		p.runTo(ctx, rep, RunFailed, "not passed after the last round")
	}
}
