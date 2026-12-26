// Package factory runs work items through a blueprint of stages: the
// software factory on top of relay's pipeline.
//
//	item.go      work items, their statuses and history
//	store.go     items on disk under .relay/factory, plus the event log
//	foreman.go   the scheduler: WIP limits, rework loops, the andon stop
//	stages.go    what each stage kind does (agent, relay, gate, human)
//	playbook.go  stage instructions, from a skills repo or built in
//	stats.go     pass rate, time and cost per stage and per agent
package factory

import (
	"strings"
	"time"
)

// Item statuses.
const (
	Queued   = "queued"   // waiting for a slot in its current stage
	Running  = "running"  // a stage is working on it
	Waiting  = "waiting"  // a human stage needs an operator's decision
	Done     = "done"     // passed the last stage
	Failed   = "failed"   // a stage failed with nowhere to send it back to
	Canceled = "canceled" // stopped by an operator
)

// Item is one piece of work moving down the line: a feature, a bug, a chore.
type Item struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`

	Stage  string `json:"stage"`  // current stage name
	Status string `json:"status"` // see the constants above
	// Visits counts entries per stage; it picks the cascade agent and
	// enforces the rework limit.
	Visits map[string]int `json:"visits,omitempty"`
	// Feedback is what the last failing stage said, handed to the stage the
	// item was sent back to.
	Feedback string `json:"feedback,omitempty"`
	Reason   string `json:"reason,omitempty"` // why it failed or was canceled
	// NotBefore holds a queued item back after a station error, so a model
	// server that is restarting is not hit three times in one second.
	NotBefore time.Time `json:"not_before,omitempty"`

	// Issue is the tracker issue the item came from, and Change the pull or
	// merge request opened for it.
	Issue  *IssueRef `json:"issue,omitempty"`
	Change string    `json:"change,omitempty"`

	// Base is the commit the item started from; Branch is where its code is
	// (the latest integration branch of a relay stage), empty before any.
	Base   string   `json:"base,omitempty"`
	Branch string   `json:"branch,omitempty"`
	RunIDs []string `json:"run_ids,omitempty"`

	History []Step  `json:"history,omitempty"`
	CostUSD float64 `json:"cost_usd"`
}

// IssueRef points at a GitHub or GitLab issue.
type IssueRef struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// Step is one stage visit.
type Step struct {
	Stage    string    `json:"stage"`
	Visit    int       `json:"visit"` // 1-based
	Agent    string    `json:"agent,omitempty"`
	Harness  string    `json:"harness,omitempty"` // the agent loop: relay, claude-code, codex, cli
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitempty"`
	Result   string    `json:"result,omitempty"` // pass, fail, error, approved, rejected
	Summary  string    `json:"summary,omitempty"`
	Artifact string    `json:"artifact,omitempty"` // file name under the item's directory
	RunID    string    `json:"run_id,omitempty"`
	CostUSD  float64   `json:"cost_usd,omitempty"`
	Tokens   int64     `json:"tokens,omitempty"`
}

// Active reports whether the item still moves.
func (it *Item) Active() bool {
	return it.Status == Queued || it.Status == Running || it.Status == Waiting
}

// Artifacts returns the latest artifact of each stage, oldest stage first,
// so a stage's prompt can carry the documents earlier stations produced.
func (it *Item) Artifacts() []Step {
	latest := map[string]int{}
	var order []string
	for i, s := range it.History {
		if s.Artifact == "" || (s.Result != "pass" && s.Result != "approved") {
			continue
		}
		if _, ok := latest[s.Stage]; !ok {
			order = append(order, s.Stage)
		}
		latest[s.Stage] = i
	}
	out := make([]Step, 0, len(order))
	for _, st := range order {
		out = append(out, it.History[latest[st]])
	}
	return out
}

// slug makes a short, file-safe id fragment from a title.
func slug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if b.Len() >= 24 {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
