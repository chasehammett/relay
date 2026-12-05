// Translating the shared tools (tools.go) to and from the Bedrock Converse API.

package agent

import (
	"context"
	"encoding/json"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

func (b *Bedrock) toolConfig() *types.ToolConfiguration {
	var tools []types.Tool
	for _, t := range toolSpecs(b.AllowShell) {
		tools = append(tools, &types.ToolMemberToolSpec{Value: types.ToolSpecification{
			Name:        aws.String(t.Name),
			Description: aws.String(t.Description),
			InputSchema: &types.ToolInputSchemaMemberJson{Value: document.NewLazyDocument(t.Schema)},
		}})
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
		out, err = execTool(ctx, root, aws.ToString(tu.Name), in, b.AllowShell, b.CmdTimeout, b.ShellEnv)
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
