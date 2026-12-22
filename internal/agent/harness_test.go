package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

// script is a chatModel whose turns come from a function of the
// conversation so far, recording what it was sent.
type script struct {
	seen  [][]hMsg
	tools [][]toolSpec
	next  func(n int, msgs []hMsg) hTurn
}

func (s *script) turn(_ context.Context, _ string, msgs []hMsg, tools []toolSpec) (hTurn, error) {
	s.seen = append(s.seen, append([]hMsg(nil), msgs...))
	s.tools = append(s.tools, tools)
	return s.next(len(s.seen), msgs), nil
}

func call(name string, args map[string]any) hCall {
	b, _ := json.Marshal(args)
	return hCall{ID: "c-" + name, Name: name, Args: string(b)}
}

func lastTool(msgs []hMsg) hMsg {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "tool" {
			return msgs[i]
		}
	}
	return hMsg{}
}

func testHarness() harness {
	return harness{name: "t", price: func(int64, int64) float64 { return 0 }}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		full := filepath.Join(dir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(c), 0o644)
	}
	return dir
}

func TestEditFile(t *testing.T) {
	dir := writeTree(t, map[string]string{"a.go": "package a\n\nfunc F() int {\n\treturn 1 \n}\n\nfunc G() int {\n\treturn 1 \n}\n"})
	if _, err := editFile(dir, "a.go", "return 1", "return 2", false); err == nil || !strings.Contains(err.Error(), "occurs 2 times") {
		t.Fatalf("ambiguous edit: %v", err)
	}
	if _, err := editFile(dir, "a.go", "func F() int {\n\treturn 1 \n}", "func F() int {\n\treturn 3\n}", false); err != nil {
		t.Fatal(err)
	}
	// The model drops the trailing space after "1": a loose but unique match.
	out, err := editFile(dir, "a.go", "func G() int {\n\treturn 1\n}", "func G() int {\n\treturn 4\n}", false)
	if err != nil || !strings.Contains(out, "trailing whitespace") {
		t.Fatalf("loose edit: %q %v", out, err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "a.go"))
	if string(got) != "package a\n\nfunc F() int {\n\treturn 3\n}\n\nfunc G() int {\n\treturn 4\n}\n" {
		t.Fatalf("file now:\n%s", got)
	}
	if _, err := editFile(dir, "a.go", "nope", "x", false); err == nil || !strings.Contains(err.Error(), "read the file again") {
		t.Errorf("missing text: %v", err)
	}
	if _, err := editFile(dir, "b.go", "x", "y", false); err == nil || !strings.Contains(err.Error(), "write_file") {
		t.Errorf("missing file: %v", err)
	}
	if out, err := editFile(dir, "a.go", "int", "int64", true); err != nil || !strings.Contains(out, "2 occurrence") {
		t.Errorf("replace_all: %q %v", out, err)
	}
	if _, err := editFile(dir, "../x", "a", "b", false); err == nil {
		t.Error("edits must stay inside the checkout")
	}
}

func TestSearchTools(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"cmd/main.go":           "package main\n// TODO wire the handler\nfunc main() {}\n",
		"internal/h/handler.go": "package h\nfunc Handle() {} // TODO tests\n",
		"web/app.ts":            "// TODO not go\n",
		"node_modules/x/y.go":   "// TODO hidden\n",
		"bin.dat":               "TODO\x00binary",
	})
	out, err := grepFiles(dir, `TODO`, "", "*.go")
	if err != nil || !strings.Contains(out, "cmd/main.go:2: // TODO wire the handler") || strings.Contains(out, "app.ts") || strings.Contains(out, "node_modules") {
		t.Fatalf("grep:\n%s %v", out, err)
	}
	if out, _ := grepFiles(dir, `TODO`, "web", ""); !strings.Contains(out, "web/app.ts:1:") || strings.Contains(out, ".go") {
		t.Errorf("grep in a directory:\n%s", out)
	}
	if out, _ := grepFiles(dir, `TODO`, "", ""); strings.Contains(out, "bin.dat") {
		t.Error("binary files must be skipped")
	}
	if _, err := grepFiles(dir, `(`, "", ""); err == nil {
		t.Error("a bad regexp should be reported")
	}
	if out, _ := findFiles(dir, "*.go"); out != "cmd/main.go\ninternal/h/handler.go" {
		t.Errorf("find *.go:\n%s", out)
	}
	if out, _ := findFiles(dir, "internal/**/handler*"); out != "internal/h/handler.go" {
		t.Errorf("find with **:\n%s", out)
	}
	long := strings.Repeat("line\n", 3000)
	os.WriteFile(filepath.Join(dir, "long.txt"), []byte(long), 0o644)
	if out, _ := readFile(dir, "long.txt", 0, 0); !strings.HasPrefix(out, "[lines 1-2000 of 3000]") {
		t.Errorf("long read header: %q", out[:40])
	}
	if out, _ := readFile(dir, "long.txt", 2999, 10); out != "[lines 2999-3000 of 3000]\nline\nline\n" {
		t.Errorf("ranged read: %q", out)
	}
}

