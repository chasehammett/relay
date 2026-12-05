package pipeline

// OpenTelemetry spans for agent calls, following the GenAI agent conventions.

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/redact"
	"github.com/chasehammett/relay/internal/telemetry"
)

func startAgentSpan(ctx context.Context, a agent.Agent, c callInfo) (context.Context, trace.Span) {
	ctx, span := telemetry.Tracer().Start(ctx, telemetry.OpInvokeAgent+" "+a.Name(), trace.WithAttributes(
		telemetry.OperationName.String(telemetry.OpInvokeAgent),
		telemetry.AgentName.String(a.Name()),
		telemetry.Role.String(c.role),
		telemetry.Attempt.Int(c.attempt),
		attribute.Int("relay.call.try", c.try)))
	if c.task != "" {
		span.SetAttributes(telemetry.TaskID.String(c.task))
	}
	if c.fallbackFor != "" {
		span.SetAttributes(attribute.String("relay.fallback_for", c.fallbackFor))
	}
	if d, ok := a.(agent.Describer); ok {
		if v := d.Provider(); v != "" {
			span.SetAttributes(telemetry.ProviderName.String(v))
		}
		if v := d.Model(); v != "" {
			span.SetAttributes(telemetry.RequestModel.String(v))
		}
	}
	return ctx, span
}

func endAgentSpan(span trace.Span, res agent.Result, err error) {
	if res.InputTokens > 0 || res.OutputTokens > 0 {
		span.SetAttributes(telemetry.InputTokens.Int64(res.InputTokens), telemetry.OutputTokens.Int64(res.OutputTokens))
	}
	span.SetAttributes(telemetry.CostUSD.Float64(res.CostUSD))
	if err != nil {
		span.SetAttributes(telemetry.ErrorType.String("agent_error"))
		span.SetStatus(codes.Error, redact.String(firstLine(err.Error())))
	}
	span.End()
}
