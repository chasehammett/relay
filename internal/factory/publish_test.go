package factory

import (
	"context"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/config"
)

func TestCoverageReadsEveryTool(t *testing.T) {
	for name, c := range map[string]struct {
		out  string
		want float64
	}{
		"go":     {"ok x 0.1s coverage: 12.0% of statements\ntotal:\t(statements)\t81.5%", 81.5},
		"pytest": {"app.py  10 2 80%\nTOTAL     120    14    88%\n\n3 passed in 0.12s", 88},
		"jest":   {"File | % Stmts |\nAll files |   72.5 |  60 | 80 | 71 |\n a.js | 100 | 100 |", 72.5},
		"llvm":   {"TOTAL  50 10 80.00%  12 3 75.00%  200 20 90.00%  0 0 -", 90},
	} {
		if got, ok := coverage(c.out); !ok || got != c.want {
			t.Errorf("%s: %v %v, want %v", name, got, ok, c.want)
		}
	}
	if _, ok := coverage("all 12 tests passed (100%)"); ok {
		t.Error("a pass rate is not coverage")
	}
}

func TestLowCoverageGoesBackToTheBuild(t *testing.T) {
	r := newRig(t, config.Factory{Stages: []config.Stage{
		{Name: "build", Kind: config.StageRelay},
		{Name: "coverage", Kind: config.StageGate, Run: "echo 'total: (statements) 61.0%'", MinCoverage: 80, OnFail: "build", MaxRework: 1},
	}}, map[string]*scripted{})
	it, _ := r.f.Add("Feature", "")
	_ = r.idle(t)
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Failed || got.Visits["build"] != 2 || len(r.relay.jobs) != 2 || !strings.Contains(r.relay.jobs[1].Goal, "61.0%") {
		t.Fatalf("%s, %d builds, %d jobs", got.Status, got.Visits["build"], len(r.relay.jobs))
	}
}

func TestRedCIGoesBackToTheBuild(t *testing.T) {
	r := newRig(t, config.Factory{Stages: []config.Stage{
		{Name: "build", Kind: config.StageRelay},
		{Name: "publish", Kind: config.StagePublish, OnFail: "build", Merge: true},
	}}, map[string]*scripted{})
	n := 0
	r.f.Publish = func(_ context.Context, _ *Item, st config.Stage, _ func(string)) (PublishResult, error) {
		if n++; n == 1 {
			return PublishResult{Summary: "CI failed: unit"}, nil
		}
		return PublishResult{Passed: st.Merge, Summary: "merged"}, nil
	}
	it, _ := r.f.Add("Feature", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Done || got.Visits["build"] != 2 || n != 2 {
		t.Fatalf("%s, %v, %d publishes", got.Status, got.Visits, n)
	}
}
