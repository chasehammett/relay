// Package workflows turns "check my code and get it merged" into stations.
// It reads what a repository is written in, and offers ready-made gates for
// tests, coverage, lint and security, a CI file for GitHub or GitLab, and a
// station that opens the change, waits for CI and can merge it.
package workflows

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chasehammett/relay/internal/config"
)

// Stack is what a repository is built with and how to check it. An empty
// command means the stack has no standard one that relay could find.
type Stack struct {
	Name     string `json:"name"` // Go, Node, Python, Rust
	Setup    string `json:"-"`    // run before each command in a fresh checkout
	Test     string `json:"test"`
	Coverage string `json:"coverage"`
	Lint     string `json:"lint"`
	Scan     string `json:"scan"`
}

// Detect reads the repository's root for the stacks it knows.
func Detect(root string) []Stack {
	has := func(name string) bool { _, err := os.Stat(filepath.Join(root, name)); return err == nil }
	var out []Stack
	if has("go.mod") {
		out = append(out, Stack{Name: "Go", Test: "go test ./...",
			Coverage: "go test -coverprofile=cover.out ./... && go tool cover -func=cover.out | tail -1",
			Lint:     `go vet ./... && test -z "$(gofmt -l .)"`,
			Scan:     "go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./..."})
	}
	if has("package.json") {
		out = append(out, node(root, has))
	}
	if has("pyproject.toml") || has("requirements.txt") || has("setup.py") {
		s := Stack{Name: "Python", Test: "python3 -m pytest -q", Coverage: "python3 -m pytest -q --cov --cov-report=term", Lint: "ruff check .", Scan: "pip-audit"}
		if has("requirements.txt") {
			s.Scan = "pip-audit -r requirements.txt"
		}
		out = append(out, s)
	}
	if has("Cargo.toml") {
		out = append(out, Stack{Name: "Rust", Test: "cargo test", Coverage: "cargo llvm-cov --summary-only", Lint: "cargo clippy -- -D warnings", Scan: "cargo audit"})
	}
	return out
}

