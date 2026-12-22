package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

func TestCLIPromptIsOneArgvElement(t *testing.T) {
	dir := t.TempDir()
	// A prompt full of shell metacharacters must arrive verbatim, never interpreted.
	prompt := `hello "world"; rm -rf / $(whoami) ` + "`id`"
	c := &CLI{ID: "sh", Command: []string{"sh", "-c", `printf '%s' "$1" > out.txt; echo done`, "sh", PromptPlaceholder}}
	res, err := c.Run(context.Background(), Request{Prompt: prompt, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.Output) != "done" {
		t.Fatalf("stdout = %q", res.Output)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "out.txt"))
	if string(got) != prompt {
		t.Fatalf("prompt mangled: %q", got)
	}
}

func TestCLIStdin(t *testing.T) {
	c := &CLI{ID: "cat", Command: []string{"cat"}, Stdin: true}
	res, err := c.Run(context.Background(), Request{Prompt: "via stdin", Dir: t.TempDir()})
	if err != nil || res.Output != "via stdin" {
		t.Fatalf("got %q, %v", res.Output, err)
	}
}

func TestCLIErrorIncludesStderr(t *testing.T) {
	c := &CLI{ID: "bad", Command: []string{"sh", "-c", "echo boom >&2; exit 3"}}
	_, err := c.Run(context.Background(), Request{Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want stderr in error, got %v", err)
	}
}

func TestSafePath(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"../x", "/etc/passwd", "a/../../x", ".git/config", ".git"} {
		if _, err := safePath(root, bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
	for _, ok := range []string{"", ".", "a/b.go", "a/../b.go", ".github/workflows/ci.yml"} {
		if _, err := safePath(root, ok); err != nil {
			t.Errorf("%q should be allowed: %v", ok, err)
		}
	}
}

// fakeConverser replays scripted model turns and records what it was sent.
type fakeConverser struct {
	turns []*bedrockruntime.ConverseOutput
	calls []*bedrockruntime.ConverseInput
}

func (f *fakeConverser) Converse(_ context.Context, in *bedrockruntime.ConverseInput, _ ...func(*bedrockruntime.Options)) (*bedrockruntime.ConverseOutput, error) {
	f.calls = append(f.calls, in)
	out := f.turns[0]
	if len(f.turns) > 1 {
		f.turns = f.turns[1:]
	}
	return out, nil
}

func toolTurn(id, name string, input map[string]any) *bedrockruntime.ConverseOutput {
	return &bedrockruntime.ConverseOutput{
		StopReason: types.StopReasonToolUse,
		Usage:      &types.TokenUsage{InputTokens: aws.Int32(1000), OutputTokens: aws.Int32(100)},
		Output: &types.ConverseOutputMemberMessage{Value: types.Message{
			Role: types.ConversationRoleAssistant,
			Content: []types.ContentBlock{&types.ContentBlockMemberToolUse{Value: types.ToolUseBlock{
				ToolUseId: aws.String(id), Name: aws.String(name), Input: document.NewLazyDocument(input),
			}}},
		}},
	}
}

func textTurn(s string) *bedrockruntime.ConverseOutput {
	return &bedrockruntime.ConverseOutput{
		StopReason: types.StopReasonEndTurn,
		Usage:      &types.TokenUsage{InputTokens: aws.Int32(2000), OutputTokens: aws.Int32(50)},
		Output: &types.ConverseOutputMemberMessage{Value: types.Message{
			Role: types.ConversationRoleAssistant, Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: s}},
		}},
	}
}

