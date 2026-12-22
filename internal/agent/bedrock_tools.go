// Translating the harness conversation and tools to and from the Bedrock Converse API.

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

// turn sends the conversation through Converse. Bedrock wants roles to
// alternate, so consecutive messages of one role (tool results, then a
// check's feedback) are merged into one message.
func (b *Bedrock) turn(ctx context.Context, system string, msgs []hMsg, tools []toolSpec) (hTurn, error) {
	maxTok := b.MaxTokens
	if maxTok <= 0 {
		maxTok = 16000
	}
	in := &bedrockruntime.ConverseInput{
		ModelId:         aws.String(b.ModelID),
		System:          []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: system}},
		Messages:        converseMessages(msgs),
		InferenceConfig: &types.InferenceConfiguration{MaxTokens: aws.Int32(maxTok)},
	}
	if tools != nil {
		in.ToolConfig = toolConfiguration(tools)
	}
	out, err := b.Client.Converse(ctx, in)
	if err != nil {
		return hTurn{}, fmt.Errorf("converse: %w", err)
	}
	var t hTurn
	if out.Usage != nil {
		t.InTokens = int64(aws.ToInt32(out.Usage.InputTokens))
		t.OutTokens = int64(aws.ToInt32(out.Usage.OutputTokens))
	}
	msg, ok := out.Output.(*types.ConverseOutputMemberMessage)
	if !ok {
		return t, fmt.Errorf("unexpected output type %T", out.Output)
	}
	var text strings.Builder
	for _, block := range msg.Value.Content {
		switch v := block.(type) {
		case *types.ContentBlockMemberText:
			text.WriteString(v.Value)
		case *types.ContentBlockMemberToolUse:
			args := "{}"
			if v.Value.Input != nil {
				// Round-trip through JSON: works for decoded API responses
				// and in-memory lazy documents alike.
				if raw, err := v.Value.Input.MarshalSmithyDocument(); err == nil {
					args = string(raw)
				}
			}
			t.Calls = append(t.Calls, hCall{ID: aws.ToString(v.Value.ToolUseId), Name: aws.ToString(v.Value.Name), Args: args})
		}
	}
	t.Text = text.String()
	t.Truncated = out.StopReason == types.StopReasonMaxTokens
	if out.StopReason != types.StopReasonToolUse {
		// A model that ends its turn has not asked for tools, whatever
		// blocks it sent; keep the text only, as before.
		if len(t.Calls) > 0 && out.StopReason == types.StopReasonEndTurn {
			t.Calls = nil
		}
	}
	return t, nil
}

func converseMessages(msgs []hMsg) []types.Message {
	var out []types.Message
	push := func(role types.ConversationRole, blocks ...types.ContentBlock) {
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content = append(out[n-1].Content, blocks...)
			return
		}
		out = append(out, types.Message{Role: role, Content: blocks})
	}
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			var blocks []types.ContentBlock
			if m.Text != "" || len(m.Calls) == 0 {
				blocks = append(blocks, &types.ContentBlockMemberText{Value: nonEmpty(m.Text)})
			}
			for _, c := range m.Calls {
				var args map[string]any
				if json.Unmarshal([]byte(c.Args), &args) != nil || args == nil {
					args = map[string]any{}
				}
				blocks = append(blocks, &types.ContentBlockMemberToolUse{Value: types.ToolUseBlock{
					ToolUseId: aws.String(c.ID), Name: aws.String(c.Name), Input: document.NewLazyDocument(args)}})
			}
			push(types.ConversationRoleAssistant, blocks...)
		case "tool":
			status := types.ToolResultStatusSuccess
			if m.IsErr {
				status = types.ToolResultStatusError
			}
			push(types.ConversationRoleUser, &types.ContentBlockMemberToolResult{Value: types.ToolResultBlock{
				ToolUseId: aws.String(m.CallID), Status: status,
				Content: []types.ToolResultContentBlock{&types.ToolResultContentBlockMemberText{Value: nonEmpty(m.Text)}}}})
		default:
			push(types.ConversationRoleUser, &types.ContentBlockMemberText{Value: nonEmpty(m.Text)})
		}
	}
	return out
}

// nonEmpty avoids blank text blocks, which Converse rejects.
func nonEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(empty)"
	}
	return s
}

func toolConfiguration(specs []toolSpec) *types.ToolConfiguration {
	var tools []types.Tool
	for _, t := range specs {
		tools = append(tools, &types.ToolMemberToolSpec{Value: types.ToolSpecification{
			Name:        aws.String(t.Name),
			Description: aws.String(t.Description),
			InputSchema: &types.ToolInputSchemaMemberJson{Value: document.NewLazyDocument(t.Schema)},
		}})
	}
	return &types.ToolConfiguration{Tools: tools}
}
