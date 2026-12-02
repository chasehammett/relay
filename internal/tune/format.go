package tune

import (
	"fmt"
	"math"
	"strings"
)

// Format renders the suggestion with its evidence, for a terminal or a PR.
func Format(s *Suggestion) string {
	var b strings.Builder
	b.WriteString("Solo baselines (95% Wilson interval; McNemar p against the strongest agent):\n\n")
	b.WriteString("| agent | resolved | rate | 95% CI | $/resolved | vs strongest |\n|---|---|---|---|---|---|\n")
	for i, a := range s.Agents {
		vs := "strongest"
		if i > 0 {
			verdict := "tied"
			if !a.Tied {
				verdict = "worse"
			}
			vs = fmt.Sprintf("%s (p=%.3f, %d pairs)", verdict, a.VsBest.P, a.VsBest.Pairs)
		}
		cpr := "n/a"
		if !math.IsInf(a.CostPerResolved, 1) {
			cpr = fmt.Sprintf("$%.4f", a.CostPerResolved)
		}
		fmt.Fprintf(&b, "| %s | %d/%d | %.0f%% | %.0f-%.0f%% | %s | %s |\n",
			a.Agent, a.Resolved, a.Attempts, 100*a.Rate, 100*a.Lo, 100*a.Hi, cpr, vs)
	}
	b.WriteString("\nSuggested:\n")
	fmt.Fprintf(&b, "  worker      %s (cheapest per resolved task among agents not significantly worse than %s)\n", s.Worker, s.Strongest)
	if s.Escalation != "" {
		fmt.Fprintf(&b, "  escalation  %s (resolved %d of the %d tasks %s missed)\n", s.Escalation, s.Rescued, s.WorkerMisses, s.Worker)
	}
	if len(s.Pool) > 0 {
		fmt.Fprintf(&b, "  pool        %s, rotate_on_retry=%v\n", strings.Join(s.Pool, ", "), s.RotateOnRetry)
	}
	if s.Fallback != "" {
		fmt.Fprintf(&b, "  fallback    %s -> %s\n", s.Worker, s.Fallback)
	}
	for _, n := range s.Notes {
		fmt.Fprintf(&b, "note: %s\n", n)
	}
	return b.String()
}
