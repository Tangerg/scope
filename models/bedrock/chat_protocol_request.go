package bedrock

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/tool"
)

// Converse accepts tool calls and tool results only together with the
// definitions of their tools.
func refuseToolHistory(messages []types.Message) error {
	for messageIndex, message := range messages {
		for partIndex, part := range message.Content {
			switch part.(type) {
			case *types.ContentBlockMemberToolUse, *types.ContentBlockMemberToolResult:
				return fmt.Errorf("bedrock: Converse messages[%d].content[%d]: tool history requires enabled tool definitions: %w", messageIndex, partIndex, errors.ErrUnsupported)
			}
		}
	}
	return nil
}

func mapGuardrailOptions(options *GuardrailOptions) *types.GuardrailStreamConfiguration {
	if options == nil {
		return nil
	}
	return &types.GuardrailStreamConfiguration{
		GuardrailIdentifier:  aws.String(options.Identifier),
		GuardrailVersion:     aws.String(options.Version),
		Trace:                types.GuardrailTrace(options.Trace),
		StreamProcessingMode: types.GuardrailStreamProcessingMode(options.ProcessingMode),
	}
}

func mapOutputOptions(options chat.Options) (*types.OutputConfig, error) {
	format, err := mapOutputFormat(options.OutputFormat)
	if err != nil {
		return nil, err
	}
	if format == nil && options.ReasoningEffort == "" {
		return nil, nil
	}
	configuration := &types.OutputConfig{TextFormat: format}
	if options.ReasoningEffort != "" {
		configuration.Effort = aws.String(string(options.ReasoningEffort))
	}
	return configuration, nil
}

func mapOutputFormat(format *chat.OutputFormat) (*types.OutputFormat, error) {
	if format == nil || format.Type != chat.OutputFormatJSONSchema {
		return nil, nil
	}
	schema, err := format.SchemaAs[json.RawMessage]()
	if err != nil {
		return nil, err
	}
	return &types.OutputFormat{
		Type: types.OutputFormatTypeJsonSchema,
		Structure: &types.OutputFormatStructureMemberJsonSchema{Value: types.JsonSchemaDefinition{
			Name:        aws.String(format.Name),
			Description: aws.String(format.Description),
			Schema:      aws.String(string(schema)),
		}},
	}, nil
}

func mapPerformanceOptions(latency string) *types.PerformanceConfiguration {
	if latency == "" {
		return nil
	}
	return &types.PerformanceConfiguration{Latency: types.PerformanceConfigLatency(latency)}
}

func mapServiceTier(tier string) *types.ServiceTier {
	if tier == "" {
		return nil
	}
	return &types.ServiceTier{Type: types.ServiceTierType(tier)}
}

func mapInferenceOptions(options chat.Options) *types.InferenceConfiguration {
	configuration := &types.InferenceConfiguration{StopSequences: options.Stop}
	if options.MaxOutputTokens != nil {
		value := int32(*options.MaxOutputTokens)
		configuration.MaxTokens = &value
	}
	if options.Temperature != nil {
		value := float32(*options.Temperature)
		configuration.Temperature = &value
	}
	if options.TopP != nil {
		value := float32(*options.TopP)
		configuration.TopP = &value
	}
	return configuration
}

func mapProtocolMessages(messages []chat.Message) ([]types.SystemContentBlock, []types.Message, error) {
	var system []types.SystemContentBlock
	result := make([]types.Message, 0, len(messages))
	for messageIndex := range messages {
		message := messages[messageIndex]
		if message.Role == chat.RoleSystem {
			for partIndex := range message.Parts {
				system = append(system, &types.SystemContentBlockMemberText{Value: message.Parts[partIndex].Text})
			}
			continue
		}

		role := types.ConversationRoleUser
		if message.Role == chat.RoleAssistant {
			role = types.ConversationRoleAssistant
		}
		blocks := make([]types.ContentBlock, 0, len(message.Parts))
		for partIndex := range message.Parts {
			block, include, err := mapProtocolPart(message.Parts[partIndex])
			if err != nil {
				return nil, nil, fmt.Errorf("bedrock: messages[%d].parts[%d]: %w", messageIndex, partIndex, err)
			}
			if include {
				blocks = append(blocks, block)
			}
		}
		if len(blocks) == 0 {
			return nil, nil, fmt.Errorf("bedrock: messages[%d]: no parts are valid for Bedrock", messageIndex)
		}
		result = append(result, types.Message{Role: role, Content: blocks})
	}
	return system, result, nil
}

