package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptedServer answers each request with the next handler; it records the
// number of messages each request carried.
type scriptedServer struct {
	mu    sync.Mutex
	steps []func(w http.ResponseWriter)
	sizes []int
}

func (s *scriptedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Messages []json.RawMessage `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	s.mu.Lock()
	n := len(s.sizes)
	s.sizes = append(s.sizes, len(req.Messages))
	s.mu.Unlock()
	if n >= len(s.steps) {
		http.Error(w, "script ran out", 500)
		return
	}
	s.steps[n](w)
}

func chat(msg map[string]any) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		msg["role"] = "assistant"
		finish := "stop"
		if _, ok := msg["tool_calls"]; ok {
			finish = "tool_calls"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5}})
	}
}

func status(code int, retryAfter string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		http.Error(w, `{"error":{"message":"busy"}}`, code)
	}
}

func fastTurnRetries(t *testing.T) {
	old, oldWait := turnBackoff, turnMaxWait
	turnBackoff, turnMaxWait = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { turnBackoff, turnMaxWait = old, oldWait })
}

// A 429 and a 500 in the middle of a task are retried in place: the same
// conversation is sent again and the task finishes in one call. Found by
// the multi-agent simulation (examples/sim, flaky-provider): before, one
// bad turn failed the call and the task started over.
func TestTransientTurnErrorsRetryInPlace(t *testing.T) {
	fastTurnRetries(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644)
	srv := &scriptedServer{steps: []func(http.ResponseWriter){
		chat(toolCallMsg("read_file", `{"path":"a.txt"}`)),
		status(429, "0"),
		status(500, ""),
		chat(map[string]any{"content": "Read it; nothing to change."}),
	}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	var events []string
	o := &OpenAI{ID: "m", BaseURL: ts.URL, ModelID: "m"}
	res, err := o.Run(context.Background(), Request{Prompt: "read a.txt", Dir: dir, Trace: func(e HarnessEvent) { events = append(events, e.Kind) }})
	if err != nil {
		t.Fatal(err)
	}
	if res.Harness.Retries != 2 || !strings.Contains(res.Output, "nothing to change") {
		t.Errorf("retries %d, output %q", res.Harness.Retries, res.Output)
	}
	if srv.sizes[1] != srv.sizes[2] || srv.sizes[2] != srv.sizes[3] || srv.sizes[1] <= srv.sizes[0] {
		t.Errorf("each retry should resend the same conversation: message counts %v", srv.sizes)
	}
	if !strings.Contains(strings.Join(events, ","), "retry,retry") {
		t.Errorf("retries are traced: %v", events)
	}
}

// The first turn is not retried in place (there is nothing to keep, and a
// dead endpoint should reach the fallback quickly), nor is a 400.
func TestTurnRetriesSkipFirstTurnAndPermanentErrors(t *testing.T) {
	fastTurnRetries(t)
	srv := &scriptedServer{steps: []func(http.ResponseWriter){status(503, "")}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	o := &OpenAI{ID: "m", BaseURL: ts.URL, ModelID: "m"}
	if _, err := o.Run(context.Background(), Request{Prompt: "x", Dir: t.TempDir()}); err == nil || len(srv.sizes) != 1 {
		t.Errorf("first-turn 503: err %v after %d requests, want an error after 1", err, len(srv.sizes))
	}

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o644)
	srv = &scriptedServer{steps: []func(http.ResponseWriter){chat(toolCallMsg("read_file", `{"path":"a.txt"}`)), status(400, "")}}
	ts2 := httptest.NewServer(srv)
	defer ts2.Close()
	o = &OpenAI{ID: "m", BaseURL: ts2.URL, ModelID: "m"}
	if _, err := o.Run(context.Background(), Request{Prompt: "x", Dir: dir}); err == nil || len(srv.sizes) != 2 {
		t.Errorf("a 400 is not retried: err %v after %d requests", err, len(srv.sizes))
	}

	srv = &scriptedServer{steps: []func(http.ResponseWriter){chat(toolCallMsg("read_file", `{"path":"a.txt"}`)), status(502, ""), status(502, ""), status(502, ""), status(502, "")}}
	ts3 := httptest.NewServer(srv)
	defer ts3.Close()
	o = &OpenAI{ID: "m", BaseURL: ts3.URL, ModelID: "m"}
	if _, err := o.Run(context.Background(), Request{Prompt: "x", Dir: dir}); err == nil || len(srv.sizes) != 2+turnRetries {
		t.Errorf("retries stop after %d: err %v after %d requests", turnRetries, err, len(srv.sizes))
	}
}

// Require sends one follow-up for an answer missing what the caller needs,
// in the same conversation.
func TestRequireAsksAgainInTheSameCall(t *testing.T) {
	srv := &scriptedServer{steps: []func(http.ResponseWriter){
		chat(map[string]any{"content": "Looks fine to me."}),
		chat(map[string]any{"content": "Looks fine to me.\n\nVERDICT: PASS"}),
	}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	o := &OpenAI{ID: "m", BaseURL: ts.URL, ModelID: "m"}
	asked := 0
	res, err := o.Run(context.Background(), Request{Prompt: "review", Dir: t.TempDir(), Require: func(a string) string {
		if strings.Contains(a, "VERDICT") {
			return ""
		}
		asked++
		return "Add a verdict."
	}})
	if err != nil || !strings.HasSuffix(res.Output, "VERDICT: PASS") || asked != 1 || res.Harness.Required != 1 || srv.sizes[1] != srv.sizes[0]+2 {
		t.Errorf("err %v, asked %d, required %d, sizes %v, output %q", err, asked, res.Harness.Required, srv.sizes, res.Output)
	}

	// It gives up after two follow-ups and returns what it has.
	srv = &scriptedServer{steps: []func(http.ResponseWriter){chat(map[string]any{"content": "a"}), chat(map[string]any{"content": "b"}), chat(map[string]any{"content": "c"})}}
	ts2 := httptest.NewServer(srv)
	defer ts2.Close()
	o = &OpenAI{ID: "m", BaseURL: ts2.URL, ModelID: "m"}
	res, err = o.Run(context.Background(), Request{Prompt: "review", Dir: t.TempDir(), Require: func(string) string { return "again" }})
	if err != nil || res.Output != "c" || len(srv.sizes) != 3 {
		t.Errorf("err %v, output %q after %d requests", err, res.Output, len(srv.sizes))
	}
}
