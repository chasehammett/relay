package pipeline

import (
	"fmt"
	"strings"
)

func plannerPrompt(goal, files string) string {
	return fmt.Sprintf(`You are the PLANNER in a multi-agent coding pipeline. Do not edit any files.

Break the goal into small, independent tasks that a cheaper coding agent can finish one at a time.
Each task must be verifiable by the project's build and tests, touch as few files as possible,
and avoid editing the same files as another task in the same dependency layer (parallel tasks are merged with git).
Use depends_on only when a task truly needs another task's code first.

GOAL:
%s

TRACKED FILES:
%s

Reply with ONLY this JSON, no prose:
{"summary": "one sentence", "tasks": [{"id": "t1", "title": "...", "instructions": "precise steps, file paths, function names", "acceptance": "how to tell it is done", "depends_on": [], "difficulty": "easy"}]}
Task ids must be short and contain no spaces or slashes.
difficulty is easy, medium or hard. Use hard for tasks with subtle logic, concurrency, security, or changes that span several modules.`, goal, files)
}

func workerPrompt(goal string, t Task, feedback string, attempt int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are a WORKER in a multi-agent coding pipeline. Implement exactly this task in the current checkout, nothing more.\n\n")
	fmt.Fprintf(&b, "OVERALL GOAL (context only):\n%s\n\n", goal)
	fmt.Fprintf(&b, "TASK %s: %s\n\nINSTRUCTIONS:\n%s\n\nDONE WHEN:\n%s\n", t.ID, t.Title, t.Instructions, t.Acceptance)
	if feedback != "" {
		fmt.Fprintf(&b, "\nATTEMPT %d. The checkout still contains the previous attempt's changes. It failed with:\n%s\nFix the cause, do not delete or weaken tests to pass.\n", attempt, feedback)
	}
	b.WriteString("\nDo not commit; the pipeline commits for you. Finish with a two-line summary of what you changed.")
	return b.String()
}

func verifierPrompt(goal string, plan Plan, outcomes []Outcome, gateReport, diff string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the VERIFIER in a multi-agent coding pipeline. Do not edit any files.\n")
	fmt.Fprintf(&b, "Judge whether the combined change fully and correctly achieves the goal. Check for bugs, missing pieces, tests that were weakened, and changes outside scope.\n\n")
	fmt.Fprintf(&b, "GOAL:\n%s\n\nPLAN: %s\n", goal, plan.Summary)
	for _, o := range outcomes {
		fmt.Fprintf(&b, "- %s %q: %s", o.Task.ID, o.Task.Title, o.Status)
		if o.Error != "" {
			fmt.Fprintf(&b, " (%s)", firstLine(o.Error))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "\nGATES ON THE MERGED RESULT:\n%s\n", gateReport)
	fmt.Fprintf(&b, "\nDIFF FROM BASE:\n```diff\n%s\n```\n", diff)
	b.WriteString(`
Reply with ONLY this JSON, no prose:
{"pass": true or false, "summary": "one or two sentences", "issues": [{"title": "...", "instructions": "precise fix a worker can follow"}]}
pass must be false if any gate failed or the goal is not fully met. issues must be empty when pass is true.`)
	return b.String()
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("\n...[truncated %d bytes]", len(s)-n)
}
