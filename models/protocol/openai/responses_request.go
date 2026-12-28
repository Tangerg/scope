package openai

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	sdkopenai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/tool"
)

// The same JSON array can decode as either arm of the SDK's input union.
func projectResponsesInputTokenCount(params *responses.ResponseNewParams) responses.InputTokenCountParams {
	count := responses.InputTokenCountParams{
		Model:              sdkopenai.String(string(params.Model)),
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
	// The count endpoint has no fields that only control generation.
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
		return err
	}
	if !found {
		return nil
	}
	for field := range fields {
		if responsesRequestField(field).coreOwned() {
			return fmt.Errorf("openai: responses: extension %q field %q: %w", extensionKey, field, metadata.ErrCoreOwnedField)
		}
	}
	if raw, exists := fields[string(responsesFieldReasoning)]; exists {
		var reasoningFields map[string]json.RawMessage
		if err := jsonv2.Unmarshal(raw, &reasoningFields); err != nil {
			return fmt.Errorf("openai: responses: extension %q field %q: %w", extensionKey, responsesFieldReasoning, err)
		}
		if _, exists := reasoningFields[string(responsesFieldReasoningEffort)]; exists {
			return fmt.Errorf("openai: responses: extension %q field %q.effort belongs to options.reasoning_effort: %w", extensionKey, responsesFieldReasoning, metadata.ErrCoreOwnedField)
		}
	}
	if raw, exists := fields[string(responsesFieldText)]; exists {
		var textFields map[string]json.RawMessage
		if err := jsonv2.Unmarshal(raw, &textFields); err != nil {
			return fmt.Errorf("openai: responses: extension %q field %q: %w", extensionKey, responsesFieldText, err)
		}
		if _, exists := textFields[string(responsesFieldTextFormat)]; exists {
			return fmt.Errorf("openai: responses: extension %q field %q.format belongs to options.output_format: %w", extensionKey, responsesFieldText, metadata.ErrCoreOwnedField)
		}
	}
	return nil
}

func mapResponsesOutputFormat(format *chat.OutputFormat) (responses.ResponseFormatTextConfigUnionParam, error) {
	switch format.Type {
	case chat.OutputFormatText:
		return responses.ResponseFormatTextConfigUnionParam{
			OfText: &shared.ResponseFormatTextParam{},
		}, nil
	case chat.OutputFormatJSON:
		return responses.ResponseFormatTextConfigUnionParam{
			OfJSONObject: &shared.ResponseFormatJSONObjectParam{},
		}, nil
	case chat.OutputFormatJSONSchema:
		schema, err := schemaFields(format.Schema.JSON())
		if err != nil {
			return responses.ResponseFormatTextConfigUnionParam{}, err
		}
		definition := responses.ResponseFormatTextJSONSchemaConfigParam{
			Name:   format.Name,
			Schema: schema,
			Strict: sdkopenai.Bool(true),
		}
		if format.Description != "" {
			definition.Description = sdkopenai.String(format.Description)
		}
		return responses.ResponseFormatTextConfigUnionParam{OfJSONSchema: &definition}, nil
	default:
		return responses.ResponseFormatTextConfigUnionParam{}, fmt.Errorf("openai: responses: unsupported output format %q", format.Type)
	}
}

func mapResponsesTools(definitions []tool.Definition) ([]responses.ToolUnionParam, error) {
	if len(definitions) == 0 {
		return nil, nil
	}
	tools := make([]responses.ToolUnionParam, 0, len(definitions))
	for index := range definitions {
		schema, err := schemaFields(definitions[index].InputSchema.JSON())
		if err != nil {
			return nil, fmt.Errorf("openai: responses: tools[%d].input_schema: %w", index, err)
		}
		tools = append(tools, responses.ToolUnionParam{OfFunction: &responses.FunctionToolParam{
			Name: definitions[index].Name, Description: sdkopenai.String(definitions[index].Description), Parameters: schema, Strict: sdkopenai.Bool(false),
		}})
	}
	return tools, nil
}

func mapResponsesInput(messages []chat.Message, reasoning responsesReasoningCodec, discovery *responsesDiscovery) (responses.ResponseInputParam, error) {
	items := make(responses.ResponseInputParam, 0, len(messages))
	for messageIndex := range messages {
		mapped, err := mapResponsesMessage(messages[messageIndex], reasoning, discovery)
		if err != nil {
			return nil, fmt.Errorf("openai: responses: messages[%d]: %w", messageIndex, err)
		}
		items = append(items, mapped...)
	}
	if discovery != nil && len(discovery.pending) != 0 {
		return nil, fmt.Errorf("%w: unfinished client search replay", chat.ErrInvalidRequest)
	}
	return items, nil
}

