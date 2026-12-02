package telemetry

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
