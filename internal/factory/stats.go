package factory

import (
	"sort"
	"strings"
	"time"
)

// StageStats summarises one stage, or one agent within a stage.
type StageStats struct {
	Stage   string `json:"stage"`
	Agent   string `json:"agent,omitempty"`
	Harness string `json:"harness,omitempty"`
	Visits  int    `json:"visits"`
	Passed  int    `json:"passed"`
	Failed  int    `json:"failed"`
	Errors  int    `json:"errors"`
	// SentBack counts passes a later station rejected, sending the item back
	// here: the work looked done and was not. A cheap model with a high pass
	// rate and many sent back is not as good as it looks.
	SentBack int           `json:"sent_back"`
	PassRate float64       `json:"pass_rate"` // passed / (passed + failed); errors excluded
	AvgTime  time.Duration `json:"avg_ns"`
	CostUSD  float64       `json:"cost_usd"`
	Tokens   int64         `json:"tokens"`
	InStage  int           `json:"in_stage"` // items there now (queued, running or waiting)
}

// Stats is the line's scoreboard: per stage, per stage and agent, and the
// numbers that say whether the factory pays: lead time and cost per item
// that reached the end.
type Stats struct {
	Stages        []StageStats  `json:"stages"`
	ByAgent       []StageStats  `json:"by_agent"`
	Done          int           `json:"done"`
	Failed        int           `json:"failed"`
	Active        int           `json:"active"`
	AvgLeadTime   time.Duration `json:"avg_lead_ns"`
	CostPerDone   float64       `json:"cost_per_done_usd"`
	TotalCostUSD  float64       `json:"total_cost_usd"`
	FirstPassRate float64       `json:"first_pass_rate"` // done items that never went back for rework
}

// Compute builds the scoreboard from items, keeping stages in blueprint order.
func Compute(items []*Item, stages []string) Stats {
	var st Stats
	per := map[string]*StageStats{}
	perAgent := map[[2]string]*StageStats{}
	var lead time.Duration
	clean := 0
	for _, it := range items {
		st.TotalCostUSD += it.CostUSD
		switch it.Status {
		case Done:
			st.Done++
			lead += it.Updated.Sub(it.Created)
			if !reworked(it) {
				clean++
			}
		case Failed:
			st.Failed++
		case Queued, Running, Waiting:
			st.Active++
			stageEntry(per, it.Stage).InStage++
		}
		sent := sentBack(it)
		for i, h := range it.History {
			if h.Ended.IsZero() {
				continue
			}
			k := [2]string{h.Stage, h.Agent}
			a, ok := perAgent[k]
			if !ok {
				a = &StageStats{Stage: h.Stage, Agent: h.Agent, Harness: h.Harness}
				perAgent[k] = a
			}
			stageEntry(per, h.Stage).add(h, sent[i])
			a.add(h, sent[i])
		}
	}
	for _, s := range stages {
		stageEntry(per, s)
	}
	for _, s := range per {
		s.finish()
		st.Stages = append(st.Stages, *s)
	}
	for _, a := range perAgent {
		a.finish()
		st.ByAgent = append(st.ByAgent, *a)
	}
	sortStats(st.Stages, st.ByAgent, stages)
	if st.Done > 0 {
		st.AvgLeadTime = lead / time.Duration(st.Done)
		st.CostPerDone = st.TotalCostUSD / float64(st.Done)
		st.FirstPassRate = float64(clean) / float64(st.Done)
	}
	return st
}

func stageEntry(m map[string]*StageStats, k string) *StageStats {
	if s, ok := m[k]; ok {
		return s
	}
	s := &StageStats{Stage: k}
	m[k] = s
	return s
}

func (x *StageStats) add(h Step, sent bool) {
	x.Visits++
	x.CostUSD += h.CostUSD
	x.Tokens += h.Tokens
	x.AvgTime += h.Ended.Sub(h.Started)
	if sent {
		x.SentBack++
	}
	switch base(h.Result) {
	case "pass", "approved":
		x.Passed++
	case "fail", "rejected":
		x.Failed++
	case "error":
		x.Errors++
	}
}

func (x *StageStats) finish() {
	if x.Visits > 0 {
		x.AvgTime /= time.Duration(x.Visits)
	}
	if d := x.Passed + x.Failed; d > 0 {
		x.PassRate = float64(x.Passed) / float64(d)
	}
}

func isFail(r string) bool { r = base(r); return r == "fail" || r == "rejected" }
func isPass(r string) bool { r = base(r); return r == "pass" || r == "approved" }

// reworked reports whether an item was ever sent back.
func reworked(it *Item) bool {
	for _, h := range it.History {
		if isFail(h.Result) {
			return true
		}
	}
	return false
}

// sentBack marks the history steps whose pass a later station overturned:
// after a failure, the next step is the stage the item went back to, and
// that stage's last pass before the failure did not hold.
func sentBack(it *Item) map[int]bool {
	out := map[int]bool{}
	for i, h := range it.History {
		if !isFail(h.Result) || i+1 >= len(it.History) {
			continue
		}
		target := it.History[i+1].Stage
		for k := i - 1; k >= 0; k-- {
			if it.History[k].Stage == target {
				if isPass(it.History[k].Result) {
					out[k] = true
				}
				break
			}
		}
	}
	return out
}

func sortStats(stages, byAgent []StageStats, order []string) {
	rank := map[string]int{}
	for i, s := range order {
		rank[s] = i
	}
	r := func(name string) int {
		if i, ok := rank[name]; ok {
			return i
		}
		return len(rank)
	}
	less := func(a, b StageStats) bool {
		if ra, rb := r(a.Stage), r(b.Stage); ra != rb {
			return ra < rb
		}
		if a.Stage != b.Stage {
			return a.Stage < b.Stage
		}
		return a.Agent < b.Agent
	}
	sort.Slice(stages, func(i, j int) bool { return less(stages[i], stages[j]) })
	sort.Slice(byAgent, func(i, j int) bool { return less(byAgent[i], byAgent[j]) })
}

// base drops the "-retried" suffix Retry adds.
func base(result string) string { return strings.TrimSuffix(result, "-retried") }
