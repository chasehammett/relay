// Report section: chaos scenarios against the unbroken pipeline.

package bench

import (
	"fmt"
	"sort"
	"strings"
)

// ChaosSummary is one chaos scenario compared with its unbroken baseline.
type ChaosSummary struct {
	Solver, Baseline string
	Attempts         int
	Resolved         int
	BaselineResolved int // on the same (instance, seed) pairs
	FalseAccepts     int // relay said pass, hidden tests said no
	Aborted          int // the run ended with an error instead of a report
	Retries          int
	Fallbacks        int
	BreakerTrips     int
}

func SummarizeChaos(recs []Record) []ChaosSummary {
	type key struct {
		solver, id string
		seed       int
	}
	resolved := map[key]bool{}
	for _, r := range recs {
		resolved[key{r.Solver, r.InstanceID, r.Seed}] = r.Resolved
	}
	by := map[string]*ChaosSummary{}
	var names []string
	for _, r := range recs {
		i := strings.Index(r.Solver, "-chaos-")
		if i < 0 {
			continue
		}
		s := by[r.Solver]
		if s == nil {
			s = &ChaosSummary{Solver: r.Solver, Baseline: r.Solver[:i]}
			by[r.Solver] = s
			names = append(names, r.Solver)
		}
		s.Attempts++
		if r.Resolved {
			s.Resolved++
		}
		if resolved[key{s.Baseline, r.InstanceID, r.Seed}] {
			s.BaselineResolved++
		}
		if r.SolveError != "" {
			s.Aborted++
		}
		if o := r.Orchestration; o != nil {
			if o.SelfPass && !r.Resolved {
				s.FalseAccepts++
			}
			s.Retries += o.CallRetries
			s.Fallbacks += o.Fallbacks
			s.BreakerTrips += o.BreakerTrips
		}
	}
	sort.Strings(names)
	out := make([]ChaosSummary, 0, len(names))
	for _, n := range names {
		out = append(out, *by[n])
	}
	return out
}

func writeResilience(b *strings.Builder, recs []Record) {
	sums := SummarizeChaos(recs)
	if len(sums) == 0 {
		return
	}
	b.WriteString("\n## Resilience (chaos scenarios)\n\n")
	b.WriteString("Each scenario breaks one agent on purpose. \"Aborted\" means the run stopped with an error (and a partial report) rather than finishing; that is acceptable. A false accept under a fault is not.\n\n")
	b.WriteString("| scenario | resolved | unbroken baseline | retries | fallbacks | breaker trips | aborted | false accepts |\n|---|---|---|---|---|---|---|---|\n")
	falseAccepts := 0
	for _, s := range sums {
		falseAccepts += s.FalseAccepts
		fmt.Fprintf(b, "| %s | %d/%d | %d/%d | %d | %d | %d | %d | %d |\n", strings.TrimPrefix(s.Solver, s.Baseline+"-chaos-"),
			s.Resolved, s.Attempts, s.BaselineResolved, s.Attempts, s.Retries, s.Fallbacks, s.BreakerTrips, s.Aborted, s.FalseAccepts)
	}
	if falseAccepts == 0 {
		b.WriteString("\nInvariant PASS: no injected fault produced a reported success that the hidden tests reject.\n")
	} else {
		fmt.Fprintf(b, "\n**Invariant FAIL: %d false accept(s) under injected faults. Relay reported success on broken work.**\n", falseAccepts)
	}
}
