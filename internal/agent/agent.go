// Package agent defines the one contract every coding agent implements.
// Anything that can take a prompt and work inside a directory is an agent.
//
//	agent.go          the Agent interface, Request, Result, and Func for tests
//	cli.go            any headless CLI agent: Claude Code, Codex, OpenCode, Aider
//	bedrock.go        any Amazon Bedrock Converse model, e.g. Ergo, Claude, Nova, Kimi
//	openai.go         any OpenAI-compatible server: OpenAI, OpenRouter, Groq, Ollama, vLLM
//	harness.go        relay's agent loop for API models: turns, repair, checks
//	tools.go          the sandboxed file and shell tools API-driven models call
//	search.go         edit_file, grep and find_files
//	repair.go         recovering tool calls open models get slightly wrong
//	context.go        keeping a long task inside the model's context window
//	bedrock_tools.go  translating the conversation to and from the Bedrock API
package agent

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Request is one unit of work handed to an agent.
type Request struct {
	Role   string // planner, worker, escalation, verifier
	Task   string // the task ID, when the call is for one
	Prompt string
	Dir    string // working directory the agent may read and edit
	// Spend, if set, is called by agents that run several model turns per
	// call (Bedrock, OpenAI-compatible) with the call's cost so far, after
	// every turn. A non-nil error stops the call there; the agent returns it
	// wrapped. This is how a budget holds inside a long tool loop.
	Spend func(costUSD float64) error
	// Check, if set, runs the project's checks (build, tests) in Dir. relay's
	// own harness calls it when the model says it is done after changing
	// files, and hands a failure back to the model to fix, so most broken
	// attempts are repaired inside one call. CLI agents ignore it.
	Check func(ctx context.Context) (output string, ok bool)
	// Trace, if set, receives each step of relay's harness as it happens.
	Trace func(HarnessEvent)
	// Require, if set, reads the model's final answer. A non-empty return
	// is sent back to the model, at most twice, for an answer that lacks
	// something the caller needs (a review without its VERDICT line). It
	// is far cheaper than rerunning the whole call. CLI agents ignore it.
	Require func(answer string) (followUp string)
}

// Timed limits every call to an agent to D. A call that hits the limit fails
// with an error that wraps ErrTimeout (a transport failure).
type Timed struct {
	Agent
	D time.Duration
}

func (t Timed) Run(ctx context.Context, req Request) (Result, error) {
	cctx, cancel := context.WithTimeout(ctx, t.D)
	defer cancel()
	res, err := t.Agent.Run(cctx, req)
	if err != nil && ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("agent %s: %w after %v", t.Name(), ErrTimeout, t.D)
	}
	return res, err
}

// Unwrap returns the wrapped agent.
func (t Timed) Unwrap() Agent { return t.Agent }

// Provider and Model pass through, so traces still describe the model.
func (t Timed) Provider() string {
	if d, ok := t.Agent.(Describer); ok {
		return d.Provider()
	}
	return ""
}
func (t Timed) Model() string {
	if d, ok := t.Agent.(Describer); ok {
		return d.Model()
	}
	return ""
}

// Result is what came back. Token and cost fields are best effort:
// CLI agents usually report zero, API agents fill them in.
type Result struct {
	Output       string
	Duration     time.Duration
	InputTokens  int64
	OutputTokens int64
	CostUSD      float64
	// Harness is what relay's own agent loop did; nil for CLI agents.
	Harness *HarnessStats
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

// Harnessed is implemented by agents that know which agent loop drives
// them: "relay" for relay's own, or the CLI harness's name. The factory's
// stats compare harnesses with it.
type Harnessed interface {
	Harness() string
}

// HarnessOf names the loop behind a, looking through wrappers.
func HarnessOf(a Agent) string {
	for a != nil {
		if h, ok := a.(Harnessed); ok {
			return h.Harness()
		}
		u, ok := a.(interface{ Unwrap() Agent })
		if !ok {
			return ""
		}
		a = u.Unwrap()
	}
	return ""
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
