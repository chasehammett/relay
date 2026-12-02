package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpRepo makes a repository with script agents. The worker waits for a
// release file, so the test can observe a run while it is in flight.
func mcpRepo(t *testing.T) (repo, release string) {
	t.Helper()
	tmp := t.TempDir()
	repo, release = filepath.Join(tmp, "repo"), filepath.Join(tmp, "release")
	os.MkdirAll(repo, 0o755)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "Dev"},
		{"config", "user.email", "dev@example.com"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	writeExec(t, filepath.Join(tmp, "p.sh"), "#!/bin/sh\necho '{\"summary\":\"s\",\"tasks\":[{\"id\":\"t1\",\"title\":\"add a.txt\",\"instructions\":\"x\",\"acceptance\":\"y\"}]}'\n")
	writeExec(t, filepath.Join(tmp, "w.sh"), "#!/bin/sh\nwhile [ ! -e "+release+" ]; do sleep 0.05; done\necho a > a.txt\n")
	writeExec(t, filepath.Join(tmp, "v.sh"), "#!/bin/sh\necho '{\"pass\":true,\"summary\":\"done\",\"issues\":[]}'\n")
	cfg := `{"agents":{"p":{"type":"cli","command":["` + tmp + `/p.sh","{prompt}"]},"w":{"type":"cli","command":["` + tmp + `/w.sh","{prompt}"]},"v":{"type":"cli","command":["` + tmp + `/v.sh","{prompt}"]}},"roles":{"planner":"p","worker":"w","verifier":"v"}}`
	os.WriteFile(filepath.Join(repo, "relay.json"), []byte(cfg), 0o644)
	exec.Command("git", "-C", repo, "add", "relay.json").Run()
	exec.Command("git", "-C", repo, "commit", "-qm", "config").Run()
	return repo, release
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var out map[string]any
	if res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		json.Unmarshal(b, &out)
	}
	if res.IsError {
		var msg string
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				msg += tc.Text
			}
		}
		out = map[string]any{"error": msg}
	}
	return out, res.IsError
}

func TestMCPServer(t *testing.T) {
	repo, release := mcpRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	server := newMCPServer(ctx, repo, "")
	if _, err := server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatalf("tools %v %v", tools, err)
	}
	for _, tool := range tools.Tools {
		if tool.InputSchema == nil || tool.Description == "" {
			t.Errorf("%s needs a schema and a description", tool.Name)
		}
	}

	plan, isErr := call(t, cs, "relay_plan", map[string]any{"goal": "add a.txt"})
	if isErr || len(plan["tasks"].([]any)) != 1 {
		t.Fatalf("plan %v", plan)
	}
	if out, isErr := call(t, cs, "relay_run", map[string]any{}); !isErr || !strings.Contains(out["error"].(string), "goal") {
		t.Fatalf("a run without a goal should fail: %v", out)
	}

	started, isErr := call(t, cs, "relay_run", map[string]any{"goal": "add a.txt"})
	if isErr {
		t.Fatalf("run %v", started)
	}
	id := started["run_id"].(string)
	if out, isErr := call(t, cs, "relay_run", map[string]any{"goal": "again"}); !isErr || !strings.Contains(out["error"].(string), "one run at a time") {
		t.Fatalf("a second concurrent run should be refused: %v", out)
	}
	if out, _ := call(t, cs, "relay_status", map[string]any{"run_id": id}); out["running"] != true {
		t.Fatalf("status while running %v", out)
	}

	os.WriteFile(release, nil, 0o644)
	deadline := time.Now().Add(30 * time.Second)
	var final map[string]any
	for time.Now().Before(deadline) {
		final, _ = call(t, cs, "relay_status", map[string]any{"run_id": id})
		if final["running"] == false {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	rep, _ := final["report"].(map[string]any)
	if final["running"] != false || rep == nil || rep["passed"] != true {
		t.Fatalf("final status %v", final)
	}

	list, _ := call(t, cs, "relay_status", nil)
	runs, _ := list["runs"].([]any)
	if len(runs) != 1 || runs[0].(map[string]any)["run_id"] != id || runs[0].(map[string]any)["passed"] != true {
		t.Fatalf("run list %v", list)
	}
	if out, isErr := call(t, cs, "relay_status", map[string]any{"run_id": "../../etc"}); !isErr {
		t.Fatalf("path traversal must be refused: %v", out)
	}
}

// The binary speaks MCP over stdio: a real client launches it and lists tools.
func TestMCPStdio(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "relay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo, _ := mcpRepo(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).
		Connect(ctx, &mcp.CommandTransport{Command: exec.Command(bin, "mcp", "-C", repo)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if init := cs.InitializeResult(); init == nil || init.ServerInfo.Name != "relay" {
		t.Fatalf("server info %+v", init)
	}
	plan, isErr := call(t, cs, "relay_plan", map[string]any{"goal": "add a.txt"})
	if isErr || plan["summary"] != "s" {
		t.Fatalf("plan over stdio %v", plan)
	}
}
