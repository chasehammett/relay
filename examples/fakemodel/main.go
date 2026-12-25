// fakemodel is a scripted stand-in for an open-weight model behind an
// OpenAI-compatible server, for demos with no GPU and no keys. It answers
// /v1/chat/completions the way a small coding model might: it plans, finds
// files, sometimes writes a tool call as text (so relay's harness repairs
// it), edits, reviews, and fails each item's first review once so you can
// watch a rework go back to build.
//
//	go run ./examples/fakemodel -addr 127.0.0.1:11999 -delay 900ms
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

type msg struct {
	Role    string  `json:"role"`
	Content *string `json:"content"`
}

type request struct {
	Model    string            `json:"model"`
	Messages []msg             `json:"messages"`
	Tools    []json.RawMessage `json:"tools"`
}

var (
	delay    = flag.Duration("delay", 900*time.Millisecond, "time each reply takes, so you can watch the work")
	mu       sync.Mutex
	reviewed = map[string]bool{} // titles whose first review already failed
	titleRE  = regexp.MustCompile(`(?m)^Title: (.+)$`)
	goalRE   = regexp.MustCompile(`(?s)OVERALL GOAL[^\n]*\n(.+?)\n`)
	stageRE  = regexp.MustCompile(`You are the ([\w-]+) station`)
)

func text(m msg) string {
	if m.Content == nil {
		return ""
	}
	return *m.Content
}

func slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func call(name string, args map[string]any) map[string]any {
	b, _ := json.Marshal(args)
	return map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
		"id": fmt.Sprintf("call_%d", time.Now().UnixNano()), "type": "function",
		"function": map[string]any{"name": name, "arguments": string(b)}}}}
}

func say(s string) map[string]any { return map[string]any{"role": "assistant", "content": s} }

// reply decides the next message from the conversation so far.
func reply(req request) map[string]any {
	first := text(req.Messages[1]) // [0] is the harness's system prompt
	tools := 0
	for _, m := range req.Messages {
		if m.Role == "tool" {
			tools++
		}
	}
	if len(req.Tools) == 0 {
		return say("Done: explored the repository and made the change.\nStill to do: confirm and finish.")
	}
	switch {
	case strings.Contains(first, "You are the PLANNER"):
		return say(`{"summary":"one focused change","tasks":[{"id":"impl","title":"implement the feature","instructions":"write the feature note","acceptance":"the note exists","difficulty":"easy"}]}`)
	case strings.Contains(first, "You are the VERIFIER"):
		return say(`{"pass": true, "summary": "the change is in place and the gates pass", "issues": []}`)
	case stageRE.MatchString(first):
		return station(stageRE.FindStringSubmatch(first)[1], first, tools)
	}
	return worker(first, tools)
}

func worker(prompt string, tools int) map[string]any {
	name := "feature"
	if m := goalRE.FindStringSubmatch(prompt); m != nil {
		name = slug(m[1])
	} else if line := strings.SplitN(strings.TrimSpace(prompt), "\n", 2)[0]; line != "" {
		name = slug(line)
	}
	if len(name) > 40 {
		name = name[:40]
	}
	switch tools {
	case 0:
		// Written as text in Qwen3-Coder's format: relay's harness repairs it.
		return say("Let me look around first.\n<function=find_files>\n<parameter=pattern>\n*.md\n</parameter>\n</function>")
	case 1:
		return call("grep", map[string]any{"pattern": "TODO|FIXME", "glob": "*"})
	case 2:
		return call("write_file", map[string]any{"path": "features/" + name + ".md",
			"content": "# " + name + "\n\nImplemented by the demo model at " + time.Now().Format(time.RFC3339Nano) + ".\n"})
	}
	return say("Added features/" + name + ".md with the change.")
}

func station(stage, prompt string, tools int) map[string]any {
	title := "item"
	if m := titleRE.FindStringSubmatch(prompt); m != nil {
		title = m[1]
	}
	if tools == 0 {
		return call("grep", map[string]any{"pattern": "func |TODO", "path": "."})
	}
	if tools == 1 && stage == "review" {
		return call("read_file", map[string]any{"path": "README.md"})
	}
	switch stage {
	case "review":
		mu.Lock()
		again := reviewed[title]
		reviewed[title] = true
		mu.Unlock()
		if !again {
			return say("## Review: " + title + "\n\n1. The empty-input case from the spec is not handled.\n2. No test covers the error path.\n\nVERDICT: FAIL")
		}
		return say("## Review: " + title + "\n\nEvery acceptance criterion is met and the error path is tested.\n\nVERDICT: PASS")
	case "plan-review", "qa":
		return say("## " + stage + ": " + title + "\n\nChecked against the spec: no blocking problems.\n\n- Risk: low\n- Slices: one\n\nVERDICT: PASS")
	case "spec":
		return say("## Spec: " + title + "\n\n### Acceptance criteria\n1. Works for valid input.\n2. Empty input returns a clear error.\n\n### Holdout scenarios\n- Unicode input\n- Very long input\n\n### Files\n| file | change |\n|---|---|\n| `features/` | the note |")
	}
	return say("## Brief: " + title + "\n\n**Problem:** users asked for it.\n\n**Smallest useful version:** one command.\n\n**Out of scope:** settings.")
}

func main() {
	addr := flag.String("addr", "127.0.0.1:11999", "listen address")
	flag.Parse()
	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) < 2 {
			http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
			return
		}
		time.Sleep(*delay)
		out := reply(req)
		finish := "stop"
		if _, ok := out["tool_calls"]; ok {
			finish = "tool_calls"
		}
		chars := 0
		for _, m := range req.Messages {
			chars += len(text(m))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": out, "finish_reason": finish}},
			"usage": map[string]any{"prompt_tokens": chars / 4, "completion_tokens": 60}})
	})
	log.Printf("fake open model on http://%s/v1", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
