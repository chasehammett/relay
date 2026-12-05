// Verifier stage: judge the merged result and turn findings into the next round's tasks.

package pipeline

import (
	"context"
	"fmt"

	"github.com/chasehammett/relay/internal/gates"
	"github.com/chasehammett/relay/internal/redact"
)

func (p *Pipeline) verify(ctx context.Context, round int, goal string, plan Plan, outs []Outcome, gateReport, diff string) (Verdict, error) {
	prompt := verifierPrompt(goal, plan, outs, gateReport, diffForReview(diff, 80000))
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		res, err := p.call(ctx, p.Verifier, "verifier", fmt.Sprintf("round%d", round), attempt, prompt, p.Repo.IntegDir)
		if err != nil {
			return Verdict{}, err
		}
		var v Verdict
		if err := decodeJSON(res.Output, &v); err == nil {
			if v.Pass {
				v.Issues = nil
			}
			return v, nil
		} else {
			lastErr = err
		}
		prompt += "\n\nYour previous reply was not valid JSON (" + lastErr.Error() + "). Reply with only the JSON."
	}
	return Verdict{}, fmt.Errorf("verifier output was not valid JSON: %w", lastErr)
}

// notLanded returns the tasks of a round that failed or were skipped.
func notLanded(outs []Outcome) []Outcome {
	var out []Outcome
	for _, o := range outs {
		if o.Status == StatusFailed || o.Status == StatusSkipped || o.Status == StatusOverwritten {
			out = append(out, o)
		}
	}
	return out
}

// fixTasks turns verifier issues (and gate failures it may not have itemised)
// into the next round's work. Fix tasks run sequentially: they usually touch
// the same code, so parallel merges would just conflict.
//
// At most maxFix tasks are created (0 means no cap); any further issues are
// appended to the last task's instructions rather than dropped.
func fixTasks(round int, v Verdict, gatesOK bool, gres []gates.Result, unlanded []Outcome, maxFix int) []Task {
	var out []Task
	prev := ""
	add := func(title, instr string) {
		if maxFix > 0 && len(out) >= maxFix {
			last := &out[len(out)-1]
			last.Instructions += "\n\nAlso: " + title + "\n" + instr
			return
		}
		id := fmt.Sprintf("r%d-fix%d", round, len(out)+1)
		t := Task{ID: id, Title: title, Instructions: instr,
			Acceptance: "The issue is resolved and all gates pass."}
		if prev != "" {
			t.DependsOn = []string{prev}
		}
		out = append(out, t)
		prev = id
	}
	for _, is := range v.Issues {
		add(is.Title, is.Instructions)
	}
	for _, o := range unlanded {
		instr := o.Task.Instructions + "\n\nAcceptance: " + o.Task.Acceptance
		if o.Error != "" {
			instr += "\n\nThe previous round could not land this task:\n" + o.Error
		}
		add("Retry: "+o.Task.Title, instr)
	}
	if !gatesOK && len(out) == 0 {
		add("Make the gates pass", "The merged result fails its checks:\n"+redact.String(gates.Report(gres)))
	}
	if len(out) == 0 { // verifier failed it without saying why
		add("Address verifier concerns", "The verifier rejected the change: "+v.Summary)
	}
	return out
}

// Issue is a problem the verifier found; it becomes a fix task next round.
type Issue struct {
	Title        string `json:"title"`
	Instructions string `json:"instructions"`
}

type Verdict struct {
	Pass    bool    `json:"pass"`
	Summary string  `json:"summary"`
	Issues  []Issue `json:"issues"`
}
