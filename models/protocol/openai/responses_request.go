package openai

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	corecontent "github.com/Tangerg/scope/core/content"

	openaisdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

// The count endpoint also accepts replay items. The same JSON array can
// decode as either union arm, so keep the input form selected by project.
func projectResponsesInputTokenCount(params *responses.ResponseNewParams) responses.InputTokenCountParams {
	count := responses.InputTokenCountParams{
		Model:              openaisdk.String(string(params.Model)),
		Instructions:       params.Instructions,
		Conversation:       responses.InputTokenCountParamsConversationUnion(params.Conversation),
		PreviousResponseID: params.PreviousResponseID,
		Input:              responses.InputTokenCountParamsInputUnion{OfResponseInputItemArray: params.Input.OfInputItemList},
		Reasoning:          params.Reasoning,
		Text:               responses.InputTokenCountParamsText{Format: params.Text.Format, Verbosity: string(params.Text.Verbosity)},
		Tools:              params.Tools,
		ToolChoice: responses.InputTokenCountParamsToolChoiceUnion{
			OfToolChoiceMode: params.ToolChoice.OfToolChoiceMode,
			OfFunctionTool:   params.ToolChoice.OfFunctionTool,
		},
		ParallelToolCalls: params.ParallelToolCalls,
		Truncation:        responses.InputTokenCountParamsTruncation(params.Truncation),
		AccessPrograms:    responses.InputTokenCountParamsAccessPrograms(params.AccessPrograms),
	}
	// Dialects can supply additional provider-owned fields. Generation-only
	// controls have no representation on the count endpoint.
	var extra map[string]any
	for name, value := range params.ExtraFields() {
		switch name {
		case "conversation", "previous_response_id", "truncation", "access_programs", "personality":
			if extra == nil {
				extra = make(map[string]any)
			}
			extra[name] = value
		}
	}
	count.SetExtraFields(extra)
	return count
}

func rejectCoreOwnedResponsesExtension(extensions metadata.Extensions, extensionKey string) error {
	fields, found, err := extensions.Decode[map[string]json.RawMessage](extensionKey)
	if err != nil {
		return fmt.Errorf("openai responses: extension %q: %w", extensionKey, err)
	}
	if !found {
		return nil
	}
	for field := range fields {
		if responsesRequestField(field).coreOwned() {
			return fmt.Errorf("openai responses: extension %q field %q: %w", extensionKey, field, metadata.ErrCoreOwnedField)
		}
	}
	if raw, exists := fields[string(responsesFieldReasoning)]; exists {
		var reasoningFields map[string]json.RawMessage
		if err := jsonv2.Unmarshal(raw, &reasoningFields); err != nil {
			return fmt.Errorf("openai responses: extension %q field %q: %w", extensionKey, responsesFieldReasoning, err)
		}
		if _, exists := reasoningFields[string(responsesFieldReasoningEffort)]; exists {
			return fmt.Errorf("openai responses: extension %q field %q.effort belongs to options.reasoning_effort: %w", extensionKey, responsesFieldReasoning, metadata.ErrCoreOwnedField)
		}
	}
	if raw, exists := fields[string(responsesFieldText)]; exists {
		var textFields map[string]json.RawMessage
		if err := jsonv2.Unmarshal(raw, &textFields); err != nil {
			return fmt.Errorf("openai responses: extension %q field %q: %w", extensionKey, responsesFieldText, err)
		}
		if _, exists := textFields[string(responsesFieldTextFormat)]; exists {
			return fmt.Errorf("openai responses: extension %q field %q.format belongs to options.output_format: %w", extensionKey, responsesFieldText, metadata.ErrCoreOwnedField)
		}
	}
	return nil
}

func mapResponsesOutputFormat(format *corechat.OutputFormat) (responses.ResponseFormatTextConfigUnionParam, error) {
	switch format.Type {
	case corechat.OutputFormatText:
		return responses.ResponseFormatTextConfigUnionParam{
			OfText: &shared.ResponseFormatTextParam{},
		}, nil
	case corechat.OutputFormatJSON:
		return responses.ResponseFormatTextConfigUnionParam{
			OfJSONObject: &shared.ResponseFormatJSONObjectParam{},
		}, nil
	case corechat.OutputFormatJSONSchema:
		schema, err := nativeOutputSchema(format)
		if err != nil {
			return responses.ResponseFormatTextConfigUnionParam{}, err
		}
		definition := responses.ResponseFormatTextJSONSchemaConfigParam{
			Name:   format.Name,
			Schema: schema,
			Strict: openaisdk.Bool(true),
		}
		if format.Description != "" {
			definition.Description = openaisdk.String(format.Description)
		}
		return responses.ResponseFormatTextConfigUnionParam{OfJSONSchema: &definition}, nil
	default:
		return responses.ResponseFormatTextConfigUnionParam{}, fmt.Errorf("openai responses: unsupported output format %q", format.Type)
	}
}

