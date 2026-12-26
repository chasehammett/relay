package workflows

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/config"
)

func write(t *testing.T, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func line() *config.Factory {
	return &config.Factory{Stages: []config.Stage{{Name: "build", Kind: config.StageRelay}, {Name: "ship", Kind: config.StageHuman}}}
}

func TestDetectOffersOnlyWhatIsThere(t *testing.T) {
	root := t.TempDir()
	for _, w := range List(root, line()) {
		if w.ID != "publish" && w.Missing == "" {
			t.Errorf("an empty repository has no %s command: %+v", w.ID, w.Stage)
		}
	}
	write(t, root, "package.json", `{"scripts":{"test":"vitest"},"devDependencies":{"vitest":"4","@vitest/coverage-v8":"4"}}`)
	write(t, root, "pnpm-lock.yaml", "")
	s := Detect(root)[0]
	if s.Test != "pnpm exec vitest run" || !strings.Contains(s.Coverage, "--coverage") || s.Lint != "" || s.Setup != "pnpm install --frozen-lockfile" {
		t.Fatalf("%+v", s)
	}
	for _, w := range List(root, line()) {
		if w.ID == "tests" && w.Stage.Run != "pnpm install --frozen-lockfile && pnpm exec vitest run" {
			t.Errorf("a fresh checkout needs its packages first: %s", w.Stage.Run)
		}
	}
}

func TestAddKeepsYourDecisionBeforePublishing(t *testing.T) {
	root, bp := t.TempDir(), line()
	write(t, root, "go.mod", "module x")
	for _, id := range []string{"publish", "tests", "coverage"} {
		for _, w := range List(root, bp) {
			if w.ID == id {
				next, err := Add(*bp, w)
				if err != nil {
					t.Fatal(err)
				}
				bp = &next
			}
		}
	}
	var names []string
	for _, s := range bp.Stages {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, " "); got != "build tests coverage ship publish" {
		t.Fatal(got)
	}
	if w := bp.Lint(); len(w) > 0 {
		t.Errorf("the ready-made line has warnings: %v", w)
	}
	for _, w := range List(root, bp) {
		if w.ID == "tests" {
			if _, err := Add(*bp, w); err == nil {
				t.Error("the same station twice must be refused")
			}
		}
	}
}

func TestCIFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "go.mod", "module x")
	write(t, root, "requirements.txt", "")
	write(t, root, "Cargo.toml", "")
	write(t, root, "package.json", `{"scripts":{"test":"jest","lint":"eslint ."},"devDependencies":{"jest":"30"}}`)
	for _, host := range []string{"github", "gitlab"} {
		text, err := CIFile(Detect(root), host, true)
		if err != nil || !strings.Contains(text, "self-hosted") || !strings.Contains(text, "go vet") {
			t.Fatalf("%s: %v\n%s", host, err, text)
		}
		if py, err := exec.LookPath("python3"); err == nil && exec.Command(py, "-c", "import yaml").Run() == nil {
			cmd := exec.Command(py, "-c", "import sys,yaml; d=yaml.safe_load(sys.stdin); assert len(d.get('jobs', [k for k in d if k!='workflow']))==4, d")
			cmd.Stdin = strings.NewReader(text)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s: not the YAML we meant: %s\n%s", host, out, text)
			}
		}
		if _, err := WriteCI(root, host, text); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteCI(root, host, "other"); err == nil {
			t.Errorf("%s: an existing CI file must never be replaced", host)
		}
	}
	if _, err := CIFile(nil, "github", false); err == nil {
		t.Error("CI with no jobs is not CI")
	}
}
