package telemetry

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
)

func TestSetupWritesSpansToFile(t *testing.T) {
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	path := filepath.Join(t.TempDir(), "trace.jsonl")
	shutdown, err := Setup(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_, span := Tracer().Start(context.Background(), OpInvokeWorkflow+" relay")
	span.SetAttributes(OperationName.String(OpInvokeWorkflow), RunID.String("r1"))
	span.End()
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{`"Name":"invoke_workflow relay"`, `"gen_ai.operation.name"`, `"relay.run.id"`, `"service.name"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("trace file missing %s", want)
		}
	}
}

// With OTLP enabled the provider gets a second exporter. Building it must not
// need the collector to be reachable; spans are sent in the background.
func TestProviderWithOTLP(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	var buf strings.Builder
	p, err := NewProvider(context.Background(), &buf, true)
	if err != nil {
		t.Fatal(err)
	}
	_, span := p.Tracer(InstrumentationName).Start(context.Background(), "invoke_agent x")
	span.End()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.Shutdown(ctx) // the OTLP export fails (nothing listens); the file export must still have happened
	if !strings.Contains(buf.String(), "invoke_agent x") {
		t.Fatal("file exporter did not receive the span")
	}
}

func TestSetupReportsUnwritableTraceFile(t *testing.T) {
	if _, err := Setup(context.Background(), filepath.Join(t.TempDir(), "missing", "dir", "trace.jsonl")); err == nil {
		t.Fatal("want an error for an unwritable trace path")
	}
}
