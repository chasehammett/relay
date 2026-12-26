// Package config loads relay.json and builds agents from it.
//
//	config.go    the schema, defaults, and loading
//	validate.go  one check per section, with deterministic error messages
//	build.go     turning config entries into live agents, shared across roles
//	sample.go    the starter config written by relay init
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type AgentSpec struct {
	Type string `json:"type"` // "cli", "bedrock", "openai" or "anthropic"

	// cli
	Command        []string `json:"command,omitempty"`
	Stdin          bool     `json:"stdin,omitempty"`
	Env            []string `json:"env,omitempty"`
	TimeoutMinutes int      `json:"timeout_minutes,omitempty"`
	Output         string   `json:"output,omitempty"` // "text" (default) or "claude-json"

	// bedrock
	ModelID         string  `json:"model_id,omitempty"`
	Region          string  `json:"region,omitempty"`
	Profile         string  `json:"profile,omitempty"`
	MaxTurns        int     `json:"max_turns,omitempty"`
	MaxTokens       int32   `json:"max_tokens,omitempty"`
	PriceInPerMTok  float64 `json:"price_in_per_mtok,omitempty"`
	PriceOutPerMTok float64 `json:"price_out_per_mtok,omitempty"`
	AllowShell      bool    `json:"allow_shell,omitempty"`
	// ShellEnv names extra environment variables run_command may see. By
	// default it gets only PATH, HOME, locale, proxy and toolchain variables,
	// never API keys or cloud credentials.
	ShellEnv []string `json:"shell_env,omitempty"`

	// openai: any Chat Completions server (OpenAI, OpenRouter, Groq, Ollama,
	// vLLM, ...). model_id, max_turns, max_tokens, prices and allow_shell
	// above apply too. The key is read from the environment, never the file.
	BaseURL   string            `json:"base_url,omitempty"`    // default https://api.openai.com/v1
	APIKeyEnv string            `json:"api_key_env,omitempty"` // default OPENAI_API_KEY for api.openai.com
	Provider  string            `json:"provider,omitempty"`    // for traces: openai, ollama, groq, ...
	Headers   map[string]string `json:"headers,omitempty"`

	// MaxConcurrency caps calls to this agent in flight at once, across every
	// role and factory stage that uses it. Set it to the server's slot count
	// (OLLAMA_NUM_PARALLEL, or vLLM's --max-num-seqs) so relay keeps a local
	// server's batch full without queueing past it. 0: no limit.
	MaxConcurrency int `json:"max_concurrency,omitempty"`

	// Harness is the agent loop that drives an openai agent's model:
	// "relay" (default, relay's own loop), "claude-code" (Claude Code pointed
	// at the server's Anthropic Messages endpoint) or "codex" (Codex pointed
	// at its Responses endpoint). See docs/HARNESS.md.
	Harness string `json:"harness,omitempty"`
	// ContextTokens is the model's context window, so relay's harness
	// compacts the conversation before it fills. Default 32768 for openai
	// agents, 128000 for bedrock.
	ContextTokens int `json:"context_tokens,omitempty"`
	// MaxChecks is how many times relay's harness runs the gates inside one
	// worker call and hands failures back before returning. Default 2;
	// negative turns it off.
	MaxChecks int `json:"max_checks,omitempty"`
}

// DefaultOpenAIURL is used when an openai agent sets no base_url.
const DefaultOpenAIURL = "https://api.openai.com/v1"

type Gate struct {
	Name           string `json:"name"`
	Run            string `json:"run"`
	TimeoutMinutes int    `json:"timeout_minutes,omitempty"`
	// Scope "changed" runs the gate only on what a task touched: {packages}
	// in Run becomes the changed Go packages and {files} the changed files.
	// On the merged result the gate always runs in full ({packages} = ./...,
	// {files} = .). Default "all": run as written every time.
	Scope string `json:"scope,omitempty"`
	// Env names extra environment variables the command may see. A gate runs
	// code an agent wrote, so by default it gets no keys or tokens.
	Env []string `json:"env,omitempty"`
}

// ScopeChanged limits a gate to what a task changed.
const ScopeChanged = "changed"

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
	// MaxTasks caps the plan, so a runaway planner cannot fan out hundreds
	// of agent runs. Default 30. A bigger plan is sent back to the planner.
	MaxTasks int `json:"max_tasks,omitempty"`
	// MaxFixTasks caps the fix tasks a verifier can create in one round.
	// Default 10; the rest are folded into the last one.
	MaxFixTasks int        `json:"max_fix_tasks,omitempty"`
	Resilience  Resilience `json:"resilience,omitempty"`
	Routing     Routing    `json:"routing,omitempty"`
	// Factory, if set, is the blueprint relay serve and relay factory run.
	Factory *Factory `json:"factory,omitempty"`
}

// Routing decides which worker gets each task and each attempt.
type Routing struct {
	// Pool spreads tasks across several worker agents, round robin in plan
	// order. Empty means just roles.worker.
	Pool []string `json:"pool,omitempty"`
	// RotateOnRetry gives each retry of a task to the next pool member, so a
	// task one model is stuck on gets a different model's attempt.
	RotateOnRetry bool `json:"rotate_on_retry,omitempty"`
	// ByDifficulty sends tasks the planner tagged easy, medium or hard to a
	// specific agent, e.g. {"hard": "claude"}. Untagged tasks use the pool.
	ByDifficulty map[string]string `json:"by_difficulty,omitempty"`
}

// Difficulties the planner may assign.
var Difficulties = []string{"easy", "medium", "hard"}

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
	// MaxBackoffSeconds caps any single retry delay, including one a server
	// asks for with Retry-After. Default 60.
	MaxBackoffSeconds float64 `json:"max_backoff_seconds,omitempty"`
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

// MaxBackoff returns the cap on one retry delay, in seconds.
func (r Resilience) MaxBackoff() float64 {
	if r.MaxBackoffSeconds <= 0 {
		return 60
	}
	return r.MaxBackoffSeconds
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
	c, err := Parse(data, filepath.Dir(path))
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse reads a config from bytes; dir is where relative agent commands
// resolve from. A config that parses but fails validation is returned
// along with the error.
func Parse(data []byte, dir string) (*Config, error) {
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	c.defaults()
	c.resolveCommands(dir)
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
	if c.MaxTasks <= 0 {
		c.MaxTasks = 30
	}
	if c.MaxFixTasks <= 0 {
		c.MaxFixTasks = 10
	}
}
