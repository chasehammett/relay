package agent

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fake Messages API: the first reply reads a file, the second edits it
// (cut off once at max_tokens), the last finishes. It checks the headers and
// that tool results come back inside user messages, roles alternating.
func TestAnthropicMessagesLoop(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	var bodies []anthRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "k" || r.Header.Get("anthropic-version") != anthropicVersion {
			t.Errorf("request %s key=%q version=%q", r.URL.Path, r.Header.Get("x-api-key"), r.Header.Get("anthropic-version"))
		}
		var req anthRequest
		json.NewDecoder(r.Body).Decode(&req)
		bodies = append(bodies, req)
		for i := 1; i < len(req.Messages); i++ {
			if req.Messages[i].Role == req.Messages[i-1].Role {
				t.Errorf("turn %d: roles do not alternate", len(bodies))
			}
		}
		var resp map[string]any
		switch len(bodies) {
		case 1:
			resp = map[string]any{"stop_reason": "tool_use", "content": []any{
				map[string]any{"type": "text", "text": "Reading."},
				map[string]any{"type": "tool_use", "id": "tu1", "name": "read_file", "input": map[string]any{"path": "a.txt"}}}}
		case 2:
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "user" || last.Content[0].Type != "tool_result" || last.Content[0].ToolUseID != "tu1" || last.Content[0].Content != "one\n" {
				t.Errorf("tool result not returned: %+v", last)
			}
			resp = map[string]any{"stop_reason": "max_tokens", "content": []any{map[string]any{"type": "text", "text": "I will now edit the"}}}
		case 3:
			resp = map[string]any{"stop_reason": "tool_use", "content": []any{
				map[string]any{"type": "tool_use", "id": "tu2", "name": "edit_file", "input": map[string]any{"path": "a.txt", "old": "one", "new": "two"}}}}
		default:
			resp = map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "Changed one to two."}}}
		}
		resp["usage"] = map[string]any{"input_tokens": 1000, "output_tokens": 100}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	a := &Anthropic{ID: "claude", BaseURL: srv.URL + "/v1", ModelID: "claude-sonnet", APIKey: "k", PriceInMTok: 3, PriceOutMTok: 15}
	res, err := a.Run(context.Background(), Request{Prompt: "make it two", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "two\n" {
		t.Fatalf("file: %q", b)
	}
	if res.Output != "Changed one to two." || res.Harness.Truncated != 1 || res.Harness.Edits != 1 {
		t.Fatalf("output %q stats %+v", res.Output, res.Harness)
	}
	if want := 4 * (1000*3 + 100*15) / 1e6; math.Abs(res.CostUSD-want) > 1e-9 {
		t.Errorf("cost %v, want %v", res.CostUSD, want)
	}
	if bodies[0].MaxTokens != 8192 || len(bodies[0].Tools) == 0 || !strings.Contains(bodies[0].System, "coding agent") {
		t.Errorf("first request: max_tokens %d, %d tools", bodies[0].MaxTokens, len(bodies[0].Tools))
	}
}

func TestAnthropicHTTPErrorIsClassified(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(529)
		w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error"}}`))
	}))
	defer srv.Close()
	a := &Anthropic{ID: "claude", BaseURL: srv.URL, ModelID: "m"}
	_, err := a.Run(context.Background(), Request{Prompt: "x", Dir: t.TempDir()})
	if err == nil || !Retryable(err) {
		t.Fatalf("an overloaded API should be a retryable error: %v", err)
	}
	if d := RetryAfter(err); d.Seconds() != 7 {
		t.Errorf("Retry-After: %v", d)
	}
}
