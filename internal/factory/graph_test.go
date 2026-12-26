package factory

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
)

var wikiRE = regexp.MustCompile(`\[\[([^\]|#]+)(?:[#|][^\]]*)?\]\]`)

func panelLine(quorum string) config.Factory {
	return config.Factory{Stages: []config.Stage{
		{Name: "build", Kind: config.StageRelay},
		{Name: "review", Kind: config.StageAgent, Panel: []string{"a", "b", "c"}, Quorum: quorum, OnFail: "build", MaxRework: 1},
	}}
}

// Three reviewers, one says FAIL: quorum "all" sends the item back with
// that reviewer's points; "majority" ships it. Every panelist runs in its
// own checkout, and the stage records the tally.
func TestPanelQuorum(t *testing.T) {
	for _, tc := range []struct {
		quorum string
		want   string
		builds int
	}{{"", Done, 2}, {config.QuorumMajority, Done, 1}} {
		t.Run("quorum="+tc.quorum, func(t *testing.T) {
			pass := answers("Fine.\nVERDICT: PASS")
			strict := answers("- The handler ignores the error from Close.\nVERDICT: FAIL", "Fixed.\nVERDICT: PASS")
			r := newRig(t, panelLine(tc.quorum), map[string]*scripted{"a": pass, "b": strict, "c": answers("Ok.\nVERDICT: PASS")})
			it, _ := r.f.Add("Panel", "")
			if err := r.idle(t); err != nil {
				t.Fatal(err)
			}
			got, _ := r.f.Store.Get(it.ID)
			if got.Status != tc.want || len(r.relay.jobs) != tc.builds {
				t.Fatalf("%s after %d builds: %s", got.Status, len(r.relay.jobs), got.Reason)
			}
			first := got.History[1]
			if first.Agent != "panel: a, b, c" || first.Harness != "panel" {
				t.Errorf("the step should name the panel: %+v", first)
			}
			art, _ := r.f.Store.ReadArtifact(it.ID, first.Artifact)
			if !strings.Contains(art, "2 pass, 1 fail, 0 error") || !strings.Contains(art, "## b: FAIL") {
				t.Errorf("the artifact should hold every review and the tally:\n%s", art)
			}
			if tc.quorum == "" && !strings.Contains(r.relay.jobs[1].Goal, "ignores the error from Close") {
				t.Errorf("the rework build should get the failing reviewer's points:\n%s", r.relay.jobs[1].Goal)
			}
			if first.CostUSD < 0.029 {
				t.Errorf("the panel's cost should be every panelist's: %v", first.CostUSD)
			}
		})
	}
}