// The model writes tool calls as text in the formats open models use, and
// uses other harnesses' tool and argument names. Every one is recovered.
func TestToolCallsFromText(t *testing.T) {
	tools := toolSpecs(false)
	cases := map[string]string{
		"hermes":   "I'll read it.\n<tool_call>\n{\"name\": \"read_file\", \"arguments\": {\"path\": \"a.txt\"}}\n</tool_call>",
		"qwen xml": "<function=read_file>\n<parameter=path>\na.txt\n</parameter>\n</function>",
		"fenced":   "Reading:\n```json\n{\"name\": \"view\", \"parameters\": {\"file_path\": \"a.txt\"}}\n```",
		"bare":     `{"name": "read_file", "arguments": "{\"path\": \"a.txt\"}"}`,
	}
	for name, text := range cases {
		calls, rest := callsFromText(text, tools)
		if len(calls) != 1 || calls[0].Name != "read_file" {
			t.Errorf("%s: calls %+v", name, calls)
			continue
		}
		in, _, _ := parseArgs(calls[0].Args)
		in = canonicalArgs("read_file", in)
		if in["path"] != "a.txt" {
			t.Errorf("%s: args %v", name, in)
		}
		if strings.Contains(rest, "a.txt") {
			t.Errorf("%s: the call should be removed from the text, left %q", name, rest)
		}
	}
	if calls, _ := callsFromText(`{"name": "Ada", "age": 36}`, tools); len(calls) != 0 {
		t.Error("JSON that is not a call to a real tool must be left alone")
	}
}

func TestParseArgsRepairs(t *testing.T) {
	for _, raw := range []string{
		"```json\n{\"path\": \"a\"}\n```",
		`{"path": "a",}`,
		`Sure: {"path": "a"} done`,
		`"{\"path\": \"a\"}"`,
	} {
		in, repaired, err := parseArgs(raw)
		if err != nil || !repaired || in["path"] != "a" {
			t.Errorf("parseArgs(%q) = %v %v %v", raw, in, repaired, err)
		}
	}
	if _, _, err := parseArgs(`{"path": `); err == nil {
		t.Error("unrecoverable JSON should fail")
	}
}

// A full loop with the failures open models produce: calls as text, an
// aliased edit tool, a broken argument, an unknown tool, a truncated reply.
func TestHarnessRecoversAndFinishes(t *testing.T) {
	dir := writeTree(t, map[string]string{"greet.go": "package greet\n\nfunc Hello() string { return \"hi\" }\n"})
	m := &script{next: func(n int, msgs []hMsg) hTurn {
		switch n {
		case 1:
			return hTurn{Text: "<tool_call>{\"name\": \"read_file\", \"arguments\": {\"path\": \"greet.go\"}}</tool_call>"}
		case 2:
			if !strings.Contains(lastTool(msgs).Text, "func Hello") {
				t.Errorf("the repaired read should return the file, got %q", lastTool(msgs).Text)
			}
			return hTurn{Calls: []hCall{{ID: "x", Name: "launch_rockets", Args: "{}"}}}
		case 3:
			if !strings.Contains(lastTool(msgs).Text, "there is no tool") {
				t.Errorf("unknown tool result: %q", lastTool(msgs).Text)
			}
			return hTurn{Calls: []hCall{{ID: "y", Name: "edit_file", Args: `{"path": "greet.go", "old": `}}}
		case 4:
			if r := lastTool(msgs); !r.IsErr || !strings.Contains(r.Text, `"path": string`) {
				t.Errorf("broken JSON should come back with the schema: %q", r.Text)
			}
			return hTurn{Calls: []hCall{{ID: "z", Name: "str_replace", Args: `{"file_path": "greet.go", "old_str": "\"hi\"", "new_str": "\"hello\"",}`}}}
		case 5:
			return hTurn{Text: "Changed the greet", Truncated: true}
		case 6:
			if !strings.Contains(msgs[len(msgs)-1].Text, "cut off") {
				t.Errorf("a truncated reply should be continued, last message %q", msgs[len(msgs)-1].Text)
			}
		}
		return hTurn{Text: "Changed Hello to return hello."}
	}}
	res, err := testHarness().run(context.Background(), m, Request{Prompt: "say hello", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "greet.go"))
	if !strings.Contains(string(got), `return "hello"`) {
		t.Fatalf("file:\n%s", got)
	}
	st := res.Harness
	if st.Repaired != 2 || st.ToolErrors != 2 || st.Truncated != 1 || st.Edits != 1 || res.Output != "Changed Hello to return hello." {
		t.Fatalf("stats %+v output %q", st, res.Output)
	}
}

