package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// A real Ctrl-C mid-run: relay stops, says how to resume, and `relay resume`
// finishes without redoing the task that had already landed.
func TestCtrlCThenResume(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	mark := filepath.Join(tmp, "interrupt-once")
	calls := filepath.Join(tmp, "calls")
	os.WriteFile(mark, nil, 0o644)
	writeExec(t, filepath.Join(tmp, "planner.sh"), `#!/bin/sh
echo '{"summary":"two","tasks":[{"id":"a","title":"a","instructions":"x","acceptance":"y"},{"id":"b","title":"b","instructions":"x","acceptance":"y","depends_on":["a"]}]}'
`)
	writeExec(t, filepath.Join(tmp, "worker.sh"), `#!/bin/sh
case "$1" in
  *"TASK a:"*) echo a >> `+calls+`; echo a > a.txt ;;
  *"TASK b:"*)
    if [ -f `+mark+` ]; then rm `+mark+`; kill -INT $PPID; sleep 5; exit 1; fi
    echo b > b.txt ;;
esac
`)
	writeExec(t, filepath.Join(tmp, "verifier.sh"), `#!/bin/sh
echo '{"pass":true,"summary":"ok","issues":[]}'
`)
	cfg := filepath.Join(tmp, "relay.json")
	os.WriteFile(cfg, []byte(`{"agents":{
		"p":{"type":"cli","command":["./planner.sh","{prompt}"]},
		"w":{"type":"cli","command":["./worker.sh","{prompt}"]},
		"v":{"type":"cli","command":["./verifier.sh","{prompt}"]}},
		"roles":{"planner":"p","worker":"w","verifier":"v"}}`), 0o644)

	repo := filepath.Join(tmp, "repo")
	os.MkdirAll(repo, 0o755)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "Dev"},
		{"config", "user.email", "dev@example.com"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	out, err := exec.Command(bin, "run", "-c", cfg, "-C", repo, "two files").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "relay resume ") {
		t.Fatalf("want an interrupted run that suggests resume, got %v\n%s", err, out)
	}
	id := regexp.MustCompile(`relay resume (\S+)`).FindStringSubmatch(string(out))[1]

	out, err = exec.Command(bin, "resume", "-C", repo, id).CombinedOutput() // finds the config itself
	if err != nil || !strings.Contains(string(out), "passed=true") {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(calls); string(b) != "a\n" {
		t.Fatalf("task a ran %q times; it had already landed", b)
	}
	show := exec.Command("git", "show", "relay/"+id+"/integration:b.txt")
	show.Dir = repo
	if b, err := show.Output(); err != nil || string(b) != "b\n" {
		t.Fatalf("b.txt on integration: %q %v", b, err)
	}
	out, err = exec.Command(bin, "resume", "-c", cfg, "-C", repo, id).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "already passed") {
		t.Fatalf("resuming a passed run should refuse: %s", out)
	}
}

