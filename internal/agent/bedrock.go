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
	awscfg "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

// Converser is the slice of the Bedrock runtime client this adapter needs.
// It is an interface so the tool loop can be tested without AWS.
type Converser interface {
	Converse(ctx context.Context, in *bedrockruntime.ConverseInput, optFns ...func(*bedrockruntime.Options)) (*bedrockruntime.ConverseOutput, error)
}

// Bedrock runs any Converse-capable Bedrock model (Ergo, Claude, Nova, Kimi...)
// as a coding agent with a small built-in tool loop: list_files, read_file,
// write_file, run_command, all confined to the request's directory.
type Bedrock struct {
	ID          string
	ModelID     string
	Client      Converser
	MaxTurns    int     // tool-loop iterations before giving up
	MaxTokens   int32   // per response
	PriceInMTok float64 // USD per million input tokens
	PriceOutMT  float64 // USD per million output tokens
	CmdTimeout  time.Duration
	AllowShell  bool // run_command is only offered when true
}

// NewBedrockClient builds a real client from the standard AWS credential chain.
func NewBedrockClient(ctx context.Context, region, profile string) (*bedrockruntime.Client, error) {
	var opts []func(*awscfg.LoadOptions) error
	if region != "" {
		opts = append(opts, awscfg.WithRegion(region))
	}
	if profile != "" {
		opts = append(opts, awscfg.WithSharedConfigProfile(profile))
	}
	cfg, err := awscfg.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return bedrockruntime.NewFromConfig(cfg), nil
}

func (b *Bedrock) Name() string { return b.ID }

const bedrockSystem = `You are a coding agent working inside a git checkout. Use the tools to inspect and change files.
Paths are relative to the checkout root. Make the smallest correct change. When finished, stop calling tools and reply with a short summary of what you changed.
If the task asks for a JSON answer, reply with only that JSON.`

func (b *Bedrock) Run(ctx context.Context, req Request) (Result, error) {
	start := time.Now()
	res := Result{}
	maxTurns := b.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 60
	}
	maxTok := b.MaxTokens
	if maxTok <= 0 {
		maxTok = 16000
	}

	msgs := []types.Message{{
		Role:    types.ConversationRoleUser,
		Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: req.Prompt}},
	}}
	tools := b.toolConfig()

	for turn := 0; turn < maxTurns; turn++ {
		out, err := b.Client.Converse(ctx, &bedrockruntime.ConverseInput{
			ModelId:         aws.String(b.ModelID),
			System:          []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: bedrockSystem}},
			Messages:        msgs,
			ToolConfig:      tools,
			InferenceConfig: &types.InferenceConfiguration{MaxTokens: aws.Int32(maxTok)},
		})
		if err != nil {
			res.Duration = time.Since(start)
			return res, fmt.Errorf("agent %s: converse: %w", b.ID, err)
		}
		if out.Usage != nil {
			res.InputTokens += int64(aws.ToInt32(out.Usage.InputTokens))
			res.OutputTokens += int64(aws.ToInt32(out.Usage.OutputTokens))
		}
		msgOut, ok := out.Output.(*types.ConverseOutputMemberMessage)
		if !ok {
			return b.finish(res, start), fmt.Errorf("agent %s: unexpected output type %T", b.ID, out.Output)
		}
		msgs = append(msgs, msgOut.Value)

		var text strings.Builder
		var results []types.ContentBlock
		for _, block := range msgOut.Value.Content {
			switch v := block.(type) {
			case *types.ContentBlockMemberText:
				text.WriteString(v.Value)
			case *types.ContentBlockMemberToolUse:
				results = append(results, b.runTool(ctx, req.Dir, v.Value))
			}
		}
		if out.StopReason != types.StopReasonToolUse || len(results) == 0 {
			res.Output = text.String()
			return b.finish(res, start), nil
		}
		msgs = append(msgs, types.Message{Role: types.ConversationRoleUser, Content: results})
	}
	return b.finish(res, start), fmt.Errorf("agent %s: hit max turns (%d)", b.ID, maxTurns)
}

func (b *Bedrock) finish(r Result, start time.Time) Result {
	r.Duration = time.Since(start)
	r.CostUSD = float64(r.InputTokens)*b.PriceInMTok/1e6 + float64(r.OutputTokens)*b.PriceOutMT/1e6
	return r
}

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
