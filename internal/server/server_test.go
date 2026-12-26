package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/models"
)

const cfgJSON = `{
  "agents": {"a": {"type": "cli", "command": ["true"], "headers": {"X-Key": "secret-value"}},
             "writer": {"type": "cli", "command": ["sh", "-c", "printf 'hello\\n' > hello.txt; echo wrote hello.txt", "{prompt}"]}},
  "roles": {"planner": "a", "worker": "a", "verifier": "a"},
  "gates": [],
  "factory": {"stages": [{"name": "approve", "kind": "human", "on_fail": "approve"}, {"name": "ship", "kind": "human"}]},
  "x_keep": 1
}`

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func setup(t *testing.T, token string) (*httptest.Server, *factory.Foreman, string) {
	t.Helper()
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	cfgPath := filepath.Join(repo, "relay.json")
	os.WriteFile(cfgPath, []byte(cfgJSON), 0o644)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := factory.OpenStore(filepath.Join(repo, ".relay", "factory"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	f, err := factory.NewForeman(repo, cfg, cfgPath, store, func(c *config.Config) *config.Builder {
		return config.NewBuilder(context.Background(), c, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.Every = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	go f.Run(ctx)
	s := &Server{F: f, Token: token, Detect: func(context.Context) models.Hardware {
		return models.Hardware{OS: "linux", RAMGiB: 64, CPUs: 8}
	}}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() { ts.Close(); cancel() })
	return ts, f, cfgPath
}

func do(t *testing.T, ts *httptest.Server, token, method, path, body string) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, ts.URL+path, rd)
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{"text": string(b)}
	}
	return resp.StatusCode, out
}

func TestTokenIsRequiredOnTheAPI(t *testing.T) {
	ts, _, _ := setup(t, "s3cret")
	if code, _ := do(t, ts, "", "GET", "/api/state", ""); code != 401 {
		t.Errorf("no token: %d", code)
	}
	if code, _ := do(t, ts, "wrong", "GET", "/api/state", ""); code != 401 {
		t.Errorf("wrong token: %d", code)
	}
	if code, _ := do(t, ts, "s3cret", "GET", "/api/state", ""); code != 200 {
		t.Errorf("right token: %d", code)
	}
	// The UI's static files need no token; they hold no data.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("index: %d, CSP %q", resp.StatusCode, resp.Header.Get("Content-Security-Policy"))
	}
}

func TestItemLifecycleOverTheAPI(t *testing.T) {
	ts, _, _ := setup(t, "")
	code, it := do(t, ts, "", "POST", "/api/items", `{"title":"Ship the panel","description":"so people can use it"}`)
	if code != 200 {
		t.Fatalf("add: %d %v", code, it)
	}
	id := it["id"].(string)
	waitFor(t, func() bool { _, got := do(t, ts, "", "GET", "/api/items/"+id, ""); return got["status"] == "waiting" })
	if code, out := do(t, ts, "", "POST", "/api/items/"+id+"/reject", `{"note":"needs docs"}`); code != 200 || out["feedback"] == "" {
		t.Fatalf("reject: %d %v", code, out)
	}
	waitFor(t, func() bool { _, got := do(t, ts, "", "GET", "/api/items/"+id, ""); return got["status"] == "waiting" })
	do(t, ts, "", "POST", "/api/items/"+id+"/approve", "")
	waitFor(t, func() bool {
		_, got := do(t, ts, "", "GET", "/api/items/"+id, "")
		return got["stage"] == "ship" && got["status"] == "waiting"
	})
	do(t, ts, "", "POST", "/api/items/"+id+"/approve", "")
	_, got := do(t, ts, "", "GET", "/api/items/"+id, "")
	if got["status"] != "done" {
		t.Fatalf("final: %v", got)
	}
	if code, _ := do(t, ts, "", "POST", "/api/items/"+id+"/approve", ""); code != 409 {
		t.Errorf("approving a done item: %d", code)
	}
	if code, _ := do(t, ts, "", "POST", "/api/items/nope/approve", ""); code != 404 {
		t.Errorf("unknown item: %d", code)
	}
	if code, _ := do(t, ts, "", "GET", "/api/items/"+id+"/artifacts/..%2Fitem.json", ""); code != 404 {
		t.Errorf("artifact traversal: %d", code)
	}
	_, st := do(t, ts, "", "GET", "/api/state", "")
	if st["stats"].(map[string]any)["done"].(float64) != 1 {
		t.Errorf("stats: %v", st["stats"])
	}
}