func mapResponsesTools(definitions []toolcontract.Definition) ([]responses.ToolUnionParam, error) {
	if len(definitions) == 0 {
		return nil, nil
	}
	tools := make([]responses.ToolUnionParam, 0, len(definitions))
	for index := range definitions {
		var encodedSchema metadata.Map
		if err := jsonv2.Unmarshal(definitions[index].InputSchema.JSON(), &encodedSchema); err != nil {
			return nil, fmt.Errorf("openai responses: tools[%d].input_schema: %w", index, err)
		}
		schema := encodedSchema.RawValues()
		tools = append(tools, responses.ToolUnionParam{OfFunction: &responses.FunctionToolParam{
			Name: definitions[index].Name, Description: openaisdk.String(definitions[index].Description), Parameters: schema, Strict: openaisdk.Bool(false),
		}})
	}
	return tools, nil
}

func mapResponsesInput(messages []corechat.Message, reasoning responsesReasoningCodec, discovery *responsesDiscovery) (responses.ResponseInputParam, error) {
	items := make(responses.ResponseInputParam, 0, len(messages))
	for messageIndex := range messages {
		mapped, err := mapResponsesMessage(messages[messageIndex], reasoning, discovery)
		if err != nil {
			return nil, fmt.Errorf("openai responses: messages[%d]: %w", messageIndex, err)
		}
		items = append(items, mapped...)
	}
	if discovery != nil && len(discovery.pending) != 0 {
		return nil, fmt.Errorf("%w: unfinished client search replay", corechat.ErrInvalidRequest)
	}
	return items, nil
}

func mapResponsesMessage(message corechat.Message, reasoning responsesReasoningCodec, discovery *responsesDiscovery) ([]responses.ResponseInputItemUnionParam, error) {
	switch message.Role {
	case corechat.RoleSystem:
		return []responses.ResponseInputItemUnionParam{responsesEasyMessage(responses.EasyInputMessageRoleSystem, message.Text())}, nil
	case corechat.RoleUser:
		content, err := mapResponsesUserContent(message.Parts)
		if err != nil {
			return nil, err
		}
		return []responses.ResponseInputItemUnionParam{{OfMessage: &responses.EasyInputMessageParam{
			Role:    responses.EasyInputMessageRoleUser,
			Content: responses.EasyInputMessageContentUnionParam{OfInputItemContentList: content},
		}}}, nil
	case corechat.RoleAssistant:
		if len(message.Parts) == 0 {
			return nil, errors.New("assistant metadata has no replayable Responses content")
		}
		return mapResponsesAssistantItems(message.Parts, reasoning, discovery)
	case corechat.RoleTool:
		return mapResponsesToolResults(message.Parts, discovery)
	default:
		return nil, fmt.Errorf("unsupported role %q", message.Role)
	}
}

func responsesEasyMessage(role responses.EasyInputMessageRole, text string) responses.ResponseInputItemUnionParam {
	return responses.ResponseInputItemUnionParam{OfMessage: &responses.EasyInputMessageParam{
		Role: role, Content: responses.EasyInputMessageContentUnionParam{OfString: openaisdk.String(text)},
	}}
}

func mapResponsesUserContent(parts []corechat.Part) (responses.ResponseInputMessageContentListParam, error) {
	content := make(responses.ResponseInputMessageContentListParam, 0, len(parts))
	for index := range parts {
		part := parts[index]
		switch part.Kind {
		case corechat.PartText:
			content = append(content, responses.ResponseInputContentUnionParam{OfInputText: &responses.ResponseInputTextParam{Text: part.Text}})
		case corechat.PartMedia:
			mapped, err := mapResponsesMedia(part.Media)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", index, err)
			}
			content = append(content, mapped)
		default:
			return nil, fmt.Errorf("parts[%d]: unsupported user part %q", index, part.Kind)
		}
	}
	return content, nil
}

