package agent

import (
	"context"
	"time"

	awscfg "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
)

// Converser is the slice of the Bedrock runtime client this adapter needs.
// It is an interface so the tool loop can be tested without AWS.
type Converser interface {
	Converse(ctx context.Context, in *bedrockruntime.ConverseInput, optFns ...func(*bedrockruntime.Options)) (*bedrockruntime.ConverseOutput, error)
}

// Bedrock runs any Converse-capable Bedrock model (Ergo, Claude, Nova, Kimi...)
// as a coding agent through relay's harness (harness.go), with every tool
// confined to the request's directory.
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
	// ContextTokens is the model's window (0 means 128000); MaxChecks as
	// for OpenAI.
	ContextTokens int
	MaxChecks     int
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

// Harness implements Harnessed: relay's own loop.
func (b *Bedrock) Harness() string { return "relay" }

func (b *Bedrock) harness() harness {
	ctxTok := b.ContextTokens
	if ctxTok <= 0 {
		ctxTok = 128000 // Bedrock's coding models have large windows
	}
	return harness{name: b.ID, maxTurns: b.MaxTurns, contextTokens: ctxTok, maxChecks: b.MaxChecks,
		toolsCfg: toolConfig{allowShell: b.AllowShell, timeout: b.CmdTimeout, shellEnv: b.ShellEnv}, price: b.price}
}

// Run hands the request to relay's harness; turn (bedrock_tools.go) is this
// adapter's part.
func (b *Bedrock) Run(ctx context.Context, req Request) (Result, error) {
	return b.harness().run(ctx, b, req)
}

func (b *Bedrock) price(in, out int64) float64 {
	return float64(in)*b.PriceInMTok/1e6 + float64(out)*b.PriceOutMT/1e6
}
