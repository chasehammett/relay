package agent

// OpenAI-compatible adapter: any server that speaks the Chat Completions API
// with tool calling. That covers OpenAI itself and the many services and
// local servers that copy its API: OpenRouter, Groq, Together, Fireworks,
// DeepSeek, Mistral, and local Ollama, vLLM or LM Studio.
//
// The model works through the same sandboxed tools as the Bedrock adapter
// (tools.go). Network errors and non-2xx responses are returned as errors so
// relay's resilience layer can retry them or fall back to another agent.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type OpenAI struct {
	ID         string
	BaseURL    string // e.g. https://api.openai.com/v1 or http://localhost:11434/v1
	ModelID    string
	APIKey     string // empty for local servers that need none
	ProviderID string // gen_ai.provider.name for traces, e.g. "openai", "ollama", "groq"
	Headers    map[string]string
	HTTP       *http.Client

	MaxTurns     int
	MaxTokens    int // sent only when set; servers disagree on the default field
	PriceInMTok  float64
	PriceOutMTok float64
	AllowShell   bool
	CmdTimeout   time.Duration
	ShellEnv     []string // extra variables run_command may see
}

func (o *OpenAI) Name() string { return o.ID }

// Provider and Model implement Describer for tracing.
func (o *OpenAI) Provider() string {
	if o.ProviderID != "" {
		return o.ProviderID
	}
	return "openai"
}
func (o *OpenAI) Model() string { return o.ModelID }

// Wire types: only the fields relay uses.
type chatMessage struct {
	Role       string         `json:"role"`
	Content    *string        `json:"content"`
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatRequest struct {
	Model     string        `json:"model"`
	Messages  []chatMessage `json:"messages"`
	Tools     []chatTool    `json:"tools,omitempty"`
	MaxTokens int           `json:"max_tokens,omitempty"`
}

type chatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type chatResponse struct {
	Choices []struct {
		Message      chatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

func text(s string) *string { return &s }

func (o *OpenAI) tools() []chatTool {
	var out []chatTool
	for _, s := range toolSpecs(o.AllowShell) {
		var t chatTool
		t.Type = "function"
		t.Function.Name, t.Function.Description, t.Function.Parameters = s.Name, s.Description, s.Schema
		out = append(out, t)
	}
	return out
}

func (o *OpenAI) Run(ctx context.Context, req Request) (Result, error) {
	start := time.Now()
	var res Result
	finish := func(err error) (Result, error) {
		res.Duration = time.Since(start)
		res.CostUSD = o.cost(res)
		return res, err
	}
	maxTurns := o.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 60
	}
	msgs := []chatMessage{
		{Role: "system", Content: text(bedrockSystem)},
		{Role: "user", Content: text(req.Prompt)},
	}
	tools := o.tools()
	for turn := 0; turn < maxTurns; turn++ {
		resp, err := o.complete(ctx, chatRequest{Model: o.ModelID, Messages: msgs, Tools: tools, MaxTokens: o.MaxTokens})
		if err != nil {
			return finish(fmt.Errorf("agent %s: %w", o.ID, err))
		}
		res.InputTokens += resp.Usage.PromptTokens
		res.OutputTokens += resp.Usage.CompletionTokens
		if req.Spend != nil {
			if err := req.Spend(o.cost(res)); err != nil {
				return finish(fmt.Errorf("agent %s: stopped after turn %d: %w", o.ID, turn+1, err))
			}
		}
		if len(resp.Choices) == 0 {
			return finish(fmt.Errorf("agent %s: response had no choices", o.ID))
		}
		msg := resp.Choices[0].Message
		msg.Role = "assistant"
		msgs = append(msgs, msg)
		if len(msg.ToolCalls) == 0 {
			if msg.Content != nil {
				res.Output = *msg.Content
			}
			return finish(nil)
		}
		for _, call := range msg.ToolCalls {
			msgs = append(msgs, chatMessage{Role: "tool", ToolCallID: call.ID, Content: text(o.runTool(ctx, req.Dir, call))})
		}
	}
	return finish(fmt.Errorf("agent %s: hit max turns (%d)", o.ID, maxTurns))
}

func (o *OpenAI) runTool(ctx context.Context, dir string, call chatToolCall) string {
	var in map[string]any
	if strings.TrimSpace(call.Function.Arguments) != "" {
		if err := json.Unmarshal([]byte(call.Function.Arguments), &in); err != nil {
			return "error: arguments are not valid JSON: " + err.Error()
		}
	}
	out, err := execTool(ctx, dir, call.Function.Name, in, o.AllowShell, o.CmdTimeout, o.ShellEnv)
	if err != nil {
		return "error: " + err.Error()
	}
	return Tail(out, 30000)
}

func (o *OpenAI) complete(ctx context.Context, body chatRequest) (*chatResponse, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(o.BaseURL, "/") + "/chat/completions"
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	if o.APIKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	for k, v := range o.Headers {
		hreq.Header.Set(k, v)
	}
	client := o.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	hresp, err := client.Do(hreq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = hresp.Body.Close() }() // read fully above; nothing to flush
	raw, err := io.ReadAll(io.LimitReader(hresp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if hresp.StatusCode/100 != 2 {
		return nil, newHTTPError(hresp, url, string(raw))
	}
	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	return &out, nil
}

func (o *OpenAI) cost(r Result) float64 {
	return float64(r.InputTokens)*o.PriceInMTok/1e6 + float64(r.OutputTokens)*o.PriceOutMTok/1e6
}
