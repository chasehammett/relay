package bench

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func mineFixture(t *testing.T) (*fixture, []Instance, []Rejection) {
	t.Helper()
	f := newFixture(t)
	insts, rej, err := Mine(context.Background(), MineOptions{Repo: f.dir, Runs: 2})
	if err != nil {
		t.Fatal(err)
	}
	return f, insts, rej
}

func TestMine(t *testing.T) {
	f, insts, rej := mineFixture(t)
	if len(insts) != 2 {
		t.Fatalf("want 2 instances, got %d: %+v\nrejections %+v", len(insts), insts, rej)
	}
	feat, fix := insts[0], insts[1]

	if feat.FixCommit != f.commits["c1"] || feat.BaseCommit != f.commits["c0"] {
		t.Errorf("feature commits wrong: %+v", feat)
	}
	if !reflect.DeepEqual(feat.FailToPass, []string{"example.com/calc::TestMax"}) {
		t.Errorf("feature F2P %v (TestFlaky must be excluded)", feat.FailToPass)
	}
	// TestAdd/TestClamp were absent pre-fix only because TestMax broke compilation.
	wantP2P := []string{"example.com/calc/util::TestDouble", "example.com/calc::TestAdd", "example.com/calc::TestClamp"}
	if !reflect.DeepEqual(feat.PassToPass, wantP2P) {
		t.Errorf("feature P2P %v", feat.PassToPass)
	}
	if feat.ProblemStatement != "feat: add Max" || feat.StatementSource != "subject" {
		t.Errorf("statement should be the subject only, got %q", feat.ProblemStatement)
	}
	if strings.Contains(feat.Patch, "_test.go") || !strings.Contains(feat.TestPatch, "TestMax") {
		t.Error("gold patch and test patch are not split correctly")
	}

	if !reflect.DeepEqual(fix.FailToPass, []string{"example.com/calc::TestClamp"}) {
		t.Errorf("bugfix F2P %v", fix.FailToPass)
	}
	for _, p := range fix.PassToPass {
		if strings.Contains(p, "TestFlaky") {
			t.Errorf("flaky test leaked into P2P: %v", fix.PassToPass)
		}
	}

	reasons := map[string]string{}
	for _, r := range rej {
		reasons[r.Commit] = r.Reason
	}
	for role, want := range map[string]string{"c2": "no test changes", "c4": "no code changes", "c5": "no test fails before the fix"} {
		if !strings.Contains(reasons[f.commits[role]], want) {
			t.Errorf("%s rejection = %q, want %q", role, reasons[f.commits[role]], want)
		}
	}

	// Since filters by commit date; everything here is newer than 2001.
	insts2, _, _ := Mine(context.Background(), MineOptions{Repo: f.dir, Since: "2001-01-01", Max: 1})
	if len(insts2) != 1 {
		t.Errorf("Max=1 returned %d", len(insts2))
	}
}

func TestStatementModes(t *testing.T) {
	msg := "fix(Clamp): x\n\nbody explains the fix\n\nCo-authored-by: A <a@b>"
	if s := statement(msg, "subject"); s != "fix(Clamp): x" {
		t.Error(s)
	}
	if s := statement(msg, "message"); strings.Contains(s, "Co-authored") || !strings.Contains(s, "body") {
		t.Error(s)
	}
}
