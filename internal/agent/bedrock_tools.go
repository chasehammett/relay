// The tools the Bedrock adapter offers a model, all confined to the checkout.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

func (b *Bedrock) toolConfig() *types.ToolConfiguration {
	str := map[string]any{"type": "string"}
	spec := func(name, desc string, props map[string]any, required ...string) types.Tool {
		return &types.ToolMemberToolSpec{Value: types.ToolSpecification{
			Name:        aws.String(name),
			Description: aws.String(desc),
			InputSchema: &types.ToolInputSchemaMemberJson{Value: document.NewLazyDocument(map[string]any{
				"type": "object", "properties": props, "required": required,
			})},
		}}
	}
	tools := []types.Tool{
		spec("list_files", "List files under a directory (recursive, max 500 entries).", map[string]any{"path": str}),
		spec("read_file", "Read a text file.", map[string]any{"path": str}, "path"),
		spec("write_file", "Create or overwrite a file with the full new content.", map[string]any{"path": str, "content": str}, "path", "content"),
	}
	if b.AllowShell {
		tools = append(tools, spec("run_command", "Run a shell command in the checkout root, e.g. tests or a build. Returns combined output.", map[string]any{"command": str}, "command"))
	}
	return &types.ToolConfiguration{Tools: tools}
}

func (b *Bedrock) runTool(ctx context.Context, root string, tu types.ToolUseBlock) types.ContentBlock {
	var in map[string]any
	var out string
	var err error
	if tu.Input != nil {
		// Round-trip through JSON: works for both decoded API responses and
		// in-memory lazy documents, which cannot unmarshal into a map directly.
		var raw []byte
		if raw, err = tu.Input.MarshalSmithyDocument(); err == nil {
			err = json.Unmarshal(raw, &in)
		}
	}
	if err == nil {
		out, err = execTool(ctx, root, aws.ToString(tu.Name), in, b.AllowShell, b.CmdTimeout)
	}
	status := types.ToolResultStatusSuccess
	if err != nil {
		status = types.ToolResultStatusError
		out = "error: " + err.Error()
	}
	return &types.ContentBlockMemberToolResult{Value: types.ToolResultBlock{
		ToolUseId: tu.ToolUseId,
		Status:    status,
		Content:   []types.ToolResultContentBlock{&types.ToolResultContentBlockMemberText{Value: Tail(out, 30000)}},
	}}
}

// safePath resolves p inside root and rejects anything that escapes it.
func safePath(root, p string) (string, error) {
	if p == "" {
		p = "."
	}
	if filepath.IsAbs(p) {
		return "", fmt.Errorf("absolute paths not allowed: %s", p)
	}
	full := filepath.Join(root, p)
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes checkout: %s", p)
	}
	if rel == ".git" || strings.HasPrefix(rel, ".git"+string(filepath.Separator)) {
		return "", errors.New(".git is off limits")
	}
	return full, nil
}

func execTool(ctx context.Context, root, name string, in map[string]any, allowShell bool, timeout time.Duration) (string, error) {
	arg := func(k string) string { s, _ := in[k].(string); return s }
	switch name {
	case "list_files":
		dir, err := safePath(root, arg("path"))
		if err != nil {
			return "", err
		}
		var files []string
		err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if !d.IsDir() {
				rel, _ := filepath.Rel(root, p)
				files = append(files, rel)
			}
			if len(files) >= 500 {
				return filepath.SkipAll
			}
			return nil
		})
		sort.Strings(files)
		return strings.Join(files, "\n"), err
	case "read_file":
		p, err := safePath(root, arg("path"))
		if err != nil {
			return "", err
		}
		data, err := os.ReadFile(p)
		return string(data), err
	case "write_file":
		p, err := safePath(root, arg("path"))
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		content := arg("content")
		return fmt.Sprintf("wrote %d bytes", len(content)), os.WriteFile(p, []byte(content), 0o644)
	case "run_command":
		if !allowShell {
			return "", errors.New("run_command is disabled for this agent")
		}
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		cctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(cctx, "sh", "-c", arg("command"))
		cmd.Dir = root
		b, err := cmd.CombinedOutput()
		if err != nil {
			return string(b) + "\nexit: " + err.Error(), nil // the model needs to see failures, not a tool error
		}
		return string(b), nil
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}
