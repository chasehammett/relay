package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chasehammett/relay/internal/config"
)

func TestWorkflowsPage(t *testing.T) {
	_, f, _ := setup(t, "")
	h := (&Server{F: f}).Handler()
	if err := os.WriteFile(filepath.Join(f.Repo, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var v workflowsView
	if code := call(t, h, "GET", "/api/workflows", "", &v); code != 200 || v.HasCI || v.Hosted == "" || len(v.Workflows) != 5 {
		t.Fatalf("%d %+v", code, v)
	}
	cfg, _ := f.Config()
	build := lastRelay(cfg.Factory)
	code := call(t, h, "POST", "/api/workflows", `{"id":"coverage","min_coverage":70}`, nil)
	if build == "" {
		if code != 409 {
			t.Fatalf("a line that builds nothing cannot send work back, got %d", code)
		}
	} else if code != 200 {
		t.Fatalf("got %d", code)
	}
	if code := call(t, h, "POST", "/api/workflows/ci", `{}`, nil); code != 200 {
		t.Fatalf("got %d", code)
	}
	if code := call(t, h, "POST", "/api/workflows/ci", `{}`, nil); code != 409 {
		t.Fatalf("an existing CI file must be left alone, got %d", code)
	}
}

func lastRelay(bp *config.Factory) string {
	for _, s := range bp.Stages {
		if s.Kind == config.StageRelay {
			return s.Name
		}
	}
	return ""
}
