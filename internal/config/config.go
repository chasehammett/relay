// Package config loads relay.json and builds agents from it.
package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/chasehammett/relay/internal/agent"
)

type AgentSpec struct {
	Type string `json:"type"` // "cli" or "bedrock"

	// cli
	Command        []string `json:"command,omitempty"`
	Stdin          bool     `json:"stdin,omitempty"`
	Env            []string `json:"env,omitempty"`
	TimeoutMinutes int      `json:"timeout_minutes,omitempty"`

	// bedrock
	ModelID         string  `json:"model_id,omitempty"`
	Region          string  `json:"region,omitempty"`
	Profile         string  `json:"profile,omitempty"`
	MaxTurns        int     `json:"max_turns,omitempty"`
	MaxTokens       int32   `json:"max_tokens,omitempty"`
	PriceInPerMTok  float64 `json:"price_in_per_mtok,omitempty"`
	PriceOutPerMTok float64 `json:"price_out_per_mtok,omitempty"`
	AllowShell      bool    `json:"allow_shell,omitempty"`
}

type Gate struct {
	Name           string `json:"name"`
	Run            string `json:"run"`
	TimeoutMinutes int    `json:"timeout_minutes,omitempty"`
}

type Roles struct {
	Planner    string `json:"planner"`
	Worker     string `json:"worker"`
	Escalation string `json:"escalation,omitempty"`
	Verifier   string `json:"verifier"`
}

type Config struct {
	Agents             map[string]AgentSpec `json:"agents"`
	Roles              Roles                `json:"roles"`
	Gates              []Gate               `json:"gates"`
	MaxAttempts        int                  `json:"max_attempts"`        // worker tries per task
	EscalationAttempts int                  `json:"escalation_attempts"` // stronger agent tries after that
	Parallel           int                  `json:"parallel"`            // workers at once
	MaxRounds          int                  `json:"max_rounds"`          // verify -> fix -> verify cycles
	BudgetUSD          float64              `json:"budget_usd,omitempty"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.defaults()
	return &c, c.Validate()
}

func (c *Config) defaults() {
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 3
	}
	if c.EscalationAttempts < 0 {
		c.EscalationAttempts = 0
	} else if c.EscalationAttempts == 0 && c.Roles.Escalation != "" {
		c.EscalationAttempts = 1
	}
	if c.Parallel <= 0 {
		c.Parallel = 3
	}
	if c.MaxRounds <= 0 {
		c.MaxRounds = 2
	}
}

func (c *Config) Validate() error {
	for role, name := range map[string]string{"planner": c.Roles.Planner, "worker": c.Roles.Worker, "verifier": c.Roles.Verifier} {
		if name == "" {
			return fmt.Errorf("roles.%s is required", role)
		}
		if _, ok := c.Agents[name]; !ok {
			return fmt.Errorf("roles.%s refers to unknown agent %q", role, name)
		}
	}
	if c.Roles.Escalation != "" {
		if _, ok := c.Agents[c.Roles.Escalation]; !ok {
			return fmt.Errorf("roles.escalation refers to unknown agent %q", c.Roles.Escalation)
		}
	}
	for name, a := range c.Agents {
		switch a.Type {
		case "cli":
			if len(a.Command) == 0 {
				return fmt.Errorf("agent %s: cli agents need a command", name)
			}
		case "bedrock":
			if a.ModelID == "" {
				return fmt.Errorf("agent %s: bedrock agents need model_id", name)
			}
		default:
			return fmt.Errorf("agent %s: unknown type %q (want cli or bedrock)", name, a.Type)
		}
	}
	return nil
}

// Build turns a spec into a live agent.
func Build(ctx context.Context, name string, s AgentSpec) (agent.Agent, error) {
	switch s.Type {
	case "cli":
		return &agent.CLI{ID: name, Command: s.Command, Stdin: s.Stdin, Env: s.Env,
			Timeout: time.Duration(s.TimeoutMinutes) * time.Minute}, nil
	case "bedrock":
		client, err := agent.NewBedrockClient(ctx, s.Region, s.Profile)
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", name, err)
		}
		return &agent.Bedrock{ID: name, ModelID: s.ModelID, Client: client, MaxTurns: s.MaxTurns,
			MaxTokens: s.MaxTokens, PriceInMTok: s.PriceInPerMTok, PriceOutMT: s.PriceOutPerMTok,
			AllowShell: s.AllowShell}, nil
	}
	return nil, fmt.Errorf("agent %s: unknown type %q", name, s.Type)
}

// Sample is written by `relay init`.
const Sample = `{
  "agents": {
    "claude": {
      "type": "cli",
      "command": ["claude", "-p", "--permission-mode", "acceptEdits", "{prompt}"],
      "timeout_minutes": 30
    },
    "ergo": {
      "type": "bedrock",
      "model_id": "PASTE_ERGO_MODEL_OR_INFERENCE_PROFILE_ID_FROM_BEDROCK_CONSOLE",
      "region": "us-east-1",
      "price_in_per_mtok": 1.0,
      "price_out_per_mtok": 3.0,
      "max_turns": 60,
      "allow_shell": true
    },
    "codex": {
      "type": "cli",
      "command": ["codex", "exec", "--full-auto", "{prompt}"],
      "timeout_minutes": 30
    }
  },
  "roles": {
    "planner": "claude",
    "worker": "ergo",
    "escalation": "claude",
    "verifier": "claude"
  },
  "gates": [
    { "name": "build", "run": "go build ./..." },
    { "name": "test",  "run": "go test ./..." }
  ],
  "max_attempts": 3,
  "escalation_attempts": 1,
  "parallel": 3,
  "max_rounds": 2,
  "budget_usd": 10
}
`
