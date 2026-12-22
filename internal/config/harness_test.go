package config

import (
	"context"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/agent"
)

func TestHarnessValidation(t *testing.T) {
	for want, spec := range map[string]AgentSpec{
		"needs an openai agent": {Type: "bedrock", ModelID: "m", Harness: HarnessCodex},
		"needs base_url":        {Type: "openai", ModelID: "m", Harness: HarnessClaudeCode},
		"is not relay":          {Type: "openai", ModelID: "m", BaseURL: "http://x/v1", Harness: "aider"},
	} {
		c := &Config{Agents: map[string]AgentSpec{"a": spec}, Roles: Roles{Planner: "a", Worker: "a", Verifier: "a"}}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

// The external harnesses point the CLI at the model server and price the
// call from the agent's own token prices, not the CLI's table.
func TestExternalHarnessCommands(t *testing.T) {
	cc, err := Build(context.Background(), "local", AgentSpec{Type: "openai", BaseURL: "http://gpu:11434/v1/", ModelID: "qwen3-coder:30b", Harness: HarnessClaudeCode})
	if err != nil {
		t.Fatal(err)
	}
	if agent.HarnessOf(cc) != HarnessClaudeCode {
		t.Errorf("harness = %q", agent.HarnessOf(cc))
	}
	cli := cc.(agent.Timed).Agent.(*agent.CLI)
	env := strings.Join(cli.Env, " ")
	for _, want := range []string{"ANTHROPIC_BASE_URL=http://gpu:11434 ", "ANTHROPIC_AUTH_TOKEN=local", "ANTHROPIC_DEFAULT_HAIKU_MODEL=qwen3-coder:30b"} {
		if !strings.Contains(env+" ", want) {
			t.Errorf("claude-code env lacks %q: %s", want, env)
		}
	}
	if cli.Output != agent.OutputClaudeJSON || cli.Price == nil || cli.Price(1e6, 1e6) != 0 {
		t.Error("claude-code should parse JSON output and price a local model at $0")
	}
	cx, err := Build(context.Background(), "local", AgentSpec{Type: "openai", BaseURL: "http://gpu:8000/v1", ModelID: "qwen3-coder-30b", Harness: HarnessCodex})
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(cx.(agent.Timed).Agent.(*agent.CLI).Command, " ")
	for _, want := range []string{"codex exec", `model_providers.relay.base_url="http://gpu:8000/v1"`, `wire_api="responses"`, "-m qwen3-coder-30b", "{prompt}"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("codex command lacks %q: %s", want, cmd)
		}
	}
}
