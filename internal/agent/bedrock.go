package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscfg "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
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
	ShellEnv    []string // extra variables run_command may see
	AllowShell  bool     // run_command is only offered when true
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
	// One attempt per SDK call: relay's own retry policy (classified errors,
	// Retry-After, capped backoff, fallbacks, breaker) is the only one, so
	// retries do not multiply (3 SDK attempts x 3 relay tries = 9 calls).
	opts = append(opts, awscfg.WithRetryMaxAttempts(1))
	cfg, err := awscfg.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return bedrockruntime.NewFromConfig(cfg), nil
}

func (b *Bedrock) Name() string { return b.ID }

// Provider and Model implement Describer for tracing.
func (b *Bedrock) Provider() string { return "aws.bedrock" }
func (b *Bedrock) Model() string    { return b.ModelID }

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
			return b.finish(res, start), fmt.Errorf("agent %s: converse: %w", b.ID, err)
		}
		if out.Usage != nil {
			res.InputTokens += int64(aws.ToInt32(out.Usage.InputTokens))
			res.OutputTokens += int64(aws.ToInt32(out.Usage.OutputTokens))
		}
		if req.Spend != nil {
			if err := req.Spend(b.finish(res, start).CostUSD); err != nil {
				return b.finish(res, start), fmt.Errorf("agent %s: stopped after turn %d: %w", b.ID, turn+1, err)
			}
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
