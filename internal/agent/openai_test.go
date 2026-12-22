package agent

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeOpenAI is an httptest server that speaks Chat Completions. It replays
// scripted assistant messages and records every request it receives.
type fakeOpenAI struct {
	mu       sync.Mutex
	replies  []string // raw JSON of each response body
	requests []chatRequest
	headers  []http.Header
	status   int
}

func (f *fakeOpenAI) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		var req chatRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("request is not JSON: %v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, req)
		f.headers = append(f.headers, r.Header.Clone())
		if f.status != 0 {
			w.WriteHeader(f.status)
			io.WriteString(w, `{"error":{"message":"overloaded"}}`)
			return
		}
		reply := f.replies[0]
		if len(f.replies) > 1 {
			f.replies = f.replies[1:]
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, reply)
	}
}

func toolReply(id, name, args string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"finish_reason": "tool_calls",
			"message": map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
				"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args},
			}}},
		}},
		"usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 100},
	})
	return string(b)
}

func textReply(s string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": s}}},
		"usage":   map[string]any{"prompt_tokens": 2000, "completion_tokens": 50},
	})
	return string(b)
}

func TestOpenAIToolLoop(t *testing.T) {
	f := &fakeOpenAI{replies: []string{
		toolReply("c1", "write_file", `{"path":"pkg/a.go","content":"package pkg\n"}`),
		toolReply("c2", "read_file", `{"path":"../../etc/passwd"}`),
		toolReply("c3", "run_command", `{"command":"ls pkg"}`),
		toolReply("c4", "read_file", `not json`),
		textReply("wrote pkg/a.go"),
	}}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	dir := t.TempDir()
	o := &OpenAI{ID: "gpt", BaseURL: srv.URL + "/v1/", ModelID: "gpt-x", APIKey: "sk-test",
		Headers: map[string]string{"X-Title": "relay"}, PriceInMTok: 1, PriceOutMTok: 3, AllowShell: true, MaxTokens: 4096}
	res, err := o.Run(context.Background(), Request{Prompt: "do it", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "wrote pkg/a.go" {
		t.Fatalf("output %q", res.Output)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "pkg/a.go")); string(b) != "package pkg\n" {
		t.Fatalf("file %q", b)
	}
	// 4 tool turns of 1000/100 plus a final 2000/50, at $1/$3 per Mtok
	if res.InputTokens != 6000 || res.OutputTokens != 450 || math.Abs(res.CostUSD-0.00735) > 1e-12 {
		t.Fatalf("usage %d/%d $%v", res.InputTokens, res.OutputTokens, res.CostUSD)
	}

	first := f.requests[0]
	if first.Model != "gpt-x" || first.MaxTokens != 4096 || len(first.Tools) != len(toolSpecs(true)) || first.Tools[0].Type != "function" {
		t.Fatalf("first request %+v", first)
	}
	if first.Messages[0].Role != "system" || *first.Messages[1].Content != "do it" {
		t.Fatal("system and user messages missing")
	}
	h := f.headers[0]
	if h.Get("Authorization") != "Bearer sk-test" || h.Get("X-Title") != "relay" {
		t.Fatalf("headers %v", h)
	}

	// The final request carries the whole conversation: each assistant tool
	// call followed by a tool message answering that call id.
	last := f.requests[len(f.requests)-1].Messages
	results := map[string]string{}
	for i, m := range last {
		if m.Role == "tool" {
			if prev := last[i-1]; prev.Role != "assistant" && prev.Role != "tool" {
				t.Errorf("tool message not preceded by the assistant call")
			}
			results[m.ToolCallID] = *m.Content
		}
	}
	if !strings.Contains(results["c2"], "escapes") {
		t.Errorf("path escape not refused: %q", results["c2"])
	}
	if !strings.Contains(results["c3"], "a.go") {
		t.Errorf("run_command result: %q", results["c3"])
	}
	if !strings.Contains(results["c4"], "not valid JSON") {
		t.Errorf("bad arguments not reported: %q", results["c4"])
	}
}

func TestOpenAILocalServerNeedsNoKeyOrShell(t *testing.T) {
	f := &fakeOpenAI{replies: []string{toolReply("c1", "run_command", `{"command":"touch pwned"}`), textReply("ok")}}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	dir := t.TempDir()
	o := &OpenAI{ID: "local", BaseURL: srv.URL + "/v1", ModelID: "qwen", ProviderID: "ollama"}
	if _, err := o.Run(context.Background(), Request{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if f.headers[0].Get("Authorization") != "" {
		t.Error("sent an Authorization header with no key configured")
	}
	if len(f.requests[0].Tools) != len(toolSpecs(false)) || f.requests[0].MaxTokens != 0 {
		t.Errorf("tools %d, max_tokens %d", len(f.requests[0].Tools), f.requests[0].MaxTokens)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Fatal("run_command executed without allow_shell")
	}
	if o.Provider() != "ollama" || o.Model() != "qwen" {
		t.Error("describer")
	}
}

// Overload and server errors must surface as errors, so relay's resilience
// layer can retry them or fall back to another agent.
func TestOpenAIHTTPErrorsAreErrors(t *testing.T) {
	f := &fakeOpenAI{status: http.StatusTooManyRequests}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	o := &OpenAI{ID: "gpt", BaseURL: srv.URL + "/v1", ModelID: "m"}
	_, err := o.Run(context.Background(), Request{Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") || !strings.Contains(err.Error(), "overloaded") {
		t.Fatalf("want HTTP 429 error, got %v", err)
	}
}

func TestOpenAIMaxTurns(t *testing.T) {
	f := &fakeOpenAI{replies: []string{toolReply("c", "list_files", `{}`)}}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	o := &OpenAI{ID: "gpt", BaseURL: srv.URL + "/v1", ModelID: "m", MaxTurns: 2}
	if _, err := o.Run(context.Background(), Request{Dir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "max turns") {
		t.Fatalf("got %v", err)
	}
}
