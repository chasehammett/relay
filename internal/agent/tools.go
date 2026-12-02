// The file and shell tools offered to API-driven models, confined to the checkout.
// Shared by every adapter that runs its own tool loop (Bedrock, OpenAI-compatible).

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// toolSpec is one tool in a provider-neutral form: a name, a description and
// a JSON Schema for its arguments. Each adapter translates it to its API.
type toolSpec struct {
	Name        string
	Description string
	Schema      map[string]any
}

// toolSpecs lists the tools a model may call. run_command is only offered
// when the agent is configured with allow_shell.
func toolSpecs(allowShell bool) []toolSpec {
	str := map[string]any{"type": "string"}
	obj := func(props map[string]any, required ...string) map[string]any {
		if required == nil {
			required = []string{}
		}
		return map[string]any{"type": "object", "properties": props, "required": required}
	}
	specs := []toolSpec{
		{"list_files", "List files under a directory (recursive, max 500 entries).", obj(map[string]any{"path": str})},
		{"read_file", "Read a text file.", obj(map[string]any{"path": str}, "path")},
		{"write_file", "Create or overwrite a file with the full new content.", obj(map[string]any{"path": str, "content": str}, "path", "content")},
	}
	if allowShell {
		specs = append(specs, toolSpec{"run_command", "Run a shell command in the checkout root, e.g. tests or a build. Returns combined output.", obj(map[string]any{"command": str}, "command")})
	}
	return specs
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

// execTool runs one tool call inside root and returns its text result.
func execTool(ctx context.Context, root, name string, in map[string]any, allowShell bool, timeout time.Duration) (string, error) {
	arg := func(k string) string { s, _ := in[k].(string); return s }
	switch name {
	case "list_files":
		return listFiles(root, arg("path"))
	case "read_file":
		return readFile(root, arg("path"))
	case "write_file":
		return writeFile(root, arg("path"), arg("content"))
	case "run_command":
		if !allowShell {
			return "", errors.New("run_command is disabled for this agent")
		}
		return runCommand(ctx, root, arg("command"), timeout)
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

// listFiles walks a directory, skipping .git and node_modules, and returns up
// to 500 paths relative to root.
func listFiles(root, path string) (string, error) {
	dir, err := safePath(root, path)
	if err != nil {
		return "", err
	}
	var files []string
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules"):
			return filepath.SkipDir
		case !d.IsDir():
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
}

func readFile(root, path string) (string, error) {
	p, err := safePath(root, path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	return string(data), err
}

func writeFile(root, path, content string) (string, error) {
	p, err := safePath(root, path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %d bytes", len(content)), os.WriteFile(p, []byte(content), 0o644)
}

// runCommand runs a shell command in root. A failing command is not a tool
// error: the model needs to see the output and exit status to fix things.
func runCommand(ctx context.Context, root, command string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "sh", "-c", command)
	cmd.Dir = root
	b, err := cmd.CombinedOutput()
	if err != nil {
		return string(b) + "\nexit: " + err.Error(), nil
	}
	return string(b), nil
}
