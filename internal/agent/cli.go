package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// PromptPlaceholder is replaced with the prompt when it appears as a whole
// argv element. It is never substituted inside a larger string, so a prompt
// can never be interpreted by a shell.
const PromptPlaceholder = "{prompt}"

// CLI wraps any command-line agent run in headless mode.
type CLI struct {
	ID      string
	Command []string      // e.g. ["claude", "-p", "--permission-mode", "acceptEdits", "{prompt}"]
	Stdin   bool          // send the prompt on stdin instead of (or as well as) argv
	Env     []string      // extra KEY=VALUE pairs
	Timeout time.Duration // 0 means no per-call timeout beyond ctx
}

func (c *CLI) Name() string { return c.ID }

func (c *CLI) Run(ctx context.Context, req Request) (Result, error) {
	if len(c.Command) == 0 {
		return Result{}, fmt.Errorf("agent %s: empty command", c.ID)
	}
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	args := make([]string, len(c.Command))
	for i, a := range c.Command {
		if a == PromptPlaceholder {
			args[i] = req.Prompt
		} else {
			args[i] = a
		}
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = req.Dir
	cmd.Env = append(os.Environ(), c.Env...)
	if c.Stdin {
		cmd.Stdin = strings.NewReader(req.Prompt)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	res := Result{Output: stdout.String(), Duration: time.Since(start)}
	if err != nil {
		return res, fmt.Errorf("agent %s: %w: %s", c.ID, err, Tail(stderr.String(), 2000))
	}
	return res, nil
}

// Tail returns the last n bytes of s, marked if truncated.
func Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "...[truncated]...\n" + s[len(s)-n:]
}