// node reads package.json, so it only offers what the project really has.
func node(root string, has func(string) bool) Stack {
	var p struct {
		Scripts         map[string]string `json:"scripts"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if b, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	dep := func(n string) bool { return p.Dependencies[n] != "" || p.DevDependencies[n] != "" }
	s := Stack{Name: "Node", Setup: "npm install", Scan: "npm audit --audit-level=high"}
	run, exec := "npm run ", "npx "
	switch {
	case has("pnpm-lock.yaml"):
		s.Setup, s.Scan, run, exec = "pnpm install --frozen-lockfile", "pnpm audit --audit-level high", "pnpm run ", "pnpm exec "
	case has("yarn.lock"):
		s.Setup, s.Scan, run, exec = "yarn install", "", "yarn run ", "yarn exec "
	case has("package-lock.json"):
		s.Setup = "npm ci"
	}
	if t := p.Scripts["test"]; t != "" && !strings.Contains(t, "no test specified") {
		s.Test = run + "test"
	}
	switch {
	case dep("vitest"):
		if dep("@vitest/coverage-v8") || dep("@vitest/coverage-istanbul") { // vitest has no coverage of its own
			s.Coverage = exec + "vitest run --coverage --coverage.reporter=text"
		}
		if s.Test != "" { // a test script may start vitest's watch mode
			s.Test = exec + "vitest run"
		}
	case dep("jest"):
		s.Coverage = exec + "jest --coverage"
	}
	if p.Scripts["lint"] != "" {
		s.Lint = run + "lint"
	}
	return s
}

// command joins one check across the stacks, with setup before it.
func command(stacks []Stack, pick func(Stack) string) string {
	var out []string
	for _, s := range stacks {
		if c := pick(s); c != "" {
			if s.Setup != "" {
				out = append(out, s.Setup)
			}
			out = append(out, c)
		}
	}
	return strings.Join(out, " && ")
}

// Gates are the checks a build should run in this repository: its tests and
// lint. Empty when relay knows no command for it.
func Gates(root string) []config.Gate {
	out := []config.Gate{}
	st := Detect(root)
	if c := command(st, func(s Stack) string { return s.Test }); c != "" {
		out = append(out, config.Gate{Name: "test", Run: c})
	}
	if c := command(st, func(s Stack) string { return s.Lint }); c != "" {
		out = append(out, config.Gate{Name: "lint", Run: c})
	}
	return out
}

// Workflow is a ready-made station.
type Workflow struct {
	ID    string       `json:"id"`
	Title string       `json:"title"`
	What  string       `json:"what"`
	Stage config.Stage `json:"stage"`
	// Missing says why it cannot be added here.
	Missing string `json:"missing,omitempty"`
	On      bool   `json:"on"` // already in the blueprint
}

// DefaultCoverage is the coverage a new coverage gate asks for.
const DefaultCoverage = 80

// List offers the workflows for a repository and its blueprint.
func List(root string, bp *config.Factory) []Workflow {
	st := Detect(root)
	gate := func(id, title, what, run string) Workflow {
		w := Workflow{ID: id, Title: title, What: what, Stage: config.Stage{Name: id, Kind: config.StageGate, Run: run}}
		if run == "" {
			w.Missing = "Relay found no command for this in the repository."
		}
		return w
	}
	cover := gate("coverage", "Test coverage", "Fails the item when total coverage is under your minimum, and tells the build station what it was.", command(st, func(s Stack) string { return s.Coverage }))
	cover.Stage.MinCoverage = DefaultCoverage
	if len(st) > 1 && cover.Missing == "" {
		cover.What += " With several languages it reads the last total printed."
	}
	out := []Workflow{
		gate("tests", "Tests", "Runs the test suite on the item's code. A failure goes back to the build with the output.", command(st, func(s Stack) string { return s.Test })),
		cover,
		gate("lint", "Lint and format", "Runs the project's linter.", command(st, func(s Stack) string { return s.Lint })),
		gate("security", "Security scan", "Checks dependencies for known vulnerabilities.", command(st, func(s Stack) string { return s.Scan })),
		{ID: "publish", Title: "Publish", What: "Pushes the branch, opens a pull or merge request and waits for CI. A red build goes back to the build station with the log.",
			Stage: config.Stage{Name: "publish", Kind: config.StagePublish}},
	}
	for i := range out {
		if out[i].Stage.OnFail = lastBuild(bp); out[i].Stage.OnFail == "" {
			out[i].Missing = "Add a build station to the blueprint first."
		}
		out[i].On = has(bp, out[i])
	}
	return out
}

func has(bp *config.Factory, w Workflow) bool {
	for _, s := range bp.Stages {
		if s.Name == w.Stage.Name || (w.Stage.Kind == config.StagePublish && s.Kind == config.StagePublish) {
			return true
		}
	}
	return false
}

func lastBuild(bp *config.Factory) string {
	for i := len(bp.Stages) - 1; i >= 0; i-- {
		if bp.Stages[i].Kind == config.StageRelay {
			return bp.Stages[i].Name
		}
	}
	return ""
}

// Add puts a workflow on the blueprint: gates after the last check and
// before the final human decision, publishing at the end.
func Add(bp config.Factory, w Workflow) (config.Factory, error) {
	if w.Missing != "" {
		return bp, fmt.Errorf("%s: %s", w.Title, w.Missing)
	}
	if w.On {
		return bp, fmt.Errorf("the line already has a %s station", w.Stage.Name)
	}
	at := len(bp.Stages)
	if w.Stage.Kind != config.StagePublish {
		for at > 0 && bp.Stages[at-1].Name != w.Stage.OnFail && (bp.Stages[at-1].Kind == config.StageHuman || bp.Stages[at-1].Kind == config.StagePublish) {
			at--
		}
	}
	stages := append([]config.Stage{}, bp.Stages[:at]...)
	bp.Stages = append(append(stages, w.Stage), bp.Stages[at:]...)
	return bp, nil
}
