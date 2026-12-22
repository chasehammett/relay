package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	// Output says how to read stdout: "" or "text" takes it as the answer;
	// "claude-json" parses Claude Code's --output-format json result for the
	// answer, the cost and the token counts.
	Output string
	// Price, if set, replaces whatever cost the CLI reported with one from
	// its token counts: Claude Code driving a local model would otherwise
	// price it as a Claude model.
	Price func(in, out int64) float64
	// HarnessName is the agent loop this CLI is (claude-code, codex), for
	// stats; empty for an ordinary CLI agent.
	HarnessName string
}

// Harness implements Harnessed.
func (c *CLI) Harness() string {
	if c.HarnessName != "" {
		return c.HarnessName
	}
	return "cli"
}

func (c *CLI) Name() string { return c.ID }

func (c *CLI) Run(ctx context.Context, req Request) (Result, error) {
	if len(c.Command) == 0 {
		return Result{}, fmt.Errorf("agent %s: empty command", c.ID)
	}
	parent := ctx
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
	ownProcessGroup(cmd)
	// After cancellation, stop waiting for output pipes a stray child may
	// still hold open, so Ctrl-C returns promptly.
	cmd.WaitDelay = 2 * time.Second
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
		if parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return res, fmt.Errorf("agent %s: %w after %v (process group killed): %s", c.ID, ErrTimeout, c.Timeout, Tail(stderr.String(), 2000))
		}
		return res, fmt.Errorf("agent %s: %w: %s", c.ID, err, Tail(stderr.String(), 2000))
	}
	if c.Output == OutputClaudeJSON {
		parsed, err := parseClaudeJSON(stdout.Bytes())
		if err != nil {
			return res, fmt.Errorf("agent %s: %w", c.ID, err)
		}
		parsed.Duration = res.Duration
		if c.Price != nil {
			parsed.CostUSD = c.Price(parsed.InputTokens, parsed.OutputTokens)
		}
		return parsed, nil
	}
	return res, nil
}

// OutputClaudeJSON is the CLI output mode for `claude -p --output-format json`.
const OutputClaudeJSON = "claude-json"

// parseClaudeJSON reads Claude Code's JSON result. total_cost_usd is Claude
// Code's own estimate and includes any subagents; input tokens include cache
// reads and writes, which are billed too.
func parseClaudeJSON(b []byte) (Result, error) {
	var r struct {
		Result       string   `json:"result"`
		IsError      bool     `json:"is_error"`
		Subtype      string   `json:"subtype"`
		TotalCostUSD *float64 `json:"total_cost_usd"`
		Usage        struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(b), &r); err != nil {
		return Result{Output: string(b)}, fmt.Errorf("output is not Claude Code JSON (is --output-format json set?): %w", err)
	}
	if r.TotalCostUSD == nil {
		return Result{Output: string(b)}, fmt.Errorf("output has no total_cost_usd (is --output-format json set?)")
	}
	res := Result{
		Output:       r.Result,
		CostUSD:      *r.TotalCostUSD,
		InputTokens:  r.Usage.InputTokens + r.Usage.CacheCreationInputTokens + r.Usage.CacheReadInputTokens,
		OutputTokens: r.Usage.OutputTokens,
	}
	if r.IsError {
		return res, fmt.Errorf("claude reported an error (%s): %s", r.Subtype, Tail(r.Result, 500))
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
