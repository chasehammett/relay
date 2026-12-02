package eval

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Report renders the markdown report for a results file. Sections, in order:
//
//  1. Harness checks: oracle solvers that must score 100% / 0%.
//  2. Solvers: resolve rate with 95% CI, cost, cost per resolved task.
//  3. Orchestration: what relay did inside its attempts, and whether its own
//     pass/fail verdict agrees with the hidden tests.
//  4. Resilience: chaos scenarios (one agent broken on purpose) against the
//     unbroken pipeline, and the invariant that faults never produce a pass.
//  5. Paired comparisons: exact McNemar between every pair of agent solvers,
//     which is how ablations show what each orchestration feature contributes.
func Report(recs []Record, nInstances int) string {
	var b strings.Builder
	sums := Summarize(recs)
	fmt.Fprintf(&b, "# relay eval report\n\n%d instances, %d graded attempts\n\n", nInstances, len(recs))
	writeHarnessChecks(&b, sums)
	agents := writeSolverTable(&b, sums)
	writeOrchestration(&b, recs)
	writeResilience(&b, recs)
	writePairwise(&b, recs, agents)
	writeErrors(&b, sums)
	b.WriteString("\nCLI agents are metered only with \"output\": \"claude-json\"; others show $0 here and bill separately.\n")
	return b.String()
}

func writeHarnessChecks(b *strings.Builder, sums []SolverSummary) {
	b.WriteString("## Harness checks\n\n")
	n := 0
	for _, s := range sums {
		var want string
		var ok bool
		switch s.Solver {
		case "oracle-gold":
			want, ok = "must be 100%", s.Resolved == s.Attempts
		case "oracle-empty", "oracle-delete-tests":
			want, ok = "must be 0%", s.Resolved == 0
		default:
			continue
		}
		n++
		mark := "PASS"
		if !ok {
			mark = "**FAIL: harness or dataset is broken; do not trust agent numbers**"
		}
		fmt.Fprintf(b, "- %s: %d/%d resolved (%s) %s\n", s.Solver, s.Resolved, s.Attempts, want, mark)
	}
	if n == 0 {
		b.WriteString("- no oracle solvers were run; add `-solver oracle-gold -solver oracle-empty` to validate the harness\n")
	}
}

func writeSolverTable(b *strings.Builder, sums []SolverSummary) []string {
	b.WriteString("\n## Solvers\n\n| solver | resolved | rate | 95% CI | metered cost | cost / resolved | median solve | outcomes |\n|---|---|---|---|---|---|---|---|\n")
	var agents []string
	for _, s := range sums {
		if strings.HasPrefix(s.Solver, "oracle-") {
			continue
		}
		agents = append(agents, s.Solver)
		cpr := "n/a"
		if !math.IsInf(s.CostPerResolved, 1) {
			cpr = fmt.Sprintf("$%.4f", s.CostPerResolved)
		}
		outcomes := statusLine(s.Statuses)
		if s.Aborted > 0 {
			outcomes += fmt.Sprintf("; aborted %d", s.Aborted)
		}
		fmt.Fprintf(b, "| %s | %d/%d | %.1f%% | %.1f–%.1f%% | $%.4f | %s | %s | %s |\n",
			s.Solver, s.Resolved, s.Attempts, 100*s.Rate, 100*s.Lo, 100*s.Hi, s.CostUSD, cpr,
			s.MedianSolve.Round(time.Second), outcomes)
	}
	if len(agents) == 0 {
		b.WriteString("| (none) | | | | | | | |\n")
	}
	return agents
}

func writePairwise(b *strings.Builder, recs []Record, agents []string) {
	if len(agents) < 2 {
		return
	}
	b.WriteString("\n## Paired comparisons (exact McNemar)\n\n| A | B | pairs | only A | only B | both | neither | p |\n|---|---|---|---|---|---|---|---|\n")
	sort.Strings(agents)
	for i := 0; i < len(agents); i++ {
		for j := i + 1; j < len(agents); j++ {
			pw := Compare(recs, agents[i], agents[j])
			fmt.Fprintf(b, "| %s | %s | %d | %d | %d | %d | %d | %.3g |\n",
				pw.A, pw.B, pw.Pairs, pw.OnlyA, pw.OnlyB, pw.Both, pw.Neither, pw.P)
		}
	}
	b.WriteString("\nOnly pairs where exactly one side resolved carry information. p < 0.05 means the difference is unlikely to be chance; with few such pairs no test can find a difference, so add tasks before drawing conclusions.\n")
}

func pct(n, d int) string {
	if d == 0 {
		return "0"
	}
	return fmt.Sprintf("%d (%.0f%%)", n, 100*float64(n)/float64(d))
}

func statusLine(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

// writeErrors lists the first distinct errors per solver, so an aborted run
// is diagnosable from the report alone.
func writeErrors(b *strings.Builder, sums []SolverSummary) {
	any := false
	for _, s := range sums {
		if len(s.Errors) == 0 {
			continue
		}
		if !any {
			b.WriteString("\n## Errors\n\nFirst distinct errors per solver. Under chaos scenarios these are expected; elsewhere they need fixing before the numbers mean anything.\n\n")
			any = true
		}
		for _, e := range s.Errors {
			fmt.Fprintf(b, "- %s: %s\n", s.Solver, e)
		}
	}
}
