// Package gates runs the deterministic checks (build, test, lint) that decide
// whether work passes. Models propose; gates decide.
package gates

import (
	"context"
	"fmt"
	"os/exec"
	"path"
	"sort"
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

// Run executes every gate in full in dir, stopping at the first failure.
func Run(ctx context.Context, dir string, gs []config.Gate) ([]Result, bool) {
	return run(ctx, dir, gs, nil)
}

// RunScoped runs gates for one task attempt: gates with scope "changed" see
// only the files the task changed. A scoped gate with nothing to check is
// skipped; the full run on the merged result still covers it.
func RunScoped(ctx context.Context, dir string, gs []config.Gate, changed []string) ([]Result, bool) {
	if changed == nil {
		changed = []string{}
	}
	return run(ctx, dir, gs, changed)
}

func run(ctx context.Context, dir string, gs []config.Gate, changed []string) ([]Result, bool) {
	var out []Result
	for _, g := range gs {
		command, skip := Expand(g, changed)
		if skip {
			out = append(out, Result{Name: g.Name, Passed: true, Output: "skipped: nothing in scope changed"})
			continue
		}
		g.Run = command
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

// Expand fills {packages} and {files} for a gate. changed == nil means a full
// run. It reports skip when a scoped gate has nothing to look at.
func Expand(g config.Gate, changed []string) (command string, skip bool) {
	if g.Scope != config.ScopeChanged {
		return g.Run, false
	}
	if changed == nil {
		return strings.NewReplacer("{packages}", "./...", "{files}", ".").Replace(g.Run), false
	}
	pkgs := goPackages(changed)
	needPkgs, needFiles := strings.Contains(g.Run, "{packages}"), strings.Contains(g.Run, "{files}")
	if (needPkgs && len(pkgs) == 0) || (needFiles && len(changed) == 0) {
		return "", true
	}
	return strings.NewReplacer("{packages}", shellJoin(pkgs), "{files}", shellJoin(changed)).Replace(g.Run), false
}

// goPackages turns changed .go files into package patterns: a/b/x.go -> ./a/b.
func goPackages(files []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		if !strings.HasSuffix(f, ".go") {
			continue
		}
		dir := path.Dir(f)
		p := "./" + dir
		if dir == "." {
			p = "."
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func shellJoin(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}
