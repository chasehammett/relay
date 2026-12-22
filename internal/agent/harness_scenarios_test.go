package agent

// Harness scenarios: the ways open-weight models served by vLLM or Ollama
// commonly go wrong, played by a fake OpenAI-compatible server. Each
// scenario passes when the task's file ends up right. This file uses only
// what relay's OpenAI adapter has always had (no harness options), so the
// same scenarios can be run against older versions of relay to measure the
// harness; docs/HARNESS.md has the results.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeModel answers Chat Completions requests from a policy.
type fakeModel struct {
	mu       sync.Mutex
	turn     int
	maxChars int // reject prompts longer than this, like a server's context limit
	policy   func(turn int, req map[string]any) (msg map[string]any, finish string)
}

func (f *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	_ = json.NewDecoder(r.Body).Decode(&req)
	raw, _ := json.Marshal(req["messages"])
	if f.maxChars > 0 && len(raw) > f.maxChars {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"error":{"message":"This model's maximum context length is exceeded (%d characters)"}}`, len(raw))
		return
	}
	f.mu.Lock()
	f.turn++
	n := f.turn
	f.mu.Unlock()
	msg, finish := f.policy(n, req)
	if finish == "" {
		finish = "stop"
		if _, ok := msg["tool_calls"]; ok {
			finish = "tool_calls"
		}
	}
	msg["role"] = "assistant"
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"message": msg, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": len(raw) / 3, "completion_tokens": 20},
	})
}

func toolCallMsg(name, args string) map[string]any {
	return map[string]any{"content": nil, "tool_calls": []any{map[string]any{
		"id": "call_1", "type": "function", "function": map[string]any{"name": name, "arguments": args}}}}
}

func textMsg(s string) map[string]any { return map[string]any{"content": s} }

type scenario struct {
	name   string
	files  map[string]string
	model  func(dir string) *fakeModel
	verify func(dir string) bool
}

const want = "package greet\n\nfunc Hello() string { return \"hello\" }\n"
const start = "package greet\n\nfunc Hello() string { return \"hi\" }\n"

func greetOK(dir string) bool {
	b, _ := os.ReadFile(filepath.Join(dir, "greet.go"))
	return string(b) == want
}

// retrying makes a policy that sends the same broken call up to three
// times, as a weak model does when it does not understand the error, then
// gives up with a text answer.
func retrying(call map[string]any) func(int, map[string]any) (map[string]any, string) {
	return func(n int, _ map[string]any) (map[string]any, string) {
		if n <= 3 {
			return call, ""
		}
		return textMsg("I could not complete the change."), ""
	}
}

func scenarios() []scenario {
	files := map[string]string{"greet.go": start}
	writeArgs := fmt.Sprintf(`{"path": "greet.go", "content": %q}`, want)
	return []scenario{
		{"clean tool calls", files, func(string) *fakeModel {
			return &fakeModel{policy: func(n int, _ map[string]any) (map[string]any, string) {
				if n == 1 {
					return toolCallMsg("write_file", writeArgs), ""
				}
				return textMsg("Done."), ""
			}}
		}, greetOK},
		{"call written as <tool_call> text", files, func(string) *fakeModel {
			return &fakeModel{policy: func(n int, _ map[string]any) (map[string]any, string) {
				if n == 1 {
					return textMsg(`<tool_call>{"name": "write_file", "arguments": ` + writeArgs + `}</tool_call>`), ""
				}
				return textMsg("Done."), ""
			}}
		}, greetOK},
		{"call written as Qwen3-Coder XML", files, func(string) *fakeModel {
			return &fakeModel{policy: func(n int, _ map[string]any) (map[string]any, string) {
				if n == 1 {
					return textMsg("<function=write_file>\n<parameter=path>\ngreet.go\n</parameter>\n<parameter=content>\n" + want + "\n</parameter>\n</function>"), ""
				}
				return textMsg("Done."), ""
			}}
		}, greetOK},
		{"another harness's edit tool (str_replace, old_str)", files, func(string) *fakeModel {
			return &fakeModel{policy: retrying(toolCallMsg("str_replace", `{"file_path": "greet.go", "old_str": "\"hi\"", "new_str": "\"hello\""}`))}
		}, greetOK},
		{"arguments with a trailing comma", files, func(string) *fakeModel {
			return &fakeModel{policy: retrying(toolCallMsg("write_file", `{"path": "greet.go", "content": "`+strings.ReplaceAll(strings.ReplaceAll(want, "\"", `\"`), "\n", `\n`)+`",}`))}
		}, greetOK},
		{"targeted edit instead of a rewrite", files, func(string) *fakeModel {
			return &fakeModel{policy: retrying(toolCallMsg("edit_file", `{"path": "greet.go", "old": "\"hi\"", "new": "\"hello\""}`))}
		}, greetOK},
		{"reply cut off at the token limit", files, func(string) *fakeModel {
			return &fakeModel{policy: func(n int, _ map[string]any) (map[string]any, string) {
				switch n {
				case 1:
					return textMsg("I will update Hello so that it returns the longer greet"), "length"
				case 2:
					return toolCallMsg("write_file", writeArgs), ""
				}
				return textMsg("Done."), ""
			}}
		}, greetOK},
		{"long task, server context limit", longFiles(), func(string) *fakeModel {
			read := 0
			return &fakeModel{maxChars: 150000, policy: func(_ int, req map[string]any) (map[string]any, string) {
				if req["tools"] == nil { // the harness asked for a progress summary
					return textMsg(fmt.Sprintf("Done: read %d of 10 files. Still to do: the rest, then write total.txt.", read)), ""
				}
				if read < 10 {
					read++
					return toolCallMsg("read_file", fmt.Sprintf(`{"path": "part%d.txt"}`, read)), ""
				}
				if read == 10 {
					read++
					return toolCallMsg("write_file", `{"path": "total.txt", "content": "10 parts\n"}`), ""
				}
				return textMsg("Wrote total.txt."), ""
			}}
		}, func(dir string) bool {
			b, _ := os.ReadFile(filepath.Join(dir, "total.txt"))
			return string(b) == "10 parts\n"
		}},
	}
}

func longFiles() map[string]string {
	m := map[string]string{}
	for i := 1; i <= 10; i++ {
		m[fmt.Sprintf("part%d.txt", i)] = strings.Repeat(fmt.Sprintf("part %d data ", i), 2000) // 24-26 KB each
	}
	return m
}

func runScenario(t *testing.T, sc scenario) bool {
	t.Helper()
	dir := t.TempDir()
	for p, c := range sc.files {
		os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644)
	}
	srv := httptest.NewServer(sc.model(dir))
	defer srv.Close()
	o := &OpenAI{ID: "open-model", BaseURL: srv.URL, ModelID: "qwen3-coder", MaxTurns: 30}
	_, err := o.Run(context.Background(), Request{Prompt: "make Hello return hello", Dir: dir})
	ok := sc.verify(dir)
	t.Logf("%-50s %v (err: %v)", sc.name, map[bool]string{true: "PASS", false: "FAIL"}[ok], err)
	return ok
}

// TestHarnessScenarios runs every scenario; all must pass on this version.
func TestHarnessScenarios(t *testing.T) {
	passed := 0
	all := scenarios()
	for _, sc := range all {
		if runScenario(t, sc) {
			passed++
		} else {
			t.Errorf("scenario failed: %s", sc.name)
		}
	}
	t.Logf("harness scenarios: %d/%d passed", passed, len(all))
}
