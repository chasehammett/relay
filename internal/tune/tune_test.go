package tune

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/eval"
)

// records builds solo results: resolved[i] says whether the agent solved
// instance i. cost is per attempt.
func records(agent string, cost float64, resolved []bool) []eval.Record {
	var out []eval.Record
	for i, ok := range resolved {
		r := eval.Record{InstanceID: fmt.Sprintf("i%02d", i), Solver: "solo-" + agent, Seed: 1, CostUSD: cost}
		r.Resolved = ok
		out = append(out, r)
	}
	return out
}

func pattern(n int, f func(i int) bool) []bool {
	out := make([]bool, n)
	for i := range out {
		out[i] = f(i)
	}
	return out
}

func TestSuggestPrefersCheapTiedWorkerAndStrongEscalation(t *testing.T) {
	const n = 40
	// claude solves 30, ergo 27 of those plus none else (tied, p > 0.05),
	// local solves 10 (clearly worse). ergo is far cheaper.
	claude := pattern(n, func(i int) bool { return i < 30 })
	ergo := pattern(n, func(i int) bool { return i < 27 })
	local := pattern(n, func(i int) bool { return i < 10 })
	var recs []eval.Record
	recs = append(recs, records("claude", 0.50, claude)...)
	recs = append(recs, records("ergo", 0.02, ergo)...)
	recs = append(recs, records("local", 0.00001, local)...)
	recs = append(recs, eval.Record{InstanceID: "i00", Solver: "relay"}) // not a baseline; ignored

	s, err := Suggest(recs, 20)
	if err != nil {
		t.Fatal(err)
	}
	if s.Strongest != "claude" || s.Worker != "ergo" || s.Escalation != "claude" || s.Rescued != 3 || s.WorkerMisses != 13 {
		t.Fatalf("%+v", s)
	}
	if s.Provisional {
		t.Error("40 pairs is enough")
	}
	for _, a := range s.Agents {
		if a.Agent == "local" && a.Tied {
			t.Errorf("local is significantly worse: %+v", a.VsBest)
		}
	}
	if strings.Join(s.Pool, ",") != "ergo,claude" || s.RotateOnRetry != true || s.Fallback != "claude" {
		t.Fatalf("pool %v rotate %v fallback %q", s.Pool, s.RotateOnRetry, s.Fallback)
	}
	out := Format(s)
	for _, want := range []string{"| claude | 30/40 | 75%", "worse (p=", "resolved 3 of the 13 tasks ergo missed", "ergo -> claude"} {
		if !strings.Contains(out, want) {
			t.Errorf("format missing %q:\n%s", want, out)
		}
	}
}

func TestSuggestSmallSampleIsProvisional(t *testing.T) {
	recs := append(records("a", 0.1, []bool{true, true, false}), records("b", 0.01, []bool{true, false, false})...)
	s, err := Suggest(recs, 20)
	if err != nil || !s.Provisional || s.Worker != "b" {
		t.Fatalf("%+v %v", s, err)
	}
	if !strings.Contains(Format(s), "provisional") {
		t.Error("a small sample should be called out")
	}
}

func TestSuggestNoEscalationWithoutRescues(t *testing.T) {
	// The cheap agent solves everything the strong one does.
	same := pattern(30, func(i int) bool { return i%2 == 0 })
	recs := append(records("strong", 1, same), records("cheap", 0.1, same)...)
	s, err := Suggest(recs, 20)
	if err != nil || s.Worker != "cheap" || s.Escalation != "" || s.RotateOnRetry {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestSuggestErrors(t *testing.T) {
	if _, err := Suggest(records("only", 1, []bool{true}), 1); err == nil || !strings.Contains(err.Error(), "at least two") {
		t.Fatalf("%v", err)
	}
	none := append(records("a", 1, []bool{false}), records("b", 1, []bool{false})...)
	if _, err := Suggest(none, 1); err == nil {
		t.Fatal("nothing resolved should be an error")
	}
}

func TestApplyKeepsTheRestOfTheConfig(t *testing.T) {
	raw := []byte(`{"agents":{"claude":{"type":"cli","command":["./c.sh","{prompt}"]},"ergo":{"type":"cli","command":["./e.sh","{prompt}"]}},
"roles":{"planner":"claude","worker":"claude","verifier":"claude"},"gates":[{"name":"test","command":["go","test","./..."]}],"custom":1}`)
	s := &Suggestion{Worker: "ergo", Escalation: "claude", Pool: []string{"ergo", "claude"}, RotateOnRetry: true, Fallback: "claude"}
	out, err := Apply(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	json.Unmarshal(out, &cfg)
	roles := cfg["roles"].(map[string]any)
	if roles["worker"] != "ergo" || roles["escalation"] != "claude" || roles["planner"] != "claude" {
		t.Fatalf("roles %v", roles)
	}
	if cfg["custom"] != float64(1) || cfg["agents"].(map[string]any)["ergo"].(map[string]any)["command"].([]any)[0] != "./e.sh" {
		t.Fatalf("other settings must survive untouched: %s", out)
	}
	if cfg["resilience"].(map[string]any)["fallbacks"].(map[string]any)["ergo"] != "claude" {
		t.Fatalf("fallbacks %s", out)
	}
	if _, err := Apply(raw, &Suggestion{Worker: "kimi"}); err == nil {
		t.Fatal("an agent the config does not define must be rejected")
	}
}