func mapProtocolPart(part chat.Part) (types.ContentBlock, bool, error) {
	switch part.Kind {
	case chat.PartText, chat.PartRefusal:
		return &types.ContentBlockMemberText{Value: part.Text}, true, nil
	case chat.PartMedia:
		block, err := mediaToBlock(part.Media)
		if err != nil {
			return nil, false, err
		}
		return block, true, nil
	case chat.PartReasoning:
		kind, found, err := ReasoningBlockKindOf(part)
		if err != nil {
			return nil, false, err
		}
		if !found {
			return nil, false, nil
		}
		if kind == ReasoningBlockRedacted {
			if len(part.ReasoningState) == 0 {
				return nil, false, errors.New("bedrock redacted reasoning requires opaque content")
			}
			return &types.ContentBlockMemberReasoningContent{Value: &types.ReasoningContentBlockMemberRedactedContent{Value: part.ReasoningState}}, true, nil
		}
		// Converse returns reasoning without a signature, for example from
		// DeepSeek, but does not accept it back.
		if len(part.ReasoningState) == 0 {
			return nil, false, nil
		}
		if part.Text == "" {
			return nil, false, errors.New("bedrock reasoning text requires text and its unmodified signature")
		}
		reasoning := types.ReasoningTextBlock{Text: aws.String(part.Text), Signature: aws.String(string(part.ReasoningState))}
		return &types.ContentBlockMemberReasoningContent{Value: &types.ReasoningContentBlockMemberReasoningText{Value: reasoning}}, true, nil
	case chat.PartToolCall:
		arguments, err := documentFromJSON([]byte(part.ToolCall.Request().Input()))
		if err != nil {
			return nil, false, fmt.Errorf("tool call arguments: %w", err)
		}
		return &types.ContentBlockMemberToolUse{Value: types.ToolUseBlock{
			ToolUseId: aws.String(part.ToolCall.ID),
			Name:      aws.String(part.ToolCall.Name),
			Input:     arguments,
		}}, true, nil
	case chat.PartToolResult:
		status := types.ToolResultStatusSuccess
		if part.ToolResult.IsError {
			status = types.ToolResultStatusError
		}
		blocks, err := mapToolResultContent(part.ToolResult.Output)
		if err != nil {
			return nil, false, fmt.Errorf("tool result output: %w", err)
		}
		return &types.ContentBlockMemberToolResult{Value: types.ToolResultBlock{
			ToolUseId: aws.String(part.ToolResult.ID),
			Status:    status,
			Content:   blocks,
		}}, true, nil
	default:
		return nil, false, fmt.Errorf("unsupported part kind %q", part.Kind)
	}
}

func mapToolResultContent(output tool.Output) ([]types.ToolResultContentBlock, error) {
	if len(output.Content) == 0 {
		if len(output.Details) == 0 {
			return []types.ToolResultContentBlock{&types.ToolResultContentBlockMemberText{}}, nil
		}
		value, err := documentFromJSON(output.Details)
		if err != nil {
			return nil, err
		}
		return []types.ToolResultContentBlock{
			&types.ToolResultContentBlockMemberJson{Value: value},
		}, nil
	}
	blocks := make([]types.ToolResultContentBlock, 0, len(output.Content))
	for index := range output.Content {
		part := output.Content[index]
		switch part.Kind {
		case content.Text:
			blocks = append(blocks, &types.ToolResultContentBlockMemberText{Value: part.Text})
		case content.Media:
			mapped, err := mediaToBlock(part.Media)
			if err != nil {
				return nil, fmt.Errorf("content[%d]: %w", index, err)
			}
			switch block := mapped.(type) {
			case *types.ContentBlockMemberImage:
				blocks = append(blocks, &types.ToolResultContentBlockMemberImage{Value: block.Value})
			case *types.ContentBlockMemberDocument:
				blocks = append(blocks, &types.ToolResultContentBlockMemberDocument{Value: block.Value})
			case *types.ContentBlockMemberVideo:
				blocks = append(blocks, &types.ToolResultContentBlockMemberVideo{Value: block.Value})
			default:
				return nil, fmt.Errorf("content[%d]: Bedrock Tool results do not support media type %q", index, part.Media.MIME)
			}
		default:
			return nil, fmt.Errorf("content[%d]: unsupported part %q", index, part.Kind)
		}
	}
	return blocks, nil
}

func mapProtocolTools(definitions []tool.Definition, choice *chat.ToolChoice) (*types.ToolConfiguration, error) {
	if len(definitions) == 0 {
		return nil, nil
	}
	if choice != nil && choice.Mode == chat.ToolChoiceNone {
		return nil, nil
	}
	if choice != nil && choice.Parallelism == chat.ToolParallelismSingle {
		return nil, errors.New("bedrock: single tool-call parallelism is not supported by Converse")
	}
	tools := make([]types.Tool, 0, len(definitions))
	for index := range definitions {
		schema, err := documentFromJSON(definitions[index].InputSchema.JSON())
		if err != nil {
			return nil, fmt.Errorf("bedrock: tools[%d].input_schema: %w", index, err)
		}
		tools = append(tools, &types.ToolMemberToolSpec{Value: types.ToolSpecification{
			Name:        aws.String(definitions[index].Name),
			Description: aws.String(definitions[index].Description),
			InputSchema: &types.ToolInputSchemaMemberJson{Value: schema},
		}})
	}
	configuration := &types.ToolConfiguration{Tools: tools}
	if choice == nil {
		return configuration, nil
	}
	switch choice.Mode {
	case chat.ToolChoiceAuto:
		configuration.ToolChoice = &types.ToolChoiceMemberAuto{}
	case chat.ToolChoiceRequired:
		configuration.ToolChoice = &types.ToolChoiceMemberAny{}
	case chat.ToolChoiceNamed:
		configuration.ToolChoice = &types.ToolChoiceMemberTool{Value: types.SpecificToolChoice{Name: aws.String(choice.Name)}}
	default:
		return nil, fmt.Errorf("bedrock: unsupported tool choice mode %q", choice.Mode)
	}
	return configuration, nil
}
