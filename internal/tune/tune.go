// Package tune turns eval results into routing advice. It reads how each
// agent did on its own (the solo-<agent> baselines from `relay eval`) and
// suggests who should be the worker, who should escalate, and which agents
// belong in a pool, with the numbers behind each choice.
//
// The rule is conservative: the default worker is the cheapest agent per
// resolved task that is not significantly worse than the strongest agent
// (exact McNemar test on the instances both attempted, p < 0.05). The
// strongest agent becomes the escalation when it rescues tasks the worker
// misses. With too few paired instances, every suggestion is marked as
// provisional, because "not significantly worse" means little on small samples.
package tune

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/chasehammett/relay/internal/eval"
)

// Alpha is the significance level for calling an agent worse than the best.
const Alpha = 0.05

// AgentStat is one agent's solo baseline.
type AgentStat struct {
	Agent           string
	Attempts        int
	Resolved        int
	Rate, Lo, Hi    float64
	CostPerResolved float64 // +Inf when nothing resolved
	VsBest          eval.Pairwise
	Tied            bool // not significantly worse than the strongest agent
}

// Suggestion is the advice, ready to apply to a config.
type Suggestion struct {
	Agents        []AgentStat // strongest first
	Strongest     string
	Worker        string
	Escalation    string // empty when escalating would not help
	Rescued       int    // tasks the worker missed and the escalation resolved
	WorkerMisses  int
	Pool          []string // empty unless two or more agents are tied
	RotateOnRetry bool
	Fallback      string // backup for the worker when it fails outright
	Provisional   bool   // fewer paired instances than asked for
	Notes         []string
}

// Suggest builds advice from eval records. minPairs is how many paired
// instances a comparison needs before the advice is considered settled.
func Suggest(recs []eval.Record, minPairs int) (*Suggestion, error) {
	var solo []eval.Record
	for _, r := range recs {
		if strings.HasPrefix(r.Solver, "solo-") {
			solo = append(solo, r)
		}
	}
	sums := eval.Summarize(solo)
	if len(sums) < 2 {
		return nil, fmt.Errorf("need solo baselines for at least two agents, found %d; run relay eval with -solver solo:<config>:<agent> for each", len(sums))
	}
	s := &Suggestion{}
	s.rank(solo, sums, minPairs)
	tied := s.tiedResolvers()
	if len(tied) == 0 {
		return nil, fmt.Errorf("no agent resolved any instance; there is nothing to tune from")
	}
	s.Worker = tied[0].Agent
	s.pickEscalation(solo)
	s.pickPool(solo, tied)
	if s.Provisional {
		s.Notes = append(s.Notes, fmt.Sprintf("some comparisons have fewer than %d paired instances; treat this as provisional and run more instances or seeds", minPairs))
	}
	s.Notes = append(s.Notes, "by_difficulty is not suggested: solo baselines carry no planner difficulty tags; compare relay variants with -ablate for that")
	return s, nil
}

// rank orders agents strongest first and compares each with the strongest.
func (s *Suggestion) rank(solo []eval.Record, sums []eval.SolverSummary, minPairs int) {
	for _, x := range sums {
		s.Agents = append(s.Agents, AgentStat{Agent: strings.TrimPrefix(x.Solver, "solo-"), Attempts: x.Attempts,
			Resolved: x.Resolved, Rate: x.Rate, Lo: x.Lo, Hi: x.Hi, CostPerResolved: x.CostPerResolved})
	}
	sort.Slice(s.Agents, func(i, j int) bool {
		a, b := s.Agents[i], s.Agents[j]
		if a.Rate != b.Rate {
			return a.Rate > b.Rate
		}
		if a.CostPerResolved != b.CostPerResolved {
			return a.CostPerResolved < b.CostPerResolved
		}
		return a.Agent < b.Agent
	})
	best := &s.Agents[0]
	s.Strongest = best.Agent
	best.Tied = true
	for i := 1; i < len(s.Agents); i++ {
		a := &s.Agents[i]
		a.VsBest = eval.Compare(solo, "solo-"+best.Agent, "solo-"+a.Agent)
		a.Tied = a.VsBest.P >= Alpha
		if a.VsBest.Pairs < minPairs {
			s.Provisional = true
		}
	}
}

// tiedResolvers are the agents not significantly worse than the strongest
// that resolved something, cheapest per resolved task first.
func (s *Suggestion) tiedResolvers() []AgentStat {
	var tied []AgentStat
	for _, a := range s.Agents {
		if a.Tied && !math.IsInf(a.CostPerResolved, 1) {
			tied = append(tied, a)
		}
	}
	sort.SliceStable(tied, func(i, j int) bool { return tied[i].CostPerResolved < tied[j].CostPerResolved })
	return tied
}

// pickEscalation makes the strongest agent the escalation when it rescues
// tasks the worker misses.
func (s *Suggestion) pickEscalation(solo []eval.Record) {
	if s.Worker == s.Strongest {
		return
	}
	pw := eval.Compare(solo, "solo-"+s.Worker, "solo-"+s.Strongest)
	s.Rescued, s.WorkerMisses = pw.OnlyB, pw.OnlyB+pw.Neither
	if s.Rescued > 0 {
		s.Escalation = s.Strongest
		return
	}
	s.Notes = append(s.Notes, fmt.Sprintf("%s never resolved a task %s missed, so escalation is not suggested", s.Strongest, s.Worker))
}

// pickPool pools the tied agents, cheapest first. Rotation pays off when one
// pool member solves what another misses. The next-best choice is the
// worker's fallback, so a dead worker does not stop the run.
func (s *Suggestion) pickPool(solo []eval.Record, tied []AgentStat) {
	if len(tied) >= 2 {
		for _, a := range tied {
			s.Pool = append(s.Pool, a.Agent)
		}
		for _, a := range tied[1:] {
			if eval.Compare(solo, "solo-"+s.Worker, "solo-"+a.Agent).OnlyB > 0 {
				s.RotateOnRetry = true
			}
		}
	}
	switch {
	case len(tied) >= 2:
		s.Fallback = tied[1].Agent
	case s.Escalation != "":
		s.Fallback = s.Escalation
	}
}