func mapResponsesMessage(message chat.Message, reasoning responsesReasoningCodec, discovery *responsesDiscovery) ([]responses.ResponseInputItemUnionParam, error) {
	switch message.Role {
	case chat.RoleSystem:
		return []responses.ResponseInputItemUnionParam{responsesEasyMessage(responses.EasyInputMessageRoleSystem, message.Text())}, nil
	case chat.RoleUser:
		items, err := mapResponsesUserContent(message.Parts)
		if err != nil {
			return nil, err
		}
		return []responses.ResponseInputItemUnionParam{{OfMessage: &responses.EasyInputMessageParam{
			Role:    responses.EasyInputMessageRoleUser,
			Content: responses.EasyInputMessageContentUnionParam{OfInputItemContentList: items},
		}}}, nil
	case chat.RoleAssistant:
		if len(message.Parts) == 0 {
			return nil, errors.New("assistant metadata has no replayable Responses content")
		}
		return mapResponsesAssistantItems(message.Parts, reasoning, discovery)
	case chat.RoleTool:
		return mapResponsesToolResults(message.Parts, discovery)
	default:
		return nil, fmt.Errorf("unsupported role %q", message.Role)
	}
}

func responsesEasyMessage(role responses.EasyInputMessageRole, text string) responses.ResponseInputItemUnionParam {
	return responses.ResponseInputItemUnionParam{OfMessage: &responses.EasyInputMessageParam{
		Role: role, Content: responses.EasyInputMessageContentUnionParam{OfString: sdkopenai.String(text)},
	}}
}

func mapResponsesUserContent(parts []chat.Part) (responses.ResponseInputMessageContentListParam, error) {
	items := make(responses.ResponseInputMessageContentListParam, 0, len(parts))
	for index := range parts {
		part := parts[index]
		switch part.Kind {
		case chat.PartText:
			items = append(items, responses.ResponseInputContentUnionParam{OfInputText: &responses.ResponseInputTextParam{Text: part.Text}})
		case chat.PartMedia:
			mapped, err := mapResponsesMedia(part.Media)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", index, err)
			}
			items = append(items, mapped)
		default:
			return nil, fmt.Errorf("parts[%d]: unsupported user part %q", index, part.Kind)
		}
	}
	return items, nil
}

func mapResponsesAssistantItems(parts []chat.Part, reasoning responsesReasoningCodec, discovery *responsesDiscovery) ([]responses.ResponseInputItemUnionParam, error) {
	assistant := responsesAssistantItems{
		reasoning: reasoning,
		discovery: discovery,
		items:     make([]responses.ResponseInputItemUnionParam, 0, len(parts)),
		replays:   make(map[string]*responsesReasoningReplay),
	}
	for index := range parts {
		if err := assistant.add(parts[index]); err != nil {
			return nil, fmt.Errorf("parts[%d]: %w", index, err)
		}
	}
	if err := assistant.resolveReasoning(); err != nil {
		return nil, err
	}
	return assistant.items, nil
}

// responsesAssistantItems collects the input items of an assistant message. A
// reasoning item takes its place with its first part, and resolveReasoning
// fills it once the state of all its parts is known.
type responsesAssistantItems struct {
	reasoning responsesReasoningCodec
	discovery *responsesDiscovery
	items     []responses.ResponseInputItemUnionParam
	replays   map[string]*responsesReasoningReplay
}

func (r *responsesAssistantItems) add(part chat.Part) error {
	switch part.Kind {
	case chat.PartText, chat.PartRefusal:
		return r.addText(part)
	case chat.PartReasoning:
		return r.addReasoning(part)
	case chat.PartDiscovery:
		return r.addDiscovery(part.Discovery)
	case chat.PartToolCall:
		return r.addToolCall(part)
	default:
		return fmt.Errorf("unsupported assistant part %q", part.Kind)
	}
}

