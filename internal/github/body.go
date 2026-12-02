package github

import (
	"fmt"
	"strings"

	"github.com/chasehammett/relay/internal/pipeline"
)

// Title is the pull request title for a run.
func Title(rep *pipeline.Report) string {
	goal := strings.TrimSpace(rep.Goal)
	if i := strings.IndexByte(goal, '\n'); i >= 0 {
		goal = goal[:i]
	}
	if len(goal) > 72 {
		goal = goal[:69] + "..."
	}
	return goal
}

// Body summarises a run for reviewers: what was asked, whether relay's
// checks passed, what each task did, and how to dig deeper.
func Body(rep *pipeline.Report) string {
	var b strings.Builder
	status := "passed"
	if !rep.Passed {
		status = "**did not pass**; opened as a draft for review"
	}
	fmt.Fprintf(&b, "## Goal\n\n%s\n\n", strings.TrimSpace(rep.Goal))
	fmt.Fprintf(&b, "## Result\n\nThe relay run %s: gates on the merged result %s", status, passFail(rep.GatesPassed))
	if rep.Verdict.Summary != "" {
		fmt.Fprintf(&b, "; verifier: %s", rep.Verdict.Summary)
	}
	b.WriteString(".\n\n")
	if len(rep.Verdict.Issues) > 0 {
		b.WriteString("Open issues from the verifier:\n\n")
		for _, is := range rep.Verdict.Issues {
			fmt.Fprintf(&b, "- %s\n", is.Title)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Tasks\n\n| round | task | status | attempts | done by |\n|---|---|---|---|---|\n")
	for _, o := range rep.Outcomes {
		by := o.Agent
		if o.Escalated {
			by += " (escalated)"
		}
		fmt.Fprintf(&b, "| %d | %s: %s | %s | %d | %s |\n", o.Round, o.Task.ID, cell(o.Task.Title), o.Status, o.Attempts, by)
	}
	r := rep.Resilience
	fmt.Fprintf(&b, "\nRounds: %d. Retries: %d, fallbacks: %d, breaker trips: %d. Metered cost: $%.4f.\n",
		rep.Rounds, r.CallRetries, r.Fallbacks, r.BreakerTrips, rep.CostUSD)
	fmt.Fprintf(&b, "\nRun `relay view %s` for the full timeline.\n", rep.RunID)
	return b.String()
}

func passFail(ok bool) string {
	if ok {
		return "passed"
	}
	return "failed"
}

// cell keeps a value from breaking a markdown table row.
func cell(s string) string {
	return strings.NewReplacer("|", "\\|", "\n", " ").Replace(s)
}
