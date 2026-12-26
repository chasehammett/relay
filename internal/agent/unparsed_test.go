package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The call Qwen2.5-Coder-3B sent in the real-world pack: Python's """
// docstring quotes left unescaped inside a JSON string. Found running the
// pack on a local model.
func TestStrayQuotesAndRawNewlinesAreRepaired(t *testing.T) {
	broken := `{"name": "edit_file", "arguments": {"path": "py/ratelimit.py", "old": "class TokenBucket:\n    """Allows bursts."""\n", "new": "class TokenBucket:\n    """Allows bursts, capped."""\n"}}`
	name, args, ok := jsonCall(broken)
	if !ok || name != "edit_file" || args["old"] != "class TokenBucket:\n    \"\"\"Allows bursts.\"\"\"\n" || args["path"] != "py/ratelimit.py" {
		t.Fatalf("got %q %#v %v", name, args, ok)
	}
	raw := "{\"path\": \"a.go\", \"content\": \"line one\n\tline two\"}"
	m, repaired, err := parseArgs(raw)
	if err != nil || !repaired || m["content"] != "line one\n\tline two" {
		t.Errorf("raw newline: %#v %v %v", m, repaired, err)
	}
	if out := escapeStrings(`{"a": "say "hi" now", "b": 1}`); out != `{"a": "say \"hi\" now", "b": 1}` {
		t.Errorf("inner quotes: %s", out)
	}
	if _, _, err := parseArgs(`{"a": "print("x", y)"}`); err == nil {
		t.Error(`a string holding ", is beyond repair and stays an error`)
	}
}

// A reply that tries to call a tool but cannot be read gets a correction,
// not the end of the task; the model's next, valid call runs.
func TestUnreadableCallIsAnsweredNotFinished(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("old\n"), 0o644)
	srv := &scriptedServer{steps: []func(http.ResponseWriter){
		chat(map[string]any{"content": `{"name": "write_file", "arguments": {"path": "a.txt", "content": "print("x", y)"}}`}),
		chat(toolCallMsg("write_file", `{"path":"a.txt","content":"new\n"}`)),
		chat(map[string]any{"content": "Wrote a.txt."}),
	}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	o := &OpenAI{ID: "m", BaseURL: ts.URL, ModelID: "m"}
	res, err := o.Run(context.Background(), Request{Prompt: "rewrite a.txt", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(b) != "new\n" || res.Harness.Unparsed != 1 || !strings.Contains(res.Output, "Wrote") {
		t.Errorf("file %q, unparsed %d, output %q", b, res.Harness.Unparsed, res.Output)
	}

	// Plain answers that merely mention JSON are left alone.
	if looksLikeCall(`The config has "name" and "arguments" keys.`, toolSpecs(false)) {
		t.Error("prose about JSON is not a call")
	}
}

// An edit whose old text is close but wrong gets the real lines back, so a
// weak model can copy them. Found running the real-world pack on a local
// model, whose edits kept missing after rereading the file.
func TestMissedEditShowsTheNearestLines(t *testing.T) {
	dir := t.TempDir()
	src := "import time\n\n\nclass TokenBucket:\n    def allow(self, cost=1):\n        now = self.clock()\n        elapsed = int(now - self.last)\n        self.tokens += elapsed * self.rate\n        return False\n"
	os.WriteFile(filepath.Join(dir, "r.py"), []byte(src), 0o644)
	_, err := editFile(dir, "r.py", "    def allow(self, cost):\n        elapsed = now - self.last\n        self.tokens += elapsed * rate", "x", false)
	if err == nil || !strings.Contains(err.Error(), "    7          elapsed = int(now - self.last)") || !strings.Contains(err.Error(), "def allow(self, cost=1):") {
		t.Fatalf("error should show the real lines: %v", err)
	}
	_, err = editFile(dir, "r.py", "completely unrelated words here", "x", false)
	if err == nil || strings.Contains(err.Error(), "closest lines") {
		t.Errorf("no near match, no suggestion: %v", err)
	}
}
