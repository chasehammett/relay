// Report section: what relay did inside its attempts, and whether its own verdict held up.

package eval

import (
	"fmt"
	"sort"
	"strings"
)

// OrchestrationSummary aggregates relay's internal behaviour for one solver.
type OrchestrationSummary struct {
	Solver   string
	Attempts int

	// Relay's own verdict against the hidden tests.
	TrueAccept, FalseAccept, FalseReject, TrueReject int

	// Where landed tasks came from.
	Landed, FirstTry, AfterRetry, Escalated, Failed, Skipped int
	FixTasks, Redos, MultiRound                              int
	// Resolved attempts that needed a retry, an escalation, or a second round.
	RescuedResolved int
	LandedBy        map[string]int // worker agent -> tasks it landed
	Routed          int            // tasks sent to a worker by planner difficulty
}

func SummarizeOrchestration(recs []Record) []OrchestrationSummary {
	by := map[string]*OrchestrationSummary{}
	var names []string
	for _, r := range recs {
		if r.Orchestration == nil {
			continue
		}
		s := by[r.Solver]
		if s == nil {
			s = &OrchestrationSummary{Solver: r.Solver, LandedBy: map[string]int{}}
			by[r.Solver] = s
			names = append(names, r.Solver)
		}
		s.add(r)
	}
	sort.Strings(names)
	out := make([]OrchestrationSummary, 0, len(names))
	for _, n := range names {
		out = append(out, *by[n])
	}
	return out
}

// add folds one attempt into the summary.
func (s *OrchestrationSummary) add(r Record) {
	o := r.Orchestration
	s.Attempts++
	switch {
	case o.SelfPass && r.Resolved:
		s.TrueAccept++
	case o.SelfPass:
		s.FalseAccept++
	case r.Resolved:
		s.FalseReject++
	default:
		s.TrueReject++
	}
	s.Landed += o.Landed
	s.FirstTry += o.FirstTry
	s.AfterRetry += o.AfterRetry
	s.Escalated += o.Escalated
	s.Failed += o.Failed
	s.Skipped += o.Skipped
	s.FixTasks += o.FixTasks
	s.Redos += o.Redone
	s.Routed += o.Routed
	if o.Rounds > 1 {
		s.MultiRound++
	}
	if r.Resolved && (o.AfterRetry > 0 || o.Escalated > 0 || o.Rounds > 1) {
		s.RescuedResolved++
	}
	for agent, n := range o.LandedBy {
		s.LandedBy[agent] += n
	}
}

func writeOrchestration(b *strings.Builder, recs []Record) {
	sums := SummarizeOrchestration(recs)
	if len(sums) == 0 {
		return
	}
	b.WriteString("\n## Orchestration\n\n")
	b.WriteString("Relay's own verdict (gates + verifier) against the hidden tests. A false accept means relay reported success on work the maintainers' tests reject: the number to drive down.\n\n")
	b.WriteString("| solver | attempts | true accept | false accept | false reject | true reject | verdict precision |\n|---|---|---|---|---|---|---|\n")
	for _, s := range sums {
		prec := "n/a"
		if s.TrueAccept+s.FalseAccept > 0 {
			prec = fmt.Sprintf("%.0f%%", 100*float64(s.TrueAccept)/float64(s.TrueAccept+s.FalseAccept))
		}
		fmt.Fprintf(b, "| %s | %d | %d | %d | %d | %d | %s |\n",
			s.Solver, s.Attempts, s.TrueAccept, s.FalseAccept, s.FalseReject, s.TrueReject, prec)
	}
	b.WriteString("\nHow tasks landed. \"Rescued\" counts resolved attempts that needed a retry, an escalation or a verifier round; the ablation comparisons below say whether those rescues were causal.\n\n")
	b.WriteString("| solver | tasks landed | first try | after retry | via escalation | failed | skipped | verifier fix tasks | multi-round attempts | conflict redos | rescued resolves |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, s := range sums {
		fmt.Fprintf(b, "| %s | %d | %s | %s | %s | %d | %d | %d | %d | %d | %d |\n",
			s.Solver, s.Landed, pct(s.FirstTry, s.Landed), pct(s.AfterRetry, s.Landed), pct(s.Escalated, s.Landed),
			s.Failed, s.Skipped, s.FixTasks, s.MultiRound, s.Redos, s.RescuedResolved)
	}
	b.WriteString("\nWhich worker landed the tasks. With a pool or difficulty routes, this shows how the work was actually split.\n\n| solver | landed by worker | routed by difficulty |\n|---|---|---|\n")
	for _, s := range sums {
		fmt.Fprintf(b, "| %s | %s | %d |\n", s.Solver, countLine(s.LandedBy), s.Routed)
	}
}

func countLine(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}
