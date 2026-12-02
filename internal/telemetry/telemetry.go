// Package telemetry wires relay into OpenTelemetry.
//
// Spans follow the OpenTelemetry GenAI agent semantic conventions
// (semantic-conventions-genai; agent spans are in Development status, so the
// version emitted is pinned in SemconvVersion):
//
//	invoke_workflow relay          one pipeline run
//	├── plan <planner>             the planner stage
//	│   └── invoke_agent <agent>   each agent call, with token usage
//	├── relay.task <id>            one task: attempts, gates, merge
//	│   ├── invoke_agent <agent>
//	│   └── relay.gate <name>
//	└── relay.verify               merged-result gates + verifier
//
// Relay-specific facts (role, task, attempt, cost, outcome) use the relay.*
// namespace so they never collide with the standard gen_ai.* attributes.
// Traces always go to a JSONL file in the run directory; set the standard
// OTEL_EXPORTER_OTLP_ENDPOINT to also send them to any OTLP backend
// (Jaeger, Grafana Tempo, Honeycomb, Datadog, ...).
package telemetry

import (
	"context"
	"errors"
	"io"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// SemconvVersion is the GenAI semantic conventions release relay targets.
const SemconvVersion = "1.42.0"

// InstrumentationName identifies relay's tracer.
const InstrumentationName = "github.com/chasehammett/relay"

// Standard GenAI attribute keys.
var (
	OperationName = attribute.Key("gen_ai.operation.name")
	AgentName     = attribute.Key("gen_ai.agent.name")
	ProviderName  = attribute.Key("gen_ai.provider.name")
	RequestModel  = attribute.Key("gen_ai.request.model")
	InputTokens   = attribute.Key("gen_ai.usage.input_tokens")
	OutputTokens  = attribute.Key("gen_ai.usage.output_tokens")
	ErrorType     = attribute.Key("error.type")
)

// Well-known operation names.
const (
	OpInvokeWorkflow = "invoke_workflow"
	OpInvokeAgent    = "invoke_agent"
	OpPlan           = "plan"
)

// Relay-specific attribute keys.
var (
	RunID     = attribute.Key("relay.run.id")
	Role      = attribute.Key("relay.role")
	TaskID    = attribute.Key("relay.task.id")
	Attempt   = attribute.Key("relay.attempt")
	Round     = attribute.Key("relay.round")
	CostUSD   = attribute.Key("relay.cost_usd")
	Status    = attribute.Key("relay.status")
	GateName  = attribute.Key("relay.gate.name")
	GatePass  = attribute.Key("relay.gate.passed")
	Passed    = attribute.Key("relay.passed")
	Escalated = attribute.Key("relay.escalated")
)

// Tracer returns relay's tracer from the global provider (a no-op until Setup runs).
func Tracer() trace.Tracer { return otel.Tracer(InstrumentationName) }

// Setup installs a global tracer provider that writes spans to traceFile as
// JSON lines and, when OTEL_EXPORTER_OTLP_ENDPOINT is set, also exports over
// OTLP/HTTP. The returned function flushes and must be called before exit.
func Setup(ctx context.Context, traceFile string) (func(context.Context) error, error) {
	f, err := os.OpenFile(traceFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) // a resumed run appends
	if err != nil {
		return nil, err
	}
	provider, err := NewProvider(ctx, f, os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "")
	if err != nil {
		_ = f.Close() // the provider error is what matters
		return nil, err
	}
	otel.SetTracerProvider(provider)
	return func(ctx context.Context) error {
		return errors.Join(provider.Shutdown(ctx), f.Close())
	}, nil
}

// NewProvider builds a provider exporting to w, plus OTLP if asked.
func NewProvider(ctx context.Context, w io.Writer, otlp bool) (*sdktrace.TracerProvider, error) {
	fileExp, err := stdouttrace.New(stdouttrace.WithWriter(w))
	if err != nil {
		return nil, err
	}
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(
		attribute.String("service.name", "relay"),
	))
	if err != nil {
		return nil, err
	}
	opts := []sdktrace.TracerProviderOption{sdktrace.WithResource(res), sdktrace.WithBatcher(fileExp)}
	if otlp {
		exp, err := otlptracehttp.New(ctx) // reads the standard OTEL_EXPORTER_OTLP_* variables
		if err != nil {
			return nil, err
		}
		opts = append(opts, sdktrace.WithBatcher(exp))
	}
	return sdktrace.NewTracerProvider(opts...), nil
}
