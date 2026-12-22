package config

// Running an openai agent's model under another harness. The model server
// stays the same; only the agent loop around it changes, so the factory's
// stats can compare harnesses on the same model.
//
//	claude-code  Claude Code with ANTHROPIC_BASE_URL at the server. Ollama
//	             (0.14+) and vLLM both serve the Anthropic Messages API.
//	codex        Codex with a custom provider at the server's Responses API
//	             (/v1/responses). vLLM serves it; Ollama does from 0.13.3.

import (
	"fmt"
	"os"
	"strings"

	"github.com/chasehammett/relay/internal/agent"
)

// Harness names.
const (
	HarnessRelay      = "relay"
	HarnessClaudeCode = "claude-code"
	HarnessCodex      = "codex"
)

func validHarness(name string, a AgentSpec) error {
	switch a.Harness {
	case "", HarnessRelay:
		return nil
	case HarnessClaudeCode, HarnessCodex:
		if a.Type != "openai" {
			return fmt.Errorf("agent %s: harness %s needs an openai agent (a model server it can point at)", name, a.Harness)
		}
		if a.BaseURL == "" {
			return fmt.Errorf("agent %s: harness %s needs base_url (the model server)", name, a.Harness)
		}
		return nil
	}
	return fmt.Errorf("agent %s: harness %q is not relay, claude-code or codex", name, a.Harness)
}

// externalHarness builds the CLI agent that runs s's model under Claude Code
// or Codex. Cost comes from the agent's own token prices (0 for a local
// server), never from the CLI's price table, which does not know the model.
func externalHarness(name string, s AgentSpec) (agent.Agent, error) {
	key := "local"
	if s.APIKeyEnv != "" {
		if key = os.Getenv(s.APIKeyEnv); key == "" {
			return nil, fmt.Errorf("agent %s: environment variable %s is not set", name, s.APIKeyEnv)
		}
	}
	price := func(in, out int64) float64 {
		return float64(in)*s.PriceInPerMTok/1e6 + float64(out)*s.PriceOutPerMTok/1e6
	}
	c := &agent.CLI{ID: name, Timeout: agentTimeout(s), Price: price, HarnessName: s.Harness}
	switch s.Harness {
	case HarnessClaudeCode:
		c.Command = ClaudeCodeCommand(s.ModelID)
		c.Output = agent.OutputClaudeJSON
		c.Env = ClaudeCodeEnv(s.BaseURL, s.ModelID, key)
	case HarnessCodex:
		c.Command = CodexCommand(s.BaseURL, s.ModelID)
		c.Env = []string{codexKeyEnv + "=" + key}
	}
	return c, nil
}

// ClaudeCodeCommand runs Claude Code headless on a model.
func ClaudeCodeCommand(model string) []string {
	return []string{"claude", "-p", "--permission-mode", "acceptEdits", "--output-format", "json", "--model", model, agent.PromptPlaceholder}
}

// ClaudeCodeEnv points Claude Code at a server's Anthropic endpoint. The
// base URL loses its /v1: Claude Code adds /v1/messages itself. Every model
// alias maps to the one model, so background calls do not ask the server
// for a Claude model it does not have.
func ClaudeCodeEnv(baseURL, model, key string) []string {
	base := strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")
	return []string{
		"ANTHROPIC_BASE_URL=" + base,
		"ANTHROPIC_AUTH_TOKEN=" + key,
		"ANTHROPIC_API_KEY=",
		"ANTHROPIC_MODEL=" + model,
		"ANTHROPIC_DEFAULT_OPUS_MODEL=" + model,
		"ANTHROPIC_DEFAULT_SONNET_MODEL=" + model,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL=" + model,
		"ANTHROPIC_SMALL_FAST_MODEL=" + model,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	}
}

const codexKeyEnv = "RELAY_CODEX_KEY"

// CodexCommand runs Codex headless against a custom provider at baseURL,
// set entirely with -c overrides so nothing in ~/.codex is changed.
func CodexCommand(baseURL, model string) []string {
	q := func(s string) string { return fmt.Sprintf("%q", s) } // a TOML string
	return []string{"codex", "exec", "--skip-git-repo-check", "-s", "workspace-write", "-m", model,
		"-c", "model_provider=" + q("relay"),
		"-c", "model_providers.relay.name=" + q("relay"),
		"-c", "model_providers.relay.base_url=" + q(strings.TrimRight(baseURL, "/")),
		"-c", "model_providers.relay.wire_api=" + q("responses"),
		"-c", "model_providers.relay.env_key=" + q(codexKeyEnv),
		agent.PromptPlaceholder}
}
