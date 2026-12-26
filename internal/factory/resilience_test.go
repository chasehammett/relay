package factory

import (
	"errors"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

// An agent station whose agent is down hands the call to the fallback
// resilience names, and the visit records who really did the work. Found by
// the multi-agent simulation (examples/sim, dead-with-fallback).
func TestAgentStationFallsBack(t *testing.T) {
	bp := config.Factory{Stages: []config.Stage{
		{Name: "spec", Kind: config.StageAgent, Agent: "dead"},
		{Name: "review", Kind: config.StageAgent, Agent: "dead", Pass: config.PassVerdict},
	}}
	dead := &scripted{answer: func(int, agent.Request) (string, error) {
		return "", &agent.HTTPError{Status: 503, Body: "down"}
	}}
	mid := &scripted{answer: func(int, agent.Request) (string, error) { return "", errors.New("also broken") }}
	good := &scripted{answer: func(_ int, req agent.Request) (string, error) {
		if strings.Contains(req.Role, "review") {
			return "Looks right.\n\nVERDICT: PASS", nil
		}
		return "the spec", nil
	}}
	r := newRig(t, bp, map[string]*scripted{"dead": dead, "mid": mid, "good": good})
	r.f.cfg.Resilience.Fallbacks = map[string]string{"dead": "mid", "mid": "good"}
	it, _ := r.f.Add("x", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Done {
		t.Fatalf("status %s: %s", got.Status, got.Reason)
	}
	for _, h := range got.History {
		if h.Agent != "good" {
			t.Errorf("%s was recorded as %q, want the agent that answered", h.Stage, h.Agent)
		}
		if h.CostUSD < 0.03-1e-9 {
			t.Errorf("%s cost %.2f: the failed attempts' cost is kept", h.Stage, h.CostUSD)
		}
	}
	var fellBack int
	for _, a := range r.f.Store.ActivityOf(it.ID) {
		if strings.Contains(a.Text, "falling back to") {
			fellBack++
		}
	}
	var retried int
	for _, a := range r.f.Store.ActivityOf(it.ID) {
		if strings.Contains(a.Text, "retrying in") {
			retried++
		}
	}
	if retried == 0 {
		t.Error("the 503s are retried before the fallback")
	}
	if fellBack != 4 {
		t.Errorf("%d fallback notes in the live activity, want 4 (two hops, two stations)", fellBack)
	}
}

// A fallback cycle is followed once round and then gives up. Retries are
// off here so the counts are each agent's tries per visit.
func TestFallbackCycleStops(t *testing.T) {
	bp := config.Factory{Stages: []config.Stage{{Name: "spec", Kind: config.StageAgent, Agent: "a"}}}
	fail := func(int, agent.Request) (string, error) { return "", errors.New("down") }
	a, b := &scripted{answer: fail}, &scripted{answer: fail}
	r := newRig(t, bp, map[string]*scripted{"a": a, "b": b})
	zero := 0
	r.f.cfg.Resilience.CallRetries = &zero
	r.f.cfg.Resilience.Fallbacks = map[string]string{"a": "b", "b": "a"}
	it, _ := r.f.Add("x", "")
	_ = r.idle(t)
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Failed {
		t.Fatalf("status %s", got.Status)
	}
	if len(a.prompts) != len(b.prompts) || len(a.prompts) != 3 {
		t.Errorf("a tried %d times, b %d: each visit tries each agent once", len(a.prompts), len(b.prompts))
	}
}

// A verdict station asks for the missing VERDICT line; others don't.
func TestRequireVerdict(t *testing.T) {
	if requireVerdict("Looks good.\n\nVERDICT: PASS") != "" || requireVerdict("") != "" {
		t.Error("an answer with a verdict, or none at all, needs no follow-up")
	}
	if !strings.Contains(requireVerdict("Looks good to me."), "VERDICT: PASS or VERDICT: FAIL") {
		t.Error("a review without a verdict is asked for one")
	}
}

// One 429 on an agent station is retried inside the visit, honouring the
// call retries; a 400 is not retried. Found by the simulation
// (flaky-provider): before, every transient error cost a station visit and
// a 5-10 s station backoff.
func TestAgentStationRetriesTransientErrors(t *testing.T) {
	bp := config.Factory{Stages: []config.Stage{
		{Name: "spec", Kind: config.StageAgent, Agent: "flaky"},
		{Name: "plan", Kind: config.StageAgent, Agent: "picky"},
	}}
	flaky := &scripted{answer: func(n int, _ agent.Request) (string, error) {
		if n == 1 {
			return "", &agent.HTTPError{Status: 429, Body: "slow down"}
		}
		return "the spec", nil
	}}
	picky := &scripted{answer: func(int, agent.Request) (string, error) {
		return "", &agent.HTTPError{Status: 400, Body: "bad request"}
	}}
	r := newRig(t, bp, map[string]*scripted{"flaky": flaky, "picky": picky})
	it, _ := r.f.Add("x", "")
	_ = r.idle(t)
	got, _ := r.f.Store.Get(it.ID)
	if got.History[0].Stage != "spec" || got.History[0].Result != "pass" || len(flaky.prompts) != 2 {
		t.Errorf("spec: %s after %d calls", got.History[0].Result, len(flaky.prompts))
	}
	if got.Status != Failed || len(picky.prompts) != 3 {
		t.Errorf("a 400 is not retried within a visit: %s after %d calls over 3 visits", got.Status, len(picky.prompts))
	}
}
