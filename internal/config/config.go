// Package config loads relay.json and builds agents from it.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	Resilience         Resilience           `json:"resilience,omitempty"`
}

// Resilience controls how relay survives agents that crash, time out or
// return errors. It applies to every role.
type Resilience struct {
	// CallRetries is how many extra times a failed agent call is retried
	// before moving to the agent's fallback. Default 2; set 0 to disable.
	CallRetries *int `json:"call_retries,omitempty"`
	// BackoffSeconds is the delay before the first retry. It doubles on each
	// retry, with jitter. Default 2.
	BackoffSeconds float64 `json:"backoff_seconds,omitempty"`
	// BreakerThreshold is how many consecutive failures take an agent out of
	// the rest of the run, so a dead endpoint stops costing time. Default 3.
	BreakerThreshold int `json:"breaker_threshold,omitempty"`
	// Fallbacks maps an agent to the agent used when it keeps failing,
	// e.g. {"ergo": "claude"}. Chains are followed; cycles are rejected.
	Fallbacks map[string]string `json:"fallbacks,omitempty"`
}

// Retries returns the configured call retries, or the default.
func (r Resilience) Retries() int {
	if r.CallRetries == nil {
		return 2
	}
	return max(0, *r.CallRetries)
}

// Backoff returns the first retry delay in seconds.
func (r Resilience) Backoff() float64 {
	if r.BackoffSeconds <= 0 {
		return 2
	}
	return r.BackoffSeconds
}

// Threshold returns the circuit-breaker threshold.
func (r Resilience) Threshold() int {
	if r.BreakerThreshold <= 0 {
		return 3
	}
	return r.BreakerThreshold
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
	c.resolveCommands(filepath.Dir(path))
	return &c, c.Validate()
}

// resolveCommands makes "./x" and "../x" agent commands relative to the
// config file, not to whichever worktree the agent happens to run in.
func (c *Config) resolveCommands(dir string) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return
	}
	for name, a := range c.Agents {
		if a.Type == "cli" && len(a.Command) > 0 &&
			(strings.HasPrefix(a.Command[0], "./") || strings.HasPrefix(a.Command[0], "../")) {
			cmd := append([]string(nil), a.Command...)
			cmd[0] = filepath.Join(abs, cmd[0])
			a.Command = cmd
			c.Agents[name] = a
		}
	}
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
	for from, to := range c.Resilience.Fallbacks {
		if _, ok := c.Agents[from]; !ok {
			return fmt.Errorf("resilience.fallbacks: unknown agent %q", from)
		}
		if _, ok := c.Agents[to]; !ok {
			return fmt.Errorf("resilience.fallbacks: %s falls back to unknown agent %q", from, to)
		}
		seen := map[string]bool{from: true}
		for next, ok := to, true; ok; next, ok = c.Resilience.Fallbacks[next] {
			if seen[next] {
				return fmt.Errorf("resilience.fallbacks: cycle through %q", next)
			}
			seen[next] = true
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