func TestBedrockToolLoop(t *testing.T) {
	dir := t.TempDir()
	fc := &fakeConverser{turns: []*bedrockruntime.ConverseOutput{
		toolTurn("1", "write_file", map[string]any{"path": "pkg/hello.go", "content": "package pkg\n"}),
		toolTurn("2", "read_file", map[string]any{"path": "../escape"}),
		toolTurn("3", "run_command", map[string]any{"command": "ls pkg"}),
		textTurn("wrote pkg/hello.go"),
	}}
	b := &Bedrock{ID: "ergo", ModelID: "m", Client: fc, PriceInMTok: 1, PriceOutMT: 3, AllowShell: true}
	res, err := b.Run(context.Background(), Request{Prompt: "do it", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "wrote pkg/hello.go" {
		t.Fatalf("output %q", res.Output)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "pkg/hello.go")); string(got) != "package pkg\n" {
		t.Fatalf("file not written: %q", got)
	}
	// 3*1000 + 2000 in, 3*100 + 50 out at $1/$3 per Mtok
	if res.InputTokens != 5000 || res.OutputTokens != 350 {
		t.Fatalf("tokens %d/%d", res.InputTokens, res.OutputTokens)
	}
	if want := 5000*1.0/1e6 + 350*3.0/1e6; res.CostUSD != want {
		t.Fatalf("cost %v want %v", res.CostUSD, want)
	}
	// The escape attempt must come back to the model as an error result, and
	// the shell result must contain the file listing.
	last := fc.calls[len(fc.calls)-1].Messages
	var sawEscapeErr, sawLs bool
	for _, m := range last {
		for _, c := range m.Content {
			tr, ok := c.(*types.ContentBlockMemberToolResult)
			if !ok {
				continue
			}
			txt := tr.Value.Content[0].(*types.ToolResultContentBlockMemberText).Value
			if aws.ToString(tr.Value.ToolUseId) == "2" && tr.Value.Status == types.ToolResultStatusError && strings.Contains(txt, "escapes") {
				sawEscapeErr = true
			}
			if aws.ToString(tr.Value.ToolUseId) == "3" && strings.Contains(txt, "hello.go") {
				sawLs = true
			}
		}
	}
	if !sawEscapeErr || !sawLs {
		t.Fatalf("tool results wrong: escapeErr=%v ls=%v", sawEscapeErr, sawLs)
	}
}

func TestBedrockShellDisabled(t *testing.T) {
	fc := &fakeConverser{turns: []*bedrockruntime.ConverseOutput{
		toolTurn("1", "run_command", map[string]any{"command": "touch pwned"}),
		textTurn("ok"),
	}}
	dir := t.TempDir()
	b := &Bedrock{ID: "ergo", ModelID: "m", Client: fc}
	if _, err := b.Run(context.Background(), Request{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Fatal("run_command executed while AllowShell=false")
	}
	for _, tl := range fc.calls[0].ToolConfig.Tools {
		if spec, ok := tl.(*types.ToolMemberToolSpec); ok && aws.ToString(spec.Value.Name) == "run_command" {
			t.Fatal("run_command offered without allow_shell")
		}
	}
	if n := len(fc.calls[0].ToolConfig.Tools); n != len(toolSpecs(false)) {
		t.Fatalf("offered %d tools, want %d without shell", n, len(toolSpecs(false)))
	}
}

func TestBedrockMaxTurns(t *testing.T) {
	fc := &fakeConverser{turns: []*bedrockruntime.ConverseOutput{
		toolTurn("1", "list_files", map[string]any{}),
	}}
	b := &Bedrock{ID: "ergo", ModelID: "m", Client: fc, MaxTurns: 3}
	if _, err := b.Run(context.Background(), Request{Dir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "max turns") {
		t.Fatalf("want max turns error, got %v", err)
	}
	if len(fc.calls) != 3 {
		t.Fatalf("calls = %d", len(fc.calls))
	}
}

func TestCLIClaudeJSONOutput(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-claude")
	body := `#!/bin/sh
cat <<'JSON'
{"type":"result","subtype":"success","is_error":false,"result":"edited 2 files","total_cost_usd":0.0514,
 "usage":{"input_tokens":2,"cache_creation_input_tokens":10924,"cache_read_input_tokens":35012,"output_tokens":97}}
JSON
`
	os.WriteFile(script, []byte(body), 0o755)
	c := &CLI{ID: "claude", Command: []string{script, PromptPlaceholder}, Output: OutputClaudeJSON}
	res, err := c.Run(context.Background(), Request{Prompt: "x", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "edited 2 files" || res.CostUSD != 0.0514 || res.InputTokens != 2+10924+35012 || res.OutputTokens != 97 {
		t.Fatalf("%+v", res)
	}
}

func TestParseClaudeJSONErrors(t *testing.T) {
	if _, err := parseClaudeJSON([]byte("plain text answer")); err == nil || !strings.Contains(err.Error(), "--output-format json") {
		t.Errorf("text output should explain the missing flag: %v", err)
	}
	if _, err := parseClaudeJSON([]byte(`{"result":"x"}`)); err == nil {
		t.Error("JSON without a cost field should be rejected")
	}
	res, err := parseClaudeJSON([]byte(`{"is_error":true,"subtype":"error_max_turns","result":"ran out of turns","total_cost_usd":0.2}`))
	if err == nil || !strings.Contains(err.Error(), "error_max_turns") || res.CostUSD != 0.2 {
		t.Errorf("an error result must fail but keep its cost: %+v %v", res, err)
	}
}

// Cancelling a CLI agent must kill its children too and return promptly,
// even when a child holds the output pipe open.
func TestCLICancelKillsChildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	c := &CLI{ID: "slow", Command: []string{"sh", "-c", "sleep 30 & echo $! > " + pidFile + "; wait"}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(pidFile); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	_, err := c.Run(ctx, Request{Dir: dir})
	if err == nil {
		t.Fatal("want an error after cancellation")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("cancellation took %v", d)
	}
	b, _ := os.ReadFile(pidFile)
	pid := strings.TrimSpace(string(b))
	time.Sleep(100 * time.Millisecond)
	if out, _ := exec.Command("ps", "-o", "stat=", "-p", pid).Output(); len(strings.TrimSpace(string(out))) > 0 && !strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
		t.Fatalf("child %s still running after cancel (state %q)", pid, out)
	}
}