// With quorum "all", a panelist that keeps erroring through its call
// retries makes the visit an error, so the station is retried rather than
// passed on two reviews out of three. (One error is absorbed by the call
// retries inside the visit.)
func TestPanelErrorIsRetriedNotPassed(t *testing.T) {
	pass := answers("Fine.\nVERDICT: PASS")
	flaky := &scripted{answer: func(n int, _ agent.Request) (string, error) {
		if n <= 3 { // the first call and its two retries
			return "", errors.New("model server restarting")
		}
		return "Fine.\nVERDICT: PASS", nil
	}}
	r := newRig(t, panelLine(""), map[string]*scripted{"a": pass, "b": flaky, "c": answers("Ok.\nVERDICT: PASS")})
	it, _ := r.f.Add("Flaky", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	got, _ := r.f.Store.Get(it.ID)
	if got.Status != Done || got.History[1].Result != "error" || got.History[2].Result != "pass" {
		var res []string
		for _, h := range got.History {
			res = append(res, h.Stage+":"+h.Result)
		}
		t.Fatalf("%s %v", got.Status, res)
	}
}

// A rework records its reasons; the next item's build at that station
// reads them, and the vault's LESSONS.md lists them.
func TestLessonsReachTheNextItem(t *testing.T) {
	bp := config.Factory{Lessons: true, WIP: 1, Stages: []config.Stage{
		{Name: "build", Kind: config.StageRelay},
		{Name: "review", Kind: config.StageAgent, Agent: "big", Pass: config.PassVerdict, OnFail: "build"},
	}}
	big := answers("# Review\n\n1. **Missing a test for the empty input.**\n- Logs the API key.\n\nVERDICT: FAIL",
		"Good.\nVERDICT: PASS", "Good.\nVERDICT: PASS")
	r := newRig(t, bp, map[string]*scripted{"big": big})
	first, _ := r.f.Add("First", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	second, _ := r.f.Add("Second", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	lessons := r.f.Store.AllLessons()
	if len(lessons) != 1 || lessons[0].Item != first.ID || lessons[0].From != "review" || lessons[0].To != "build" ||
		strings.Join(lessons[0].Points, "|") != "Missing a test for the empty input.|Logs the API key." {
		t.Fatalf("lessons: %+v", lessons)
	}
	var secondGoal string
	for _, j := range r.relay.jobs {
		if j.Item.ID == second.ID {
			secondGoal = j.Goal
		}
	}
	if !strings.Contains(secondGoal, "Missing a test for the empty input. (from review)") {
		t.Errorf("the second item's build should read the lesson:\n%s", secondGoal)
	}
	md, err := os.ReadFile(filepath.Join(r.f.VaultDir(), "LESSONS.md"))
	if err != nil || !strings.Contains(string(md), "Logs the API key.") || !strings.Contains(string(md), "[["+first.ID+"]]") {
		t.Errorf("LESSONS.md: %v\n%s", err, md)
	}
}

func TestLessonPoints(t *testing.T) {
	cases := map[string][]string{
		"## Review\nThe build breaks on Windows.\nVERDICT: FAIL":           {"The build breaks on Windows."},
		"From review (failure 1 of 2 allowed):\n\n* `Close` error dropped": {"Close` error dropped"},
		"Panel 1 pass.\n\n### b\n\n- one\n- two":                           {"one", "two"},
		"VERDICT: FAIL":                                                    nil,
	}
	for in, want := range cases {
		if got := lessonPoints(in); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("é", 150)
	if p := lessonPoints("- " + long); len(p) != 1 || len(p[0]) > 204 || !strings.HasSuffix(p[0], "…") {
		t.Errorf("long points are clipped on a rune boundary: %q", p)
	}
}

// The vault is an ICM workspace an agent can walk cold: an AGENTS.md entry,
// a catalog per folder, stations numbered in order, and each item's
// documents numbered in the order they were made, linked with wikilinks.
func TestVaultIsAWalkableWorkspace(t *testing.T) {
	small := answers("# Brief\nSmallest version: a greeting.")
	big := answers("Not yet.\nVERDICT: FAIL", "Every criterion met.\nVERDICT: PASS")
	r := newRig(t, zstackLine(), map[string]*scripted{"small": small, "big": big})
	it, _ := r.f.Add("Say hello", "A greeting | with a pipe")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	v := r.f.VaultDir()
	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(v, rel))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		return string(b)
	}
	for _, want := range []string{"[[line]]", "[[items]]", "[[agents]]", "[[LESSONS]]"} {
		if !strings.Contains(read("AGENTS.md"), want) {
			t.Errorf("AGENTS.md should link %s", want)
		}
	}
	line := read("line/line.md")
	if !strings.Contains(line, "1. [[01-office-hours]] (agent)") || !strings.Contains(line, "flowchart LR") {
		t.Errorf("line.md:\n%s", line)
	}
	if !strings.Contains(read("line/03-review.md"), "On fail: back to [[02-build]], at most 2 times.") {
		t.Errorf("review note:\n%s", read("line/03-review.md"))
	}
	if !strings.Contains(read("agents/agent-big.md"), "[[03-review]]") {
		t.Error("the agent note should link the stations it works")
	}
	note := read("items/" + it.ID + "/" + it.ID + ".md")
	for _, want := range []string{"status: waiting", "stage: ship", "[[05-ship]]",
		"1. [[items/" + it.ID + "/01-office-hours-1|office-hours visit 1]]: pass",
		"3. [[items/" + it.ID + "/03-review-1|review visit 1]]: fail"} {
		if !strings.Contains(note, want) {
			t.Errorf("item note lacks %q:\n%s", want, note)
		}
	}
	visit := read("items/" + it.ID + "/01-office-hours-1.md")
	if !strings.Contains(visit, "Smallest version: a greeting.") || !strings.Contains(visit, "by [[agent-small]]") || !strings.HasPrefix(visit, "---\ntags: [relay/visit, result/pass]") {
		t.Errorf("visit note:\n%s", visit)
	}
	if cat := read("items/items.md"); !strings.Contains(cat, "[["+it.ID+"\\|Say hello]]") {
		t.Errorf("items catalog:\n%s", cat)
	}
	// Every wikilink resolves to a note in the vault, by path or by name.
	names := map[string]bool{}
	filepath.WalkDir(v, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".md") {
			rel, _ := filepath.Rel(v, p)
			names[strings.TrimSuffix(rel, ".md")] = true
			names[strings.TrimSuffix(filepath.Base(p), ".md")] = true
		}
		return nil
	})
	filepath.WalkDir(v, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		b, _ := os.ReadFile(p)
		text := regexp.MustCompile("(?s)```.*?```").ReplaceAllString(string(b), "")
		for _, m := range wikiRE.FindAllStringSubmatch(text, -1) {
			if target := strings.TrimSuffix(m[1], `\`); !names[target] {
				t.Errorf("%s links [[%s]], which is not in the vault", p, target)
			}
		}
		return nil
	})
}

func TestBlueprintGraph(t *testing.T) {
	bp := zstackLine()
	md := bp.Mermaid()
	for _, want := range []string{"s_review -. \"fail ×2\" .-> s_build", "s_qa --> s_ship", "s_ship --> shipped", "s_qa{{", "s_build[["} {
		if !strings.Contains(md, want) {
			t.Errorf("mermaid lacks %q:\n%s", want, md)
		}
	}
	if dot := bp.DOT(); !strings.Contains(dot, `"review" -> "build" [style=dashed`) {
		t.Errorf("dot:\n%s", dot)
	}
	// qa can fail and has nowhere to go: the lint says so.
	lint := strings.Join(bp.Lint(), "\n")
	if !strings.Contains(lint, "qa: can fail but has no on_fail") {
		t.Errorf("lint:\n%s", lint)
	}
	bad := config.Factory{Stages: []config.Stage{
		{Name: "spec", Kind: config.StageAgent, Agent: "a"},
		{Name: "review", Kind: config.StageAgent, Agent: "a", Pass: config.PassVerdict, OnFail: "spec"},
	}}
	lint = strings.Join(bad.Lint(), "\n")
	if !strings.Contains(lint, "no relay stage") {
		t.Errorf("a line with no relay stage should warn:\n%s", lint)
	}
	planning := config.Factory{Stages: []config.Stage{
		{Name: "spec", Kind: config.StageAgent, Agent: "a"},
		{Name: "plan-review", Kind: config.StageAgent, Agent: "a", Pass: config.PassVerdict, OnFail: "spec"},
		{Name: "build", Kind: config.StageRelay},
	}}
	if lint := planning.Lint(); len(lint) != 0 {
		t.Errorf("reworking documents before the build is fine: %q", lint)
	}
	rebuild := config.Factory{Stages: []config.Stage{
		{Name: "build", Kind: config.StageRelay},
		{Name: "spec", Kind: config.StageAgent, Agent: "a"},
		{Name: "review", Kind: config.StageAgent, Agent: "a", Pass: config.PassVerdict, OnFail: "spec"},
	}}
	if lint := strings.Join(rebuild.Lint(), "\n"); !strings.Contains(lint, "no relay stage between them rebuilds") {
		t.Errorf("rework that skips the build should warn:\n%s", lint)
	}
}

func TestPstackPlaybooksAreBuiltIn(t *testing.T) {
	for _, name := range []string{"blast-radius", "interrogate", "compound"} {
		pb := ResolvePlaybook("zstack:"+name, "x", "", t.TempDir())
		if pb.Source != "built-in:"+name || !strings.Contains(pb.Text, "# ") {
			t.Errorf("%s: %s", name, pb.Source)
		}
	}
}