func TestConfigEditsValidateBeforeWriting(t *testing.T) {
	ts, f, cfgPath := setup(t, "")
	before, _ := os.ReadFile(cfgPath)
	code, out := do(t, ts, "", "PUT", "/api/config/factory", `{"stages":[{"name":"x","kind":"agent","agent":"ghost"}]}`)
	if code != 400 || !strings.Contains(out["error"].(string), "unknown agent") {
		t.Fatalf("bad blueprint: %d %v", code, out)
	}
	if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
		t.Fatal("a rejected edit must not touch the file")
	}
	code, out = do(t, ts, "", "PUT", "/api/config/factory", `{"wip":3,"stages":[{"name":"review","kind":"agent","agent":"a","pass":"verdict"},{"name":"ship","kind":"human"}]}`)
	if code != 200 {
		t.Fatalf("good blueprint: %d %v", code, out)
	}
	if cfg, _ := f.Config(); cfg.Factory.WIP != 3 || cfg.Factory.Stages[0].Name != "review" {
		t.Error("the foreman should run the new blueprint")
	}
	// The panel shows header names, not values, and sending the
	// placeholder back keeps the stored value.
	_, st := do(t, ts, "", "GET", "/api/state", "")
	if b, _ := json.Marshal(st["agents"]); strings.Contains(string(b), "secret-value") {
		t.Fatal("header values must never reach the panel")
	}
	if code, out := do(t, ts, "", "PUT", "/api/config/agents/a", `{"type":"cli","command":["true"],"headers":{"X-Key":"(set)"},"max_concurrency":2}`); code != 200 {
		t.Fatalf("edit agent: %d %v", code, out)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Agents["a"].Headers["X-Key"] != "secret-value" || cfg.Agents["a"].MaxConcurrency != 2 {
		t.Errorf("agent after edit: %+v", cfg.Agents["a"])
	}
	if b, _ := os.ReadFile(cfgPath); !strings.Contains(string(b), "x_keep") {
		t.Error("unknown config keys must survive panel edits")
	}
	if code, _ := do(t, ts, "", "DELETE", "/api/config/agents/a", ""); code != 400 {
		t.Error("deleting an agent the roles use must fail validation")
	}
	if code, _ := do(t, ts, "", "PUT", "/api/config/agents/b%20c", `{"type":"cli","command":["x"]}`); code != 400 {
		t.Error("agent names with spaces must be refused")
	}
}

func TestLineStopAndEvents(t *testing.T) {
	ts, _, _ := setup(t, "")
	req, _ := http.NewRequest("GET", ts.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	time.Sleep(50 * time.Millisecond)
	code, out := do(t, ts, "", "POST", "/api/line/stop", "")
	if code != 200 || out["stopped"] != true {
		t.Fatalf("stop: %d %v", code, out)
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case l := <-lines:
			if strings.HasPrefix(l, "data:") && strings.Contains(l, `"stopped"`) {
				return
			}
		case <-deadline:
			t.Fatal("no stop event on the stream")
		}
	}
}

func TestHardwarePlan(t *testing.T) {
	ts, _, _ := setup(t, "")
	code, out := do(t, ts, "", "GET", "/api/hardware", "")
	if code != 200 || out["plan"] == nil {
		t.Fatalf("%d %v", code, out)
	}
	if out["plan"].(map[string]any)["backend"] != "ollama" {
		t.Errorf("a GPU-less box should get ollama: %v", out["plan"])
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting")
}

// The console runs an agent on its own branch, never in the checkout, and
// reports the diff it committed.
func TestConsoleRunsOnItsOwnBranch(t *testing.T) {
	ts, f, _ := setup(t, "")
	code, out := do(t, ts, "", "POST", "/api/console", `{"agent":"writer","task":"say hello","check":"none"}`)
	if code != 200 {
		t.Fatalf("start: %d %v", code, out)
	}
	id := out["id"].(string)
	var got map[string]any
	waitFor(t, func() bool { _, got = do(t, ts, "", "GET", "/api/console/"+id, ""); return got["status"] != "running" })
	if got["status"] != "done" || got["committed"] != true || !strings.Contains(got["diff"].(string), "+hello") {
		t.Fatalf("session: %v", got)
	}
	if !strings.HasPrefix(got["branch"].(string), "relay/console/") || strings.TrimSpace(got["output"].(string)) != "wrote hello.txt" {
		t.Errorf("branch %v output %q", got["branch"], got["output"])
	}
	if _, err := os.Stat(filepath.Join(f.Repo, "hello.txt")); err == nil {
		t.Error("the console must not write into the checkout")
	}
	_, list := do(t, ts, "", "GET", "/api/console", "")
	if list == nil {
		t.Error("the session list should load")
	}
	if code, _ := do(t, ts, "", "POST", "/api/console", `{"agent":"ghost","task":"x"}`); code != 400 {
		t.Errorf("unknown agent: %d", code)
	}
	if code, _ := do(t, ts, "", "POST", "/api/console", `{"task":"  "}`); code != 400 {
		t.Errorf("empty task: %d", code)
	}
}

func TestItemDiffAndActivity(t *testing.T) {
	ts, f, _ := setup(t, "")
	_, it := do(t, ts, "", "POST", "/api/items", `{"title":"Diffed"}`)
	id := it["id"].(string)
	if _, out := do(t, ts, "", "GET", "/api/items/"+id+"/diff", ""); out["diff"] != "" {
		t.Errorf("an item with no branch has no diff: %v", out)
	}
	f.Store.Log(id, factory.Activity{Stage: "build", Source: "relay", Text: "task t1: running -> merged"})
	req, _ := http.NewRequest("GET", ts.URL+"/api/items/"+id+"/activity", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var lines []factory.Activity
	json.NewDecoder(resp.Body).Decode(&lines)
	resp.Body.Close()
	if len(lines) != 1 || lines[0].Text != "task t1: running -> merged" {
		t.Fatalf("activity: %+v", lines)
	}
	resp, _ = http.Get(ts.URL + "/api/activity")
	var recent []factory.ItemActivity
	json.NewDecoder(resp.Body).Decode(&recent)
	resp.Body.Close()
	if len(recent) != 1 || recent[0].Item != id {
		t.Fatalf("recent: %+v", recent)
	}
}
