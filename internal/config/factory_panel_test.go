package config

import (
	"strings"
	"testing"
)

func TestPanelValidation(t *testing.T) {
	base := func(st Stage) *Config {
		return &Config{
			Agents:   map[string]AgentSpec{"a": {Type: "cli", Command: []string{"true"}}, "b": {Type: "cli", Command: []string{"true"}}},
			Roles:    Roles{Planner: "a", Worker: "a", Verifier: "a"},
			Parallel: 1, MaxAttempts: 1, MaxRounds: 1, MaxTasks: 1, MaxFixTasks: 1,
			Factory: &Factory{Stages: []Stage{{Name: "build", Kind: StageRelay}, st}},
		}
	}
	bad := map[string]Stage{
		"one panelist":        {Name: "r", Kind: StageAgent, Panel: []string{"a"}},
		"panel and agent":     {Name: "r", Kind: StageAgent, Agent: "a", Panel: []string{"a", "b"}},
		"panel on a gate":     {Name: "r", Kind: StageGate, Run: "true", Panel: []string{"a", "b"}},
		"panel output":        {Name: "r", Kind: StageAgent, Panel: []string{"a", "b"}, Pass: PassOutput},
		"unknown quorum":      {Name: "r", Kind: StageAgent, Panel: []string{"a", "b"}, Quorum: "most"},
		"quorum alone":        {Name: "r", Kind: StageAgent, Agent: "a", Quorum: QuorumAll},
		"duplicate panelist":  {Name: "r", Kind: StageAgent, Panel: []string{"a", "a"}},
		"unknown panel agent": {Name: "r", Kind: StageAgent, Panel: []string{"a", "zz"}},
	}
	for name, st := range bad {
		if err := base(st).Validate(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	ok := Stage{Name: "r", Kind: StageAgent, Panel: []string{"a", "b"}, Quorum: QuorumMajority, OnFail: "build"}
	if err := base(ok).Validate(); err != nil {
		t.Fatal(err)
	}
	if ok.PassRule() != PassVerdict {
		t.Error("a panel always judges by verdict")
	}
	for _, tc := range []struct {
		q          string
		pass, fail int
		want       bool
	}{{"", 2, 0, true}, {"", 2, 1, false}, {QuorumMajority, 2, 1, true}, {QuorumMajority, 1, 1, false}, {QuorumAny, 1, 2, true}, {"", 0, 0, false}} {
		if got := (Stage{Quorum: tc.q}).Decide(tc.pass, tc.fail); got != tc.want {
			t.Errorf("quorum %q %d/%d: %v", tc.q, tc.pass, tc.fail, got)
		}
	}
	if !strings.Contains(base(ok).Factory.Mermaid(), "panel: a, b (majority)") {
		t.Error("the graph should name the panel")
	}
}
