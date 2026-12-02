package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestBinaryEndToEnd builds the real relay binary and runs it against a real
// repo, with shell scripts standing in for the planner, worker and verifier.
// This exercises config loading, the CLI adapter, git worktrees, gates,
// merging, the ledger and the report exactly as a user would hit them.
func TestBinaryEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	scripts := filepath.Join(tmp, "agents")
	os.MkdirAll(scripts, 0o755)
	writeExec(t, filepath.Join(scripts, "planner.sh"), `#!/bin/sh
cat <<'EOF'
Here is the plan:
{"summary":"greeting module","tasks":[
 {"id":"hello","title":"Add hello.sh","instructions":"create hello.sh printing hello","acceptance":"sh hello.sh prints hello"},
 {"id":"test","title":"Add test.sh","instructions":"create test.sh checking hello.sh","acceptance":"sh test.sh passes","depends_on":["hello"]}
]}
EOF
`)
	// The worker gets the prompt as $1 and decides what to do from the task id in it.
	writeExec(t, filepath.Join(scripts, "worker.sh"), `#!/bin/sh
case "$1" in
  *"TASK hello:"*) printf 'echo hello\n' > hello.sh ;;
  *"TASK test:"*)  printf '[ "$(sh hello.sh)" = hello ]\n' > test.sh ;;
  *) echo "unknown task" >&2; exit 1 ;;
esac
echo "implemented"
`)
	writeExec(t, filepath.Join(scripts, "verifier.sh"), `#!/bin/sh
case "$1" in
  *"gate test: PASS"*) echo '{"pass":true,"summary":"hello and its test are in place","issues":[]}' ;;
  *) echo '{"pass":false,"summary":"tests did not pass","issues":[{"title":"fix","instructions":"make test.sh pass"}]}' ;;
esac
`)

	repo := filepath.Join(tmp, "repo")
	os.MkdirAll(repo, 0o755)
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "Test Dev")
	git("config", "user.email", "dev@example.com")
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("# demo\n"), 0o644)
	git("add", ".")
	git("commit", "-q", "-m", "init")

	cfg := filepath.Join(tmp, "relay.json")
	os.WriteFile(cfg, []byte(`{
  "agents": {
    "planner":  {"type": "cli", "command": ["`+scripts+`/planner.sh", "{prompt}"]},
    "worker":   {"type": "cli", "command": ["`+scripts+`/worker.sh", "{prompt}"]},
    "verifier": {"type": "cli", "command": ["`+scripts+`/verifier.sh", "{prompt}"]}
  },
  "roles": {"planner": "planner", "worker": "worker", "verifier": "verifier"},
  "gates": [{"name": "test", "run": "test ! -f test.sh || sh test.sh"}]
}`), 0o644)

	cmd := exec.Command(bin, "run", "-c", cfg, "-C", repo, "add a hello script with a test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("relay run: %v\n%s", err, out)
	}
	s := string(out)
	for _, want := range []string{"passed=true", "r1 hello", "r1 test", "merged", "git merge relay/"} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}

	branch := strings.TrimSpace(git("for-each-ref", "--format=%(refname:short)", "refs/heads/relay/*/integration"))
	if branch == "" {
		t.Fatal("no integration branch")
	}
	if got := git("show", branch+":hello.sh"); got != "echo hello" {
		t.Fatalf("hello.sh = %q", got)
	}
	if git("status", "--porcelain") != "" {
		t.Fatal("user checkout was left dirty")
	}
	if wt := git("worktree", "list"); strings.Count(wt, "\n") != 0 {
		t.Fatalf("worktrees left behind:\n%s", wt)
	}
	traces, _ := filepath.Glob(filepath.Join(repo, ".relay", "runs", "*", "trace.jsonl"))
	if len(traces) != 1 {
		t.Fatalf("trace files: %v", traces)
	}
	if b, _ := os.ReadFile(traces[0]); !strings.Contains(string(b), "invoke_workflow relay") {
		t.Fatal("trace file has no workflow span")
	}
	runs, _ := filepath.Glob(filepath.Join(repo, ".relay", "runs", "*", "report.json"))
	ledgers, _ := filepath.Glob(filepath.Join(repo, ".relay", "runs", "*", "ledger.jsonl"))
	if len(runs) != 1 || len(ledgers) != 1 {
		t.Fatalf("report=%v ledger=%v", runs, ledgers)
	}

	// relay plan prints the plan only and changes nothing.
	out, err = exec.Command(bin, "plan", "-c", cfg, "-C", repo, "same goal").CombinedOutput()
	if err != nil || !strings.Contains(string(out), `"id": "hello"`) {
		t.Fatalf("relay plan: %v\n%s", err, out)
	}
	if n := len(strings.Fields(git("for-each-ref", "--format=%(refname)", "refs/heads/relay/*/integration"))); n != 1 {
		t.Fatalf("relay plan left an integration branch behind (%d total)", n)
	}

	// A dirty checkout is refused before any agent runs.
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("edited\n"), 0o644)
	out, err = exec.Command(bin, "run", "-c", cfg, "-C", repo, "goal").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "uncommitted changes") {
		t.Fatalf("want dirty-tree refusal, got %v\n%s", err, out)
	}
}

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}
