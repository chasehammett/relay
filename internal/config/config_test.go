package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
)

func write(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "relay.json")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSampleIsValid(t *testing.T) {
	c, err := Load(write(t, Sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Roles.Worker != "ergo" || c.EscalationAttempts != 1 || len(c.Gates) != 2 {
		t.Fatalf("unexpected sample: %+v", c)
	}
}

func TestDefaults(t *testing.T) {
	c, err := Load(write(t, `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxAttempts != 3 || c.Parallel != 3 || c.MaxRounds != 2 || c.EscalationAttempts != 0 {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]string{
		"roles.worker is required": `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","verifier":"a"}}`,
		"unknown agent \"nope\"":   `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","worker":"nope","verifier":"a"}}`,
		"need a command":           `{"agents":{"a":{"type":"cli"}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`,
		"need model_id":            `{"agents":{"a":{"type":"bedrock"}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`,
		"unknown type":             `{"agents":{"a":{"type":"http"}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`,
		"roles.escalation refers":  `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","worker":"a","verifier":"a","escalation":"b"}}`,
		"invalid character":        `{nope`,
	}
	for want, body := range cases {
		if _, err := Load(write(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want error containing %q, got %v", want, err)
		}
	}
}

func TestFallbackValidation(t *testing.T) {
	base := `{"agents":{"a":{"type":"cli","command":["x"]},"b":{"type":"cli","command":["y"]}},
	"roles":{"planner":"a","worker":"a","verifier":"a"},"resilience":{"fallbacks":%s}}`
	for body, want := range map[string]string{
		`{"a":"b"}`:         "",
		`{"a":"zz"}`:        "unknown agent",
		`{"zz":"a"}`:        "unknown agent",
		`{"a":"b","b":"a"}`: "cycle",
		`{"a":"a"}`:         "cycle",
	} {
		_, err := Load(write(t, fmt.Sprintf(base, body)))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: got %v, want %q", body, err, want)
		}
	}
}

func TestResilienceDefaults(t *testing.T) {
	var r Resilience
	if r.Retries() != 2 || r.Backoff() != 2 || r.Threshold() != 3 {
		t.Fatalf("%d %v %d", r.Retries(), r.Backoff(), r.Threshold())
	}
	zero := 0
	r.CallRetries = &zero
	if r.Retries() != 0 {
		t.Fatal("explicit 0 must disable retries")
	}
}

func TestRelativeCommandsResolveAgainstConfigDir(t *testing.T) {
	p := write(t, `{"agents":{"a":{"type":"cli","command":["./agent.sh","{prompt}"]},"b":{"type":"cli","command":["claude","-p"]}},
		"roles":{"planner":"a","worker":"b","verifier":"a"}}`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.Agents["a"].Command[0], filepath.Join(filepath.Dir(p), "agent.sh"); got != want {
		t.Errorf("relative command = %q, want %q", got, want)
	}
	if c.Agents["b"].Command[0] != "claude" {
		t.Error("commands on PATH must be left alone")
	}
}

func TestBuildRolesSharesAgentsAndWiresFallbacks(t *testing.T) {
	c, err := Load(write(t, `{"agents":{"strong":{"type":"cli","command":["claude","-p","{prompt}"]},"cheap":{"type":"cli","command":["x"]}},
		"roles":{"planner":"strong","worker":"cheap","escalation":"strong","verifier":"strong"},
		"resilience":{"fallbacks":{"cheap":"strong"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r, err := BuildRoles(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if r.Planner != r.Verifier || r.Planner != r.Escalation || r.Worker.Name() != "cheap" {
		t.Fatal("one config entry must become one shared agent across roles")
	}
	if r.Fallbacks["cheap"] != r.Planner {
		t.Fatal("fallback must reuse the already-built agent")
	}
}

func TestOpenAIAgents(t *testing.T) {
	cfg := func(agent string) string {
		return `{"agents":{"a":` + agent + `},"roles":{"planner":"a","worker":"a","verifier":"a"}}`
	}
	if _, err := Load(write(t, cfg(`{"type":"openai"}`))); err == nil || !strings.Contains(err.Error(), "need model_id") {
		t.Fatalf("missing model_id: %v", err)
	}
	// Hosted OpenAI needs a key from the environment; it is never read from the file.
	t.Setenv("OPENAI_API_KEY", "")
	c, err := Load(write(t, cfg(`{"type":"openai","model_id":"gpt-x"}`)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Build(context.Background(), "a", c.Agents["a"]); err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") {
		t.Fatalf("want missing-key error, got %v", err)
	}
	t.Setenv("OPENAI_API_KEY", "sk-1")
	a, err := Build(context.Background(), "a", c.Agents["a"])
	if err != nil || a.(agent.Timed).Agent.(*agent.OpenAI).APIKey != "sk-1" || a.(agent.Timed).Agent.(*agent.OpenAI).BaseURL != DefaultOpenAIURL {
		t.Fatalf("%+v %v", a, err)
	}
	// A local server needs no key.
	c, _ = Load(write(t, cfg(`{"type":"openai","model_id":"qwen","base_url":"http://localhost:11434/v1","provider":"ollama"}`)))
	a, err = Build(context.Background(), "a", c.Agents["a"])
	if err != nil || a.(agent.Timed).Agent.(*agent.OpenAI).APIKey != "" || a.(agent.Describer).Provider() != "ollama" {
		t.Fatalf("local: %+v %v", a, err)
	}
	// A custom key variable is honoured.
	t.Setenv("GROQ_KEY", "gk")
	c, _ = Load(write(t, cfg(`{"type":"openai","model_id":"m","base_url":"https://api.groq.com/openai/v1","api_key_env":"GROQ_KEY"}`)))
	if a, _ := Build(context.Background(), "a", c.Agents["a"]); a.(agent.Timed).Agent.(*agent.OpenAI).APIKey != "gk" {
		t.Fatal("api_key_env ignored")
	}
}

func TestRoutingValidationAndBuild(t *testing.T) {
	base := `{"agents":{"a":{"type":"cli","command":["x"]},"b":{"type":"cli","command":["y"]}},
	"roles":{"planner":"a","worker":"a","verifier":"a"},"routing":%s}`
	for body, want := range map[string]string{
		`{"pool":["a","b"],"by_difficulty":{"hard":"b"}}`: "",
		`{"pool":["a","zz"]}`:                             "unknown agent",
		`{"by_difficulty":{"brutal":"b"}}`:                "not one of",
		`{"by_difficulty":{"hard":"zz"}}`:                 "unknown agent",
	} {
		_, err := Load(write(t, fmt.Sprintf(base, body)))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: got %v, want %q", body, err, want)
		}
	}
	c, _ := Load(write(t, fmt.Sprintf(base, `{"pool":["a","b"],"by_difficulty":{"hard":"b"}}`)))
	r, err := BuildRoles(context.Background(), c)
	if err != nil || len(r.Pool) != 2 || r.Pool[0] != r.Worker || r.Routes["hard"] != r.Pool[1] {
		t.Fatalf("pool %v routes %v err %v", r.Pool, r.Routes, err)
	}
	c, _ = Load(write(t, fmt.Sprintf(base, `{}`)))
	if r, _ := BuildRoles(context.Background(), c); len(r.Pool) != 1 || r.Pool[0] != r.Worker {
		t.Fatal("with no pool configured, the pool is just the worker")
	}
}

// Every shipped example config must load and validate.
func TestExampleConfigsLoad(t *testing.T) {
	paths, _ := filepath.Glob(filepath.Join("..", "..", "examples", "*", "relay.json"))
	more, _ := filepath.Glob(filepath.Join("..", "..", "examples", "configs", "*.json"))
	paths = append(paths, more...)
	if len(paths) < 5 {
		t.Fatalf("found only %v", paths)
	}
	for _, p := range paths {
		if _, err := Load(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestCLIOutputValidation(t *testing.T) {
	_, err := Load(write(t, `{"agents":{"a":{"type":"cli","command":["x"],"output":"xml"}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`))
	if err == nil || !strings.Contains(err.Error(), "claude-json") {
		t.Fatalf("got %v", err)
	}
}

func TestGateScopeValidation(t *testing.T) {
	base := `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","worker":"a","verifier":"a"},"gates":[%s]}`
	for gate, want := range map[string]string{
		`{"name":"t","run":"go test {packages}","scope":"changed"}`: "",
		`{"name":"t","run":"go test ./...","scope":"changed"}`:      "needs {packages} or {files}",
		`{"name":"t","run":"x","scope":"sometimes"}`:                "not all or changed",
	} {
		_, err := Load(write(t, fmt.Sprintf(base, gate)))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", gate, err)
		}
	}
}
