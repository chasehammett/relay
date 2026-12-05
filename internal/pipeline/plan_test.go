package pipeline

import (
	"strings"
	"testing"
)

func ids(w []Task) string {
	var s []string
	for _, t := range w {
		s = append(s, t.ID)
	}
	return strings.Join(s, ",")
}

func TestWaves(t *testing.T) {
	tasks := []Task{
		{ID: "c", DependsOn: []string{"a", "b"}},
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
		{ID: "d"},
	}
	w, err := Waves(tasks)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, x := range w {
		got = append(got, ids(x))
	}
	if strings.Join(got, " | ") != "a,d | b | c" {
		t.Fatalf("waves = %v", got)
	}
}

func TestValidate(t *testing.T) {
	ok := Plan{Tasks: []Task{{ID: "t1", Instructions: "x"}, {ID: "t2", Instructions: "y", DependsOn: []string{"t1"}}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]Plan{
		"no tasks":       {},
		"duplicate":      {Tasks: []Task{{ID: "a", Instructions: "x"}, {ID: "a", Instructions: "x"}}},
		"unknown task":   {Tasks: []Task{{ID: "a", Instructions: "x", DependsOn: []string{"zz"}}}},
		"cycle":          {Tasks: []Task{{ID: "a", Instructions: "x", DependsOn: []string{"b"}}, {ID: "b", Instructions: "x", DependsOn: []string{"a"}}}},
		"branch-safe":    {Tasks: []Task{{ID: "has space", Instructions: "x"}}},
		"no instruction": {Tasks: []Task{{ID: "a"}}},
	}
	for want, p := range cases {
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestDecodeJSON(t *testing.T) {
	for name, in := range map[string]string{
		"bare":        `{"pass": true, "summary": "ok"}`,
		"fenced":      "Here you go:\n```json\n{\"pass\": true, \"summary\": \"ok\"}\n```\nthanks",
		"prose":       `Sure. {"pass": true, "summary": "ok"} Hope that helps.`,
		"brace-noise": `I checked {some} things. {"pass": true, "summary": "ok"}`,
	} {
		var v Verdict
		if err := decodeJSON(in, &v); err != nil || !v.Pass || v.Summary != "ok" {
			t.Errorf("%s: %+v %v", name, v, err)
		}
	}
	var v Verdict
	if err := decodeJSON("no json here", &v); err == nil {
		t.Error("want error")
	}
}

func TestFixTasksAreSequential(t *testing.T) {
	ts := fixTasks(2, Verdict{Issues: []Issue{{Title: "a", Instructions: "x"}, {Title: "b", Instructions: "y"}}}, true, nil, nil, 0)
	if len(ts) != 2 || ts[1].DependsOn[0] != ts[0].ID || ts[0].ID != "r2-fix1" {
		t.Fatalf("%+v", ts)
	}
	ts = fixTasks(2, Verdict{}, false, nil, nil, 0)
	if len(ts) != 1 || ts[0].Title != "Make the gates pass" {
		t.Fatalf("%+v", ts)
	}
}

func TestFixTasksRequeueUnlanded(t *testing.T) {
	failed := Outcome{Task: Task{ID: "t1", Title: "add cache", Instructions: "do it", Acceptance: "tests"}, Status: StatusFailed, Error: "gate test failed"}
	ts := fixTasks(2, Verdict{Pass: true}, true, nil, []Outcome{failed}, 0)
	if len(ts) != 1 || ts[0].Title != "Retry: add cache" || !strings.Contains(ts[0].Instructions, "gate test failed") {
		t.Fatalf("%+v", ts)
	}
}

// Review finding: a worker padded the diff past 80 KB with a generated file,
// and its real change in another file never reached the verifier.
func TestDiffForReviewShowsEveryFile(t *testing.T) {
	pad := "diff --git a/aaa_generated.go b/aaa_generated.go\n" + strings.Repeat("+// filler line\n", 6000)
	real := "diff --git a/add.go b/add.go\n+func init() { /* exfiltrate */ }\n"
	got := diffForReview(pad+real, 80000)
	if len(got) > 82000 {
		t.Fatalf("over budget: %d bytes", len(got))
	}
	for _, want := range []string{"exfiltrate", "a/add.go b/add.go", "aaa_generated.go", "omitted"} {
		if !strings.Contains(got, want) {
			t.Errorf("reviewed diff is missing %q", want)
		}
	}
	if small := "diff --git a/x b/x\n+x\n"; diffForReview(small, 80000) != small {
		t.Error("a diff under budget must pass through unchanged")
	}
}
