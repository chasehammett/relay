package workflows

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CIPath is where a host looks for its CI file.
func CIPath(host string) string {
	if host == "gitlab" {
		return ".gitlab-ci.yml"
	}
	return ".github/workflows/ci.yml"
}

// HasCI finds an existing CI setup, or returns "".
func HasCI(root, host string) string {
	if host == "gitlab" {
		if _, err := os.Stat(filepath.Join(root, ".gitlab-ci.yml")); err == nil {
			return ".gitlab-ci.yml"
		}
		return ""
	}
	for _, ext := range []string{"*.yml", "*.yaml"} {
		if m, _ := filepath.Glob(filepath.Join(root, ".github", "workflows", ext)); len(m) > 0 {
			return ".github/workflows/" + filepath.Base(m[0])
		}
	}
	return ""
}

// CIFile writes the CI definition: one job per stack that runs its tests,
// lint and scan on every change. selfHosted runs the jobs on your own runner.
func CIFile(stacks []Stack, host string, selfHosted bool) (string, error) {
	var b strings.Builder
	if host == "gitlab" {
		b.WriteString("workflow:\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"merge_request_event\"\n    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH\n")
	} else {
		b.WriteString("name: ci\n\non:\n  push:\n    branches: [main, master]\n  pull_request:\n\npermissions:\n  contents: read\n\njobs:\n")
	}
	jobs := 0
	for _, s := range stacks {
		cmds := steps(s)
		if len(cmds) == 0 {
			continue
		}
		jobs++
		if host == "gitlab" {
			gitlabJob(&b, s, cmds, selfHosted)
		} else {
			githubJob(&b, s, cmds, selfHosted)
		}
	}
	if jobs == 0 {
		return "", errors.New("relay found no tests, lint or scan to run in this repository")
	}
	return b.String(), nil
}

type step struct{ name, run string }

func steps(s Stack) []step {
	var out []step
	test := s.Coverage
	if test == "" {
		test = s.Test
	}
	for _, x := range []step{{"test", test}, {"lint", s.Lint}, {"scan", s.Scan}} {
		if x.run != "" {
			out = append(out, x)
		}
	}
	return out
}

var githubSetup = map[string]string{
	"Go":     "      - uses: actions/setup-go@v7\n        with:\n          go-version-file: go.mod\n",
	"Node":   "      - uses: actions/setup-node@v7\n        with:\n          node-version: lts/*\n",
	"Python": "      - uses: actions/setup-python@v7\n        with:\n          python-version: 3.x\n",
	"Rust":   "      - run: rustup toolchain install stable --component clippy,llvm-tools\n",
}

var gitlabImage = map[string]string{"Go": "golang:latest", "Node": "node:lts", "Python": "python:3", "Rust": "rust:latest"}

// install prepares a clean machine for a stack's commands.
func install(s Stack) []string {
	var out []string
	switch s.Name {
	case "Node":
		if strings.HasPrefix(s.Setup, "pnpm") || strings.HasPrefix(s.Setup, "yarn") {
			out = append(out, "corepack enable")
		}
		out = append(out, s.Setup)
	case "Python":
		out = append(out, "pip install pytest pytest-cov ruff pip-audit",
			"if [ -f requirements.txt ]; then pip install -r requirements.txt; fi",
			"if [ -f pyproject.toml ]; then pip install -e .; fi")
	case "Rust":
		out = append(out, "cargo install --locked cargo-llvm-cov cargo-audit")
	}
	return out
}

func githubJob(b *strings.Builder, s Stack, cmds []step, selfHosted bool) {
	on := "ubuntu-latest"
	if selfHosted {
		on = "self-hosted"
	}
	fmt.Fprintf(b, "  %s:\n    runs-on: %s\n    steps:\n      - uses: actions/checkout@v7\n%s", strings.ToLower(s.Name), on, githubSetup[s.Name])
	for _, c := range install(s) {
		fmt.Fprintf(b, "      - run: %s\n", scalar(c))
	}
	for _, c := range cmds {
		fmt.Fprintf(b, "      - name: %s\n        run: %s\n", c.name, scalar(c.run))
	}
}

func gitlabJob(b *strings.Builder, s Stack, cmds []step, selfHosted bool) {
	fmt.Fprintf(b, "\n%s:\n  image: %s\n", strings.ToLower(s.Name), gitlabImage[s.Name])
	if selfHosted {
		b.WriteString("  tags: [self-hosted]\n")
	}
	b.WriteString("  script:\n")
	if s.Name == "Rust" {
		b.WriteString("    - rustup component add clippy llvm-tools\n")
	}
	for _, c := range install(s) {
		fmt.Fprintf(b, "    - %s\n", scalar(c))
	}
	for _, c := range cmds {
		fmt.Fprintf(b, "    - %s\n", scalar(c.run))
	}
}

// scalar quotes a command as a YAML string.
func scalar(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// WriteCI adds the CI file to the working tree and never replaces one.
func WriteCI(root, host, content string) (string, error) {
	if p := HasCI(root, host); p != "" {
		return "", fmt.Errorf("this repository already has CI in %s", p)
	}
	rel := CIPath(host)
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return "", err
	}
	return rel, f.Close()
}