// relay pr pushes the integration branch and opens a pull request. The remote
// looks like GitHub; pushes are redirected to a local bare repository and the
// API is a fake server.
func TestPRCommand(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo, bare := filepath.Join(tmp, "repo"), filepath.Join(tmp, "remote.git")
	gitIn := func(dir string, args ...string) string {
		c := exec.Command("git", args...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	os.MkdirAll(repo, 0o755)
	gitIn(tmp, "init", "-q", "--bare", bare)
	gitIn(repo, "init", "-q", "-b", "main")
	gitIn(repo, "config", "user.name", "Dev")
	gitIn(repo, "config", "user.email", "dev@example.com")
	gitIn(repo, "commit", "-q", "--allow-empty", "-m", "init")
	gitIn(repo, "remote", "add", "origin", "https://github.com/acme/widgets.git")
	gitIn(repo, "config", "url."+bare+".pushInsteadOf", "https://github.com/acme/widgets.git")

	writeExec(t, filepath.Join(tmp, "p.sh"), "#!/bin/sh\necho '{\"summary\":\"s\",\"tasks\":[{\"id\":\"t1\",\"title\":\"add a.txt\",\"instructions\":\"x\",\"acceptance\":\"y\"}]}'\n")
	writeExec(t, filepath.Join(tmp, "w.sh"), "#!/bin/sh\necho a > a.txt\n")
	writeExec(t, filepath.Join(tmp, "v.sh"), "#!/bin/sh\necho '{\"pass\":true,\"summary\":\"done\",\"issues\":[]}'\n")
	cfg := filepath.Join(tmp, "relay.json")
	os.WriteFile(cfg, []byte(`{"agents":{"p":{"type":"cli","command":["./p.sh","{prompt}"]},"w":{"type":"cli","command":["./w.sh","{prompt}"]},"v":{"type":"cli","command":["./v.sh","{prompt}"]}},"roles":{"planner":"p","worker":"w","verifier":"v"}}`), 0o644)
	out, err := exec.Command(bin, "run", "-c", cfg, "-C", repo, "add a.txt").CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	id := regexp.MustCompile(`run (\d{8}-\d{6}-[0-9a-f]+):`).FindStringSubmatch(string(out))[1]

	var pr map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/acme/widgets":
			io.WriteString(w, `{"default_branch":"main"}`)
		case "POST /repos/acme/widgets/pulls":
			json.NewDecoder(r.Body).Decode(&pr)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"html_url":"https://github.com/acme/widgets/pull/1"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cmd := exec.Command(bin, "pr", "-C", repo, id)
	cmd.Env = append(os.Environ(), "GITHUB_API_URL="+srv.URL, "GITHUB_TOKEN=test")
	out, err = cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "https://github.com/acme/widgets/pull/1" {
		t.Fatalf("pr: %v\n%s", err, out)
	}
	if pr["head"] != "relay/"+id || pr["base"] != "main" || pr["draft"] != false || pr["title"] != "add a.txt" {
		t.Fatalf("pull request %v", pr)
	}
	if got := gitIn(tmp, "--git-dir", bare, "show", "relay/"+id+":a.txt"); got != "a" {
		t.Fatalf("pushed branch content %q", got)
	}
}

// relay tune reads eval results and writes a tuned config that loads.
func TestTuneCommand(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	var lines []string
	for i := 0; i < 30; i++ {
		lines = append(lines,
			fmt.Sprintf(`{"instance_id":"i%d","solver":"solo-strong","seed":1,"resolved":%v,"cost_usd":0.5}`, i, i < 20),
			fmt.Sprintf(`{"instance_id":"i%d","solver":"solo-cheap","seed":1,"resolved":%v,"cost_usd":0.01}`, i, i < 18))
	}
	results := filepath.Join(tmp, "results.jsonl")
	os.WriteFile(results, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	cfg := filepath.Join(tmp, "relay.json")
	os.WriteFile(cfg, []byte(`{"agents":{"strong":{"type":"cli","command":["./s.sh","{prompt}"]},"cheap":{"type":"cli","command":["./c.sh","{prompt}"]}},"roles":{"planner":"strong","worker":"strong","verifier":"strong"}}`), 0o644)
	tuned := filepath.Join(tmp, "tuned.json")
	out, err := exec.Command(bin, "tune", "-results", results, "-c", cfg, "-o", tuned).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "worker      cheap") || !strings.Contains(string(out), "escalation  strong") {
		t.Fatalf("tune: %v\n%s", err, out)
	}
	b, _ := os.ReadFile(tuned)
	if !strings.Contains(string(b), `"worker": "cheap"`) || !strings.Contains(string(b), `"./c.sh"`) {
		t.Fatalf("tuned config:\n%s", b)
	}
	// A config the tuner cannot make valid is refused, not written.
	os.WriteFile(cfg, []byte(`{"agents":{"strong":{"type":"cli","command":["./s.sh","{prompt}"]}},"roles":{"planner":"strong","worker":"strong","verifier":"strong"}}`), 0o644)
	if out, err := exec.Command(bin, "tune", "-results", results, "-c", cfg, "-o", tuned+"2").CombinedOutput(); err == nil || !strings.Contains(string(out), `"cheap"`) {
		t.Fatalf("missing agent should fail: %v %s", err, out)
	}
}

// Review finding: a secret a worker printed landed in ledger.jsonl and
// trace.jsonl (and the next prompt). Run the real binary with a token in its
// environment and a worker that leaks it, then search every file relay wrote.
func TestSecretsAreRedactedFromRunFiles(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo, _ := mcpRepo(t)
	writeExec(t, filepath.Join(tmp, "leak.sh"), "#!/bin/sh\necho \"debug: token is $GITHUB_TOKEN\" >&2\nexit 1\n")
	cfg := filepath.Join(tmp, "leak.json")
	b, _ := os.ReadFile(filepath.Join(repo, "relay.json"))
	var c map[string]any
	json.Unmarshal(b, &c)
	c["agents"].(map[string]any)["w"] = map[string]any{"type": "cli", "command": []string{filepath.Join(tmp, "leak.sh"), "{prompt}"}}
	c["max_rounds"] = 1
	b, _ = json.Marshal(c)
	os.WriteFile(cfg, b, 0o644)
	const secret = "ghp_FAKE_SECRET_1234567890"
	cmd := exec.Command(bin, "run", "-c", cfg, "-C", repo, "add a.txt")
	cmd.Env = append(os.Environ(), "GITHUB_TOKEN="+secret)
	out, _ := cmd.CombinedOutput()
	if strings.Contains(string(out), secret) {
		t.Errorf("terminal output contains the secret")
	}
	if !strings.Contains(string(out), "[REDACTED]") {
		t.Errorf("expected the leaked value to show as [REDACTED]:\n%s", out)
	}
	filepath.WalkDir(filepath.Join(repo, ".relay", "runs"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.Contains(p, string(filepath.Separator)+"wt"+string(filepath.Separator)) {
			return nil
		}
		if data, _ := os.ReadFile(p); strings.Contains(string(data), secret) {
			t.Errorf("%s contains the secret", p)
		}
		return nil
	})
}

// One run can be rebuilt from its files: events, ledger lines and trace spans
// share the run ID and trace ID, and each ledger line names its own span.
func TestRunFilesShareIDs(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo, release := mcpRepo(t)
	os.WriteFile(release, nil, 0o644)
	out, err := exec.Command(bin, "run", "-c", filepath.Join(repo, "relay.json"), "-C", repo, "add a.txt").CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	runs, _ := os.ReadDir(filepath.Join(repo, ".relay", "runs"))
	dir := filepath.Join(repo, ".relay", "runs", runs[0].Name())
	lines := func(name string) []map[string]any {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var out []map[string]any
		dec := json.NewDecoder(strings.NewReader(string(b)))
		for {
			var m map[string]any
			if dec.Decode(&m) != nil {
				return out
			}
			out = append(out, m)
		}
	}
	spans := map[string]string{} // span id -> trace id
	for _, s := range lines("trace.jsonl") {
		sc := s["SpanContext"].(map[string]any)
		spans[sc["SpanID"].(string)] = sc["TraceID"].(string)
	}
	var traceID string
	for _, e := range lines("events.jsonl") {
		if e["run_id"] != runs[0].Name() || e["trace_id"] == "" {
			t.Fatalf("event missing ids: %v", e)
		}
		traceID = e["trace_id"].(string)
	}
	for _, e := range lines("ledger.jsonl") {
		span, _ := e["span_id"].(string)
		if e["run_id"] != runs[0].Name() || e["trace_id"] != traceID || spans[span] != traceID {
			t.Fatalf("ledger line does not join to its span: %v", e)
		}
	}
	last := lines("events.jsonl")
	if final := last[len(last)-1]; final["kind"] != "run" || final["to"] != "passed" {
		t.Fatalf("last event %v", final)
	}
}

// A run recorded once replays offline with no agents at all: the scripts are
// deleted before the replay, yet the replay plans, merges the same change,
// and passes.
func TestRecordThenReplay(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo, release := mcpRepo(t)
	os.WriteFile(release, nil, 0o644)
	cfg := filepath.Join(repo, "relay.json")
	fixture := filepath.Join(tmp, "calls.jsonl")
	idRe := regexp.MustCompile(`run (\d{8}-\d{6}-[0-9a-f]+):`)

	out, err := exec.Command(bin, "run", "-c", cfg, "-C", repo, "-record", fixture, "add a.txt").CombinedOutput()
	if err != nil {
		t.Fatalf("record: %v\n%s", err, out)
	}
	first := idRe.FindStringSubmatch(string(out))[1]

	// No agent can run any more.
	for _, s := range []string{"p.sh", "w.sh", "v.sh"} {
		os.Remove(filepath.Join(filepath.Dir(repo), s))
	}
	out, err = exec.Command(bin, "run", "-c", cfg, "-C", repo, "-replay", fixture, "add a.txt").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "passed=true") || strings.Contains(string(out), "never made") {
		t.Fatalf("replay: %v\n%s", err, out)
	}
	second := idRe.FindStringSubmatch(string(out))[1]
	show := func(id string) string {
		b, _ := exec.Command("git", "-C", repo, "show", "relay/"+id+"/integration:a.txt").Output()
		return string(b)
	}
	if show(first) == "" || show(first) != show(second) {
		t.Fatalf("replayed change differs: %q vs %q", show(first), show(second))
	}
}

// relay agent drives an "open model" (a fake OpenAI-compatible server) in a
// checkout: a tool call written as text is repaired, the gate fails the
// first edit inside the call, and the model fixes it before finishing.
func TestAgentCommand(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	turn := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		turn++
		last := req.Messages[len(req.Messages)-1].Content
		var msg map[string]any
		call := func(name, args string) map[string]any {
			return map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": fmt.Sprint("c", turn), "type": "function",
				"function": map[string]any{"name": name, "arguments": args}}}}
		}
		switch {
		case turn == 1:
			msg = map[string]any{"role": "assistant", "content": "<function=grep>\n<parameter=pattern>\nfunc Hello\n</parameter>\n</function>"}
		case turn == 2:
			msg = call("edit_file", `{"path": "greet.go", "old": "\"hi\"", "new": "\"helo\""}`)
		case strings.Contains(last, "checks failed"):
			msg = call("edit_file", `{"path": "greet.go", "old": "\"helo\"", "new": "\"hello\""}`)
		default:
			msg = map[string]any{"role": "assistant", "content": "Hello now returns hello."}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 10}})
	}))
	defer srv.Close()

	repo := filepath.Join(tmp, "repo")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "greet.go"), []byte("package greet\n\nfunc Hello() string { return \"hi\" }\n"), 0o644)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=T", "-c", "user.email=t@e.com", "commit", "-qm", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	cfg := fmt.Sprintf(`{"agents": {"local": {"type": "openai", "base_url": %q, "model_id": "qwen3-coder:30b"}},
		"roles": {"planner": "local", "worker": "local", "verifier": "local"},
		"gates": [{"name": "spelling", "run": "grep -q 'return \"hello\"' greet.go"}]}`, srv.URL)
	cfgPath := filepath.Join(tmp, "relay.json")
	os.WriteFile(cfgPath, []byte(cfg), 0o644)

	cmd := exec.Command(bin, "agent", "-c", cfgPath, "-C", repo, "make Hello return hello")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("relay agent: %v\n%s", err, stderr.String())
	}
	got, _ := os.ReadFile(filepath.Join(repo, "greet.go"))
	if !strings.Contains(string(got), `return "hello"`) {
		t.Fatalf("greet.go:\n%s\nstderr:\n%s", got, stderr.String())
	}
	log := stderr.String()
	t.Logf("relay agent output:\n%s%s", log, stdout.String())
	for _, want := range []string{"harness relay", "[repair]", "-> grep func Hello", "!! [check]", "checks 2 run / 1 failed", "1 repaired"} {
		if !strings.Contains(log, want) {
			t.Errorf("stderr lacks %q:\n%s", want, log)
		}
	}
	if strings.TrimSpace(stdout.String()) != "Hello now returns hello." {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestFactoryFlagsMayFollowTheID(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	note := fs.String("note", "", "")
	srv := fs.String("server", "", "")
	pos := parseInterspersed(fs, []string{"item-1", "-server", "http://h", "-note", "fix it", "--", "-literal"})
	if *note != "fix it" || *srv != "http://h" || strings.Join(pos, ",") != "item-1,-literal" {
		t.Fatalf("note %q server %q pos %q", *note, *srv, pos)
	}
}
