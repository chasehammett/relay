package pipeline

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/chasehammett/relay/internal/config"
)

// The span tree must follow the OpenTelemetry GenAI agent conventions so any
// OTLP backend can display a relay run without custom parsing.
func TestTraceFollowsGenAIConventions(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	plan := `{"summary":"s","tasks":[{"id":"t1","title":"x","instructions":"x","acceptance":"y"}]}`
	w := &worker{do: func(_ string, call int, dir string) error {
		if call == 1 {
			return writeFile(dir, "f.txt", "bad\n")
		}
		return writeFile(dir, "f.txt", "good\n")
	}}
	cfg := &config.Config{Gates: []config.Gate{{Name: "check", Run: "grep -qx good f.txt"}}}
	f := setup(t, cfg, static("planner", plan), w.agent("cheap"), nil, static("verifier", pass))
	if _, err := f.p.Run(context.Background(), "goal"); err != nil {
		t.Fatal(err)
	}

	spans := rec.Ended()
	byName := map[string][]sdktrace.ReadOnlySpan{}
	ids := map[string]string{} // span id -> name
	for _, s := range spans {
		byName[s.Name()] = append(byName[s.Name()], s)
		ids[s.SpanContext().SpanID().String()] = s.Name()
	}
	attr := func(s sdktrace.ReadOnlySpan, k string) attribute.Value {
		for _, a := range s.Attributes() {
			if string(a.Key) == k {
				return a.Value
			}
		}
		return attribute.Value{}
	}
	parent := func(s sdktrace.ReadOnlySpan) string { return ids[s.Parent().SpanID().String()] }

	root := byName["invoke_workflow relay"]
	if len(root) != 1 || attr(root[0], "gen_ai.operation.name").AsString() != "invoke_workflow" || !attr(root[0], "relay.passed").AsBool() {
		t.Fatalf("root span wrong: %v", root)
	}
	planSpan := byName["plan planner"]
	if len(planSpan) != 1 || parent(planSpan[0]) != "invoke_workflow relay" || attr(planSpan[0], "gen_ai.operation.name").AsString() != "plan" {
		t.Fatalf("plan span wrong")
	}
	if p := byName["invoke_agent planner"]; len(p) != 1 || parent(p[0]) != "plan planner" {
		t.Fatal("planner call must be a child of the plan span")
	}
	task := byName["relay.task t1"]
	if len(task) != 1 || parent(task[0]) != "invoke_workflow relay" || attr(task[0], "relay.attempt").AsInt64() != 2 || attr(task[0], "relay.status").AsString() != "merged" {
		t.Fatalf("task span wrong: %v", task)
	}
	workers := byName["invoke_agent cheap"]
	if len(workers) != 2 || parent(workers[0]) != "relay.task t1" || attr(workers[1], "relay.role").AsString() != "worker" {
		t.Fatalf("worker spans wrong: %d", len(workers))
	}
	gatesSeen := byName["relay.gate check"]
	if len(gatesSeen) != 3 { // two task attempts + the merged result
		t.Fatalf("gate spans = %d", len(gatesSeen))
	}
	if attr(gatesSeen[0], "relay.gate.passed").AsBool() {
		t.Error("first gate run should have failed")
	}
	if v := byName["invoke_agent verifier"]; len(v) != 1 || parent(v[0]) != "relay.verify" {
		t.Fatal("verifier call must be under relay.verify")
	}
}