func mapResponsesAssistantItems(parts []corechat.Part, reasoning responsesReasoningCodec, discovery *responsesDiscovery) ([]responses.ResponseInputItemUnionParam, error) {
	items := make([]responses.ResponseInputItemUnionParam, 0, len(parts))
	replays := make(map[string]*responsesReasoningReplay)
	for partIndex := range parts {
		part := parts[partIndex]
		switch part.Kind {
		case corechat.PartText, corechat.PartRefusal:
			item := responsesEasyMessage(responses.EasyInputMessageRoleAssistant, part.Text)
			phase, found, err := part.Metadata.Decode[responses.ResponseOutputMessagePhase](responsesMessagePhaseKey)
			if err != nil {
				return nil, fmt.Errorf("parts[%d].message phase: %w", partIndex, err)
			}
			if found {
				if !validResponsesPhase(phase) {
					return nil, fmt.Errorf("parts[%d]: invalid assistant phase %q", partIndex, phase)
				}
				item.OfMessage.Phase = responses.EasyInputMessagePhase(phase)
			}
			items = append(items, item)
		case corechat.PartReasoning:
			if len(part.ReasoningState) == 0 {
				continue
			}
			states, err := reasoning.decodeFrames(part.ReasoningState)
			if err != nil {
				return nil, fmt.Errorf("parts[%d].reasoning state: %w", partIndex, err)
			}
			if len(states) == 0 {
				// Visible text remains portable; native reasoning requires an
				// identity issued by this binding's provider.
				continue
			}
			id, err := states[0].itemID()
			if err != nil {
				return nil, err
			}
			replay, exists := replays[id]
			if !exists {
				replay = &responsesReasoningReplay{itemID: id}
				replays[id] = replay
				items = append(items, responses.ResponseInputItemUnionParam{OfReasoning: &responses.ResponseReasoningItemParam{ID: id}})
			}
			if err := replay.add(part, states); err != nil {
				return nil, fmt.Errorf("parts[%d].reasoning state: %w", partIndex, err)
			}
		case corechat.PartDiscovery:
			item, err := discovery.replay(part.Discovery)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", partIndex, err)
			}
			items = append(items, item)
		case corechat.PartToolCall:
			if discovery != nil && discovery.mode == corechat.ToolDiscoveryClient && part.ToolCall.Name == corechat.ToolSearchName {
				item, err := discovery.clientCall(part)
				if err != nil {
					return nil, err
				}
				items = append(items, item)
				continue
			}
			function := &responses.ResponseFunctionToolCallParam{
				CallID: part.ToolCall.ID, Name: part.ToolCall.Name, Arguments: part.ToolCall.Arguments,
			}
			if discovery != nil {
				offer := discovery.offers[function.Name]
				if _, err := discovery.callName(offer.wireName, offer.namespace); err != nil {
					return nil, fmt.Errorf("%w: replay tool call: %w", corechat.ErrInvalidRequest, err)
				}
				function.Name = offer.wireName
				if offer.namespace != "" {
					function.Namespace = openaisdk.String(offer.namespace)
				}
			}
			items = append(items, responses.ResponseInputItemUnionParam{OfFunctionCall: function})
		default:
			return nil, fmt.Errorf("parts[%d]: unsupported assistant part %q", partIndex, part.Kind)
		}
	}
	for index := range items {
		if items[index].OfReasoning == nil {
			continue
		}
		id := items[index].OfReasoning.ID
		replay := replays[id]
		item, err := replay.param()
		if err != nil {
			return nil, fmt.Errorf("reasoning item %q: %w", id, err)
		}
		items[index] = responses.ResponseInputItemUnionParam{OfReasoning: &item}
	}
	return items, nil
}

func mapResponsesToolResults(parts []corechat.Part, discovery *responsesDiscovery) ([]responses.ResponseInputItemUnionParam, error) {
	items := make([]responses.ResponseInputItemUnionParam, 0, len(parts))
	for index := range parts {
		result := parts[index].ToolResult
		if discovery != nil && discovery.mode == corechat.ToolDiscoveryClient && result.Name == corechat.ToolSearchName {
			item, err := discovery.clientResult(*result)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
			continue
		}
		output, err := mapResponsesToolOutput(result.MarkedOutput())
		if err != nil {
			return nil, fmt.Errorf("parts[%d].tool_result.output: %w", index, err)
		}
		items = append(items, responses.ResponseInputItemUnionParam{OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
			CallID: openaisdk.String(result.ID),
			Output: output,
		}})
	}
	return items, nil
}

func mapResponsesToolOutput(output toolcontract.Output) (responses.ResponseInputItemFunctionCallOutputOutputUnionParam, error) {
	if len(output.Content) == 0 {
		return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: openaisdk.String(string(output.Details))}, nil
	}
	content := make(responses.ResponseFunctionCallOutputItemListParam, 0, len(output.Content))
	for index := range output.Content {
		part := output.Content[index]
		switch part.Kind {
		case corecontent.Text:
			content = append(content, responses.ResponseFunctionCallOutputItemParamOfInputText(part.Text))
		case corecontent.Media:
			mapped, err := mapResponsesToolMedia(part.Media)
			if err != nil {
				return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{}, fmt.Errorf("content[%d]: %w", index, err)
			}
			content = append(content, mapped)
		default:
			return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{}, fmt.Errorf("content[%d]: unsupported part %q", index, part.Kind)
		}
	}
	return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfResponseFunctionCallOutputItemArray: content}, nil
}