// The checks run when the model says it is done; a failure goes back to it.
func TestChecksRunBeforeFinishing(t *testing.T) {
	dir := writeTree(t, map[string]string{"v.txt": "1\n"})
	checks := 0
	m := &script{next: func(n int, msgs []hMsg) hTurn {
		switch n {
		case 1:
			return hTurn{Calls: []hCall{call("write_file", map[string]any{"path": "v.txt", "content": "2\n"})}}
		case 2:
			return hTurn{Text: "done"}
		case 3:
			if !strings.Contains(msgs[len(msgs)-1].Text, "want 3, got 2") {
				t.Errorf("check output should reach the model: %q", msgs[len(msgs)-1].Text)
			}
			return hTurn{Calls: []hCall{call("edit_file", map[string]any{"path": "v.txt", "old": "2", "new": "3"})}}
		}
		return hTurn{Text: "fixed"}
	}}
	check := func(context.Context) (string, bool) {
		checks++
		b, _ := os.ReadFile(filepath.Join(dir, "v.txt"))
		if strings.TrimSpace(string(b)) != "3" {
			return "FAIL: want 3, got " + strings.TrimSpace(string(b)), false
		}
		return "ok", true
	}
	res, err := testHarness().run(context.Background(), m, Request{Prompt: "make it 3", Dir: dir, Check: check})
	if err != nil {
		t.Fatal(err)
	}
	if checks != 2 || res.Harness.ChecksFailed != 1 || res.Output != "fixed" {
		t.Fatalf("checks %d stats %+v output %q", checks, res.Harness, res.Output)
	}
	// No edits, no checks: a planner or verifier answer is never held up.
	checks = 0
	plain := &script{next: func(int, []hMsg) hTurn { return hTurn{Text: `{"pass": true}`} }}
	testHarness().run(context.Background(), plain, Request{Prompt: "verify", Dir: dir, Check: check})
	if checks != 0 {
		t.Error("checks must not run when nothing was changed")
	}
}

// A long task in a small window: old output is elided, then the model's
// own summary replaces the conversation, and the task still finishes.
func TestCompactionKeepsALongTaskInsideTheWindow(t *testing.T) {
	files := map[string]string{}
	for i := range 12 {
		files[filepath.Join("pkg", string(rune('a'+i))+".txt")] = strings.Repeat("data line\n", 300)
	}
	dir := writeTree(t, files)
	h := testHarness()
	h.contextTokens = 6000
	summaries := 0
	m := &script{}
	m.next = func(n int, msgs []hMsg) hTurn {
		if est := newContextWindow(h.contextTokens).estimate(msgs); est > h.contextTokens {
			t.Fatalf("turn %d was sent ~%d tokens, over the %d window", n, est, h.contextTokens)
		}
		if m.tools[n-1] == nil {
			summaries++
			return hTurn{Text: "Done: read a-f. Still to do: read the rest."}
		}
		if n <= 12 {
			return hTurn{Calls: []hCall{call("read_file", map[string]any{"path": filepath.Join("pkg", string(rune('a'+n-1))+".txt")})}}
		}
		return hTurn{Text: "read everything"}
	}
	res, err := h.run(context.Background(), m, Request{Prompt: "read every file", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Harness.Compactions == 0 || summaries == 0 || res.Output != "read everything" {
		t.Fatalf("compactions %d summaries %d output %q", res.Harness.Compactions, summaries, res.Output)
	}
	var sawNotes bool
	for _, conv := range m.seen {
		if len(conv) > 0 && strings.Contains(conv[0].Text, "## Your progress so far") {
			sawNotes = true
		}
	}
	if !sawNotes {
		t.Error("after summarising, the task should carry the model's notes")
	}
}

// Bedrock needs alternating roles: tool results followed by check feedback
// must merge into one user message.
func TestConverseMessagesAlternate(t *testing.T) {
	msgs := []hMsg{
		{Role: "user", Text: "task"},
		{Role: "assistant", Calls: []hCall{call("read_file", map[string]any{"path": "a"}), call("grep", map[string]any{"pattern": "x"})}},
		{Role: "tool", CallID: "c-read_file", Text: "A"},
		{Role: "tool", CallID: "c-grep", Text: "", IsErr: true},
		{Role: "user", Text: "checks failed"},
		{Role: "assistant", Text: "ok"},
	}
	out := converseMessages(msgs)
	if len(out) != 4 {
		t.Fatalf("%d messages, want 4", len(out))
	}
	for i := 1; i < len(out); i++ {
		if out[i].Role == out[i-1].Role {
			t.Fatalf("messages %d and %d share a role", i-1, i)
		}
	}
	if len(out[2].Content) != 3 {
		t.Errorf("two tool results and the feedback should share one message, got %d blocks", len(out[2].Content))
	}
	if r, ok := out[2].Content[1].(*types.ContentBlockMemberToolResult); !ok || r.Value.Status != types.ToolResultStatusError {
		t.Error("a failed tool should be marked as an error result")
	}
}
