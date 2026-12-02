package view

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/pipeline"
	"github.com/chasehammett/relay/internal/telemetry"
)

// writeRun builds a run directory the way relay does: a real trace through
// the OpenTelemetry SDK, a ledger, and a report.
func writeRun(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var trace bytes.Buffer
	tp, err := telemetry.NewProvider(context.Background(), &trace, false)
	if err != nil {
		t.Fatal(err)
	}
	tr := tp.Tracer("test")
	ctx, wf := tr.Start(context.Background(), "invoke_workflow relay")
	pctx, plan := tr.Start(ctx, "plan claude")
	_, call := tr.Start(pctx, "invoke_agent claude")
	call.End()
	plan.End()
	tctx, task := tr.Start(ctx, "relay.task t1")
	task.SetAttributes(attribute.String("relay.status", "merged"))
	_, bad := tr.Start(tctx, "invoke_agent ergo")
	bad.SetStatus(codes.Error, "503")
	bad.End()
	_, fb := tr.Start(tctx, "invoke_agent claude")
	fb.SetAttributes(attribute.String("relay.fallback_for", "ergo"))
	fb.End()
	_, g1 := tr.Start(tctx, "relay.gate test")
	g1.SetAttributes(attribute.Bool("relay.gate.passed", false))
	g1.End()
	_, g2 := tr.Start(tctx, "relay.gate test")
	g2.SetAttributes(attribute.Bool("relay.gate.passed", true))
	g2.End()
	task.End()
	_, v := tr.Start(ctx, "relay.verify")
	v.End()
	wf.End()
	if err := tp.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "trace.jsonl"), trace.Bytes(), 0o644)

	led, _ := ledger.Open(filepath.Join(dir, "ledger.jsonl"))
	led.Add(ledger.Entry{Role: "worker", Agent: "ergo", OK: false, CostUSD: 0})
	led.Add(ledger.Entry{Role: "worker", Agent: "claude", OK: true, InTokens: 1200, OutTokens: 300, CostUSD: 0.0125})
	led.Close()

	rep := pipeline.Report{RunID: "r1", Goal: `add <script>alert(1)</script> safely`, Base: "0123456789abcdef", Integration: "relay/r1/integration",
		Rounds: 1, Passed: true, GatesPassed: true, Verdict: pipeline.Verdict{Pass: true, Summary: "looks right"},
		Outcomes:   []pipeline.Outcome{{Task: pipeline.Task{ID: "t1", Title: "fix it"}, Round: 1, Status: "merged", Attempts: 2, Agent: "claude", Route: "pool"}},
		Resilience: pipeline.ResilienceStats{CallRetries: 2, Fallbacks: 1, BreakerTrips: 1}}
	b, _ := json.Marshal(rep)
	os.WriteFile(filepath.Join(dir, "report.json"), b, 0o644)
	return dir
}

func TestLoadAndRender(t *testing.T) {
	p, err := Load(writeRun(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Rows) != 3 || p.Rows[0].Label != "plan" || p.Rows[1].Label != "t1" || p.Rows[2].Label != "verify" {
		t.Fatalf("rows %+v", p.Rows)
	}
	kinds := map[string]int{}
	for _, b := range p.Rows[1].Bars {
		kinds[b.Kind]++
		if b.Left < 0 || b.Left > 100 || b.Width <= 0 {
			t.Errorf("bar out of range: %+v", b)
		}
	}
	if kinds["phase"] != 1 || kinds["agent-error"] != 1 || kinds["agent"] != 1 || kinds["gate-fail"] != 1 || kinds["gate-pass"] != 1 {
		t.Fatalf("task bars %v", kinds)
	}
	if p.TotalCost != 0.0125 || len(p.Agents) != 2 || p.Agents[1].Failures != 1 {
		t.Fatalf("agents %+v total %v", p.Agents, p.TotalCost)
	}

	var out bytes.Buffer
	if err := Render(&out, p); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"relay run <code>r1</code>", "chip good\">passed", "fix it", "fallback for ergo",
		"2 · 1 · 1", "$0.0125", "git merge relay/r1/integration", "&lt;script&gt;"} {
		if !strings.Contains(html, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(html, "<script>alert") {
		t.Fatal("goal text was not escaped")
	}
}

func TestLoadWithoutTraceOrLedger(t *testing.T) {
	dir := writeRun(t)
	os.Remove(filepath.Join(dir, "trace.jsonl"))
	os.Remove(filepath.Join(dir, "ledger.jsonl"))
	p, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Render(&out, p); err != nil || strings.Contains(out.String(), "<h2>Timeline</h2>") {
		t.Fatalf("a run without a trace should render without a timeline: %v", err)
	}
	if _, err := Load(t.TempDir()); err == nil {
		t.Fatal("want an error without report.json")
	}
}

func TestParseTraceHandlesAppendedRuns(t *testing.T) {
	dir := writeRun(t)
	b, _ := os.ReadFile(filepath.Join(dir, "trace.jsonl"))
	spans, err := ParseTrace(bytes.NewReader(append(b, b...))) // a resumed run appends
	if err != nil || len(spans) != 2*9 {
		t.Fatalf("spans %d err %v", len(spans), err)
	}
	if _, err := ParseTrace(strings.NewReader(`{"Name": "x"} {broken`)); err == nil || errors.Is(err, nil) {
		t.Fatal("want an error for a corrupt trace")
	}
}
