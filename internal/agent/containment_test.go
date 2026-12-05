package agent

// Regression tests for the review's tool-containment findings, each the same
// probe that showed the problem.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSymlinkCannotEscapeCheckout(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("TOP SECRET"), 0o644)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "direct")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, path := range []string{"link/secret.txt", "direct", "link"} {
		if out, err := execTool(ctx, root, "read_file", map[string]any{"path": path}, false, 0, nil); err == nil || strings.Contains(out, "SECRET") {
			t.Errorf("read_file %s escaped: %q %v", path, out, err)
		}
	}
	if _, err := execTool(ctx, root, "list_files", map[string]any{"path": "link"}, false, 0, nil); err == nil {
		t.Error("list_files followed a symlink out of the checkout")
	}
	if _, err := execTool(ctx, root, "write_file", map[string]any{"path": "link/new/planted.txt", "content": "x"}, false, 0, nil); err == nil {
		t.Error("write_file through a symlink was allowed")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Fatal("a directory was created outside the checkout")
	}
	// Links that stay inside the checkout still work.
	os.WriteFile(filepath.Join(root, "real.txt"), []byte("ok"), 0o644)
	os.Symlink("real.txt", filepath.Join(root, "alias.txt"))
	if out, err := execTool(ctx, root, "read_file", map[string]any{"path": "alias.txt"}, false, 0, nil); err != nil || out != "ok" {
		t.Fatalf("an internal link should work: %q %v", out, err)
	}
}

func TestRunCommandTimeoutHoldsWithBackgroundChild(t *testing.T) {
	start := time.Now()
	out, _ := runCommand(context.Background(), t.TempDir(), "sleep 30 & echo started; sleep 30", time.Second, nil)
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("a 1s limit took %v (output %q)", took, out)
	}
}

func TestRunCommandGetsNoSecrets(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "AKIA-FAKE-SECRET")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-fake")
	t.Setenv("GITHUB_TOKEN", "ghp_fake")
	t.Setenv("MY_TOOL_HOME", "/opt/tool")
	out, _ := runCommand(context.Background(), t.TempDir(), "env", 5*time.Second, []string{"MY_TOOL_HOME"})
	for _, s := range []string{"AKIA-FAKE-SECRET", "sk-ant-fake", "ghp_fake"} {
		if strings.Contains(out, s) {
			t.Errorf("run_command saw %s", s)
		}
	}
	if !strings.Contains(out, "PATH=") || !strings.Contains(out, "MY_TOOL_HOME=/opt/tool") {
		t.Fatalf("PATH and shell_env variables should pass through:\n%s", out)
	}
}
