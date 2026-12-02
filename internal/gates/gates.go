// Package gates runs the deterministic checks (build, test, lint) that decide
// whether work passes. Models propose; gates decide.
package gates

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/telemetry"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type Result struct {
	Name   string
	Passed bool
	Output string
}

// Run executes every gate in dir, stopping at the first failure.
func Run(ctx context.Context, dir string, gs []config.Gate) ([]Result, bool) {
	var out []Result
	for _, g := range gs {
		timeout := time.Duration(g.TimeoutMinutes) * time.Minute
		if timeout <= 0 {
			timeout = 15 * time.Minute
		}
		gctx, span := telemetry.Tracer().Start(ctx, "relay.gate "+g.Name, trace.WithAttributes(telemetry.GateName.String(g.Name)))
		cctx, cancel := context.WithTimeout(gctx, timeout)
		cmd := exec.CommandContext(cctx, "sh", "-c", g.Run)
		cmd.Dir = dir
		b, err := cmd.CombinedOutput()
		cancel()
		span.SetAttributes(telemetry.GatePass.Bool(err == nil))
		if err != nil {
			span.SetStatus(codes.Error, "gate failed")
		}
		span.End()
		r := Result{Name: g.Name, Passed: err == nil, Output: agent.Tail(string(b), 8000)}
		if err != nil {
			r.Output += "\n" + err.Error()
		}
		out = append(out, r)
		if !r.Passed {
			return out, false
		}
	}
	return out, true
}

// Report formats results for a prompt.
func Report(rs []Result) string {
	if len(rs) == 0 {
		return "(no gates configured)"
	}
	var b strings.Builder
	for _, r := range rs {
		status := "PASS"
		if !r.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(&b, "### gate %s: %s\n", r.Name, status)
		if !r.Passed {
			b.WriteString("```\n" + r.Output + "\n```\n")
		}
	}
	return b.String()
}
