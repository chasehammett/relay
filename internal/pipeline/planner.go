// Planner stage: ask for a plan and validate it, with one retry on bad output.

package pipeline

import (
	"context"
	"fmt"

	"github.com/chasehammett/relay/internal/telemetry"
	"go.opentelemetry.io/otel/trace"
)

// PlanOnly asks the planner for a validated plan without running anything else.
func (p *Pipeline) PlanOnly(ctx context.Context, goal string) (Plan, error) {
	files, err := p.Repo.Files(ctx)
	if err != nil {
		return Plan{}, err
	}
	ctx, span := telemetry.Tracer().Start(ctx, telemetry.OpPlan+" "+p.Planner.Name(), trace.WithAttributes(
		telemetry.OperationName.String(telemetry.OpPlan), telemetry.AgentName.String(p.Planner.Name())))
	defer span.End()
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
		} else if max := p.Cfg.MaxTasks; max > 0 && len(plan.Tasks) > max {
			lastErr = fmt.Errorf("planner produced %d tasks; at most %d are allowed, so combine related work into fewer tasks", len(plan.Tasks), max)
		} else {
			return plan, nil
		}
		prompt += "\n\nYour previous reply was rejected: " + lastErr.Error() + "\nReply again with only valid JSON."
	}
	return Plan{}, lastErr
}
