package gates

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/config"
)

func TestRunStopsAtFirstFailure(t *testing.T) {
	gs := []config.Gate{
		{Name: "ok", Run: "true"},
		{Name: "bad", Run: "echo broken test; exit 1"},
		{Name: "never", Run: "touch ran"},
	}
	rs, ok := Run(context.Background(), t.TempDir(), gs)
	if ok || len(rs) != 2 || rs[1].Passed || !strings.Contains(rs[1].Output, "broken test") {
		t.Fatalf("got ok=%v %+v", ok, rs)
	}
	rep := Report(rs)
	if !strings.Contains(rep, "gate ok: PASS") || !strings.Contains(rep, "gate bad: FAIL") {
		t.Fatalf("report: %s", rep)
	}
}

func TestNoGatesPass(t *testing.T) {
	if _, ok := Run(context.Background(), t.TempDir(), nil); !ok {
		t.Fatal("no gates should pass")
	}
}

func TestExpandScopedGates(t *testing.T) {
	g := config.Gate{Name: "test", Run: "go test {packages}", Scope: config.ScopeChanged}
	cases := []struct {
		changed []string
		want    string
		skip    bool
	}{
		{nil, "go test ./...", false}, // full run on the merged result
		{[]string{"internal/a/x.go", "internal/a/y_test.go", "main.go", "README.md"}, "go test '.' './internal/a'", false},
		{[]string{"README.md"}, "", true}, // no Go package touched
		{[]string{}, "", true},
	}
	for _, c := range cases {
		got, skip := Expand(g, c.changed)
		if got != c.want || skip != c.skip {
			t.Errorf("%v: got %q skip=%v, want %q skip=%v", c.changed, got, skip, c.want, c.skip)
		}
	}
	files := config.Gate{Name: "fmt", Run: "gofmt -l {files}", Scope: config.ScopeChanged}
	if got, _ := Expand(files, []string{"it's.go"}); got != `gofmt -l 'it'\''s.go'` {
		t.Errorf("quoting: %s", got)
	}
	if got, _ := Expand(files, nil); got != "gofmt -l ." {
		t.Errorf("full files: %s", got)
	}
	plain := config.Gate{Name: "b", Run: "go build ./..."}
	if got, skip := Expand(plain, []string{"x.go"}); got != "go build ./..." || skip {
		t.Error("unscoped gates run unchanged")
	}
}

func TestRunScopedSkipsAndRuns(t *testing.T) {
	gs := []config.Gate{
		{Name: "scoped", Run: "echo {files} > seen.txt", Scope: config.ScopeChanged},
		{Name: "plain", Run: "true"},
	}
	dir := t.TempDir()
	rs, ok := RunScoped(context.Background(), dir, gs, []string{"a.go", "b c.go"})
	if !ok || len(rs) != 2 {
		t.Fatalf("%v %+v", ok, rs)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "seen.txt")); string(b) != "a.go b c.go\n" {
		t.Errorf("scoped gate saw %q", b)
	}
	rs, _ = RunScoped(context.Background(), dir, gs, nil)
	if !strings.Contains(rs[0].Output, "skipped") {
		t.Errorf("nothing changed: %+v", rs[0])
	}
}