func (r *responsesAssistantItems) addText(part chat.Part) error {
	item := responsesEasyMessage(responses.EasyInputMessageRoleAssistant, part.Text)
	phase, found, err := part.Metadata.Decode[responses.ResponseOutputMessagePhase](responsesMessagePhaseKey)
	if err != nil {
		return fmt.Errorf("message phase: %w", err)
	}
	if found {
		if !validResponsesPhase(phase) {
			return fmt.Errorf("invalid assistant phase %q", phase)
		}
		item.OfMessage.Phase = responses.EasyInputMessagePhase(phase)
	}
	r.items = append(r.items, item)
	return nil
}

func (r *responsesAssistantItems) addReasoning(part chat.Part) error {
	states, err := r.reasoning.decodeFrames(part.ReasoningState)
	if err != nil {
		return fmt.Errorf("reasoning state: %w", err)
	}
	if len(states) == 0 {
		return nil
	}
	id, err := states[0].itemID()
	if err != nil {
		return fmt.Errorf("reasoning state: %w", err)
	}
	replay, exists := r.replays[id]
	if !exists {
		replay = &responsesReasoningReplay{itemID: id}
		r.replays[id] = replay
		r.items = append(r.items, responses.ResponseInputItemUnionParam{OfReasoning: &responses.ResponseReasoningItemParam{ID: id}})
	}
	if err = replay.add(part, states); err != nil {
		return fmt.Errorf("reasoning state: %w", err)
	}
	return nil
}

func (r *responsesAssistantItems) addDiscovery(discovered *chat.ToolDiscoveryItem) error {
	if discovered.Provider != r.reasoning.provider {
		return fmt.Errorf("%w: discovery item requires its original Responses protocol", errors.ErrUnsupported)
	}
	item, err := r.discovery.replay(discovered)
	if err != nil {
		return err
	}
	r.items = append(r.items, item)
	return nil
}

func (r *responsesAssistantItems) addToolCall(part chat.Part) error {
	if r.discovery != nil && r.discovery.mode == chat.ToolDiscoveryClient && part.ToolCall.Name == chat.ToolSearchName {
		item, err := r.discovery.clientCall(part)
		if err != nil {
			return err
		}
		r.items = append(r.items, item)
		return nil
	}
	function := &responses.ResponseFunctionToolCallParam{
		CallID: part.ToolCall.ID, Name: part.ToolCall.Name, Arguments: part.ToolCall.Arguments,
	}
	if r.discovery != nil {
		if offer, offered := r.discovery.offers[function.Name]; offered {
			function.Name = offer.wireName
			if offer.namespace != "" {
				function.Namespace = sdkopenai.String(offer.namespace)
			}
		}
	}
	r.items = append(r.items, responses.ResponseInputItemUnionParam{OfFunctionCall: function})
	return nil
}

func (r *responsesAssistantItems) resolveReasoning() error {
	for index := range r.items {
		if r.items[index].OfReasoning == nil {
			continue
		}
		id := r.items[index].OfReasoning.ID
		item, err := r.replays[id].param()
		if err != nil {
			return fmt.Errorf("reasoning item %q: %w", id, err)
		}
		r.items[index] = responses.ResponseInputItemUnionParam{OfReasoning: &item}
	}
	return nil
}

func mapResponsesToolResults(parts []chat.Part, discovery *responsesDiscovery) ([]responses.ResponseInputItemUnionParam, error) {
	items := make([]responses.ResponseInputItemUnionParam, 0, len(parts))
	for index := range parts {
		result := parts[index].ToolResult
		if discovery != nil && discovery.mode == chat.ToolDiscoveryClient && result.Name == chat.ToolSearchName {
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
			CallID: sdkopenai.String(result.ID),
			Output: output,
		}})
	}
	return items, nil
}

func mapResponsesToolOutput(output tool.Output) (responses.ResponseInputItemFunctionCallOutputOutputUnionParam, error) {
	if len(output.Content) == 0 {
		return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: sdkopenai.String(string(output.Details))}, nil
	}
	items := make(responses.ResponseFunctionCallOutputItemListParam, 0, len(output.Content))
	for index := range output.Content {
		part := output.Content[index]
		switch part.Kind {
		case content.Text:
			items = append(items, responses.ResponseFunctionCallOutputItemParamOfInputText(part.Text))
		case content.Media:
			mapped, err := mapResponsesToolMedia(part.Media)
			if err != nil {
				return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{}, fmt.Errorf("content[%d]: %w", index, err)
			}
			items = append(items, mapped)
		default:
			return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{}, fmt.Errorf("content[%d]: unsupported part %q", index, part.Kind)
		}
	}
	return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfResponseFunctionCallOutputItemArray: items}, nil
}
