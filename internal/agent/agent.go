// Package agent defines the one contract every coding agent implements.
// Anything that can take a prompt and work inside a directory is an agent.
//
//	agent.go          the Agent interface, Request, Result, and Func for tests
//	cli.go            any headless CLI agent: Claude Code, Codex, OpenCode, Aider
//	bedrock.go        any Amazon Bedrock Converse model, e.g. Ergo, Claude, Nova, Kimi
//	openai.go         any OpenAI-compatible server: OpenAI, OpenRouter, Groq, Ollama, vLLM
//	tools.go          the sandboxed file and shell tools API-driven models call
//	bedrock_tools.go  translating those tools to and from the Bedrock API
package agent

import (
	"context"
	"time"
)

// Request is one unit of work handed to an agent.
type Request struct {
	Role   string // planner, worker, escalation, verifier
	Prompt string
	Dir    string // working directory the agent may read and edit
}

// Result is what came back. Token and cost fields are best effort:
// CLI agents usually report zero, API agents fill them in.
type Result struct {
	Output       string
	Duration     time.Duration
	InputTokens  int64
	OutputTokens int64
	CostUSD      float64
	// Agent is filled in by the orchestrator: the agent that actually
	// answered, which differs from the one asked when a fallback was used.
	Agent string
}

// Agent is the adapter interface. Add a new agent by implementing this.
type Agent interface {
	Name() string
	Run(ctx context.Context, req Request) (Result, error)
}

// Describer is optionally implemented by agents that know their provider
// and model, so traces can carry the standard gen_ai.provider.name and
// gen_ai.request.model attributes.
type Describer interface {
	Provider() string
	Model() string
}

// Func adapts a plain function into an Agent. Used for tests and quick hooks.
type Func struct {
	ID string
	F  func(ctx context.Context, req Request) (Result, error)
}

func (f Func) Name() string { return f.ID }
func (f Func) Run(ctx context.Context, req Request) (Result, error) {
	start := time.Now()
	r, err := f.F(ctx, req)
	if r.Duration == 0 {
		r.Duration = time.Since(start)
	}
	return r, err
}
