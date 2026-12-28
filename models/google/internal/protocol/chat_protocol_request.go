package protocol

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/content"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/tool"
)

const (
	RequestExtensionKey = GoogleProvider + RequestExtensionSuffix

	chatOutputFormatOwner = "options.output_format"
	chatToolsOwner        = "tools"
	toolResultOutputField = "output"
	toolResultErrorField  = "error"
)

var chatCoreFieldOwners = [...]struct{ name, member, owner string }{
	{"temperature", "", "options.temperature"},
	{"topP", "", "options.top_p"},
	{"topK", "", "options.top_k"},
	{"maxOutputTokens", "", "options.max_output_tokens"},
	{"stopSequences", "", "options.stop"},
	{"presencePenalty", "", "options.presence_penalty"},
	{"frequencyPenalty", "", "options.frequency_penalty"},
	{"responseMimeType", "", chatOutputFormatOwner},
	{"responseSchema", "", chatOutputFormatOwner},
	{generationResponseSchemaField, "", chatOutputFormatOwner},
	{generationSystemField, "", "messages"},

	{"thinkingConfig", "thinkingLevel", "options.reasoning_effort"},
	{"toolConfig", "functionCallingConfig", "tool_choice"},
}

func mapProtocolRequest(provider string, defaults chat.Options, req *chat.Request) (string, []*genai.Content, *genai.GenerateContentConfig, error) {
	req, err := req.Resolve(defaults)
	if err != nil {
		return "", nil, nil, fmt.Errorf("google: request: %w", err)
	}
	if req.Discovery != nil {
		return "", nil, nil, fmt.Errorf("google: %w: native tool discovery", errors.ErrUnsupported)
	}
	config, err := mapProtocolOptions(provider, req.Options)
	if err != nil {
		return "", nil, nil, err
	}
	if err = mapProtocolToolChoice(req.ToolChoice, config); err != nil {
		return "", nil, nil, err
	}

	system, contents, err := mapProtocolMessages(provider, req.Messages)
	if err != nil {
		return "", nil, nil, err
	}
	config.SystemInstruction = system
	tools, err := mapProtocolTools(req.Tools)
	if err != nil {
		return "", nil, nil, err
	}
	config.Tools = append(config.Tools, tools...)
	return req.Options.Model, contents, config, nil
}

func mapProtocolOptions(provider string, options chat.Options) (*genai.GenerateContentConfig, error) {
	config, err := decodeProtocolConfig(provider, options.Extensions)
	if err != nil {
		return nil, err
	}
	if err = mapProtocolSampling(options, config); err != nil {
		return nil, err
	}
	if err = mapProtocolThinking(options.ReasoningEffort, config); err != nil {
		return nil, err
	}
	if err = mapProtocolOutputFormat(options.OutputFormat, config); err != nil {
		return nil, err
	}
	return config, nil
}

func mapProtocolSampling(options chat.Options, config *genai.GenerateContentConfig) error {
	if options.MaxOutputTokens != nil {
		if *options.MaxOutputTokens > math.MaxInt32 {
			return errors.New("google: options.max_output_tokens exceeds int32")
		}
		config.MaxOutputTokens = int32(*options.MaxOutputTokens)
	}
	config.Temperature = float32Of(options.Temperature)
	config.TopK = float32Of(options.TopK)
	config.TopP = float32Of(options.TopP)
	config.FrequencyPenalty = float32Of(options.FrequencyPenalty)
	config.PresencePenalty = float32Of(options.PresencePenalty)
	if len(options.Stop) > 0 {
		config.StopSequences = slices.Clone(options.Stop)
	}
	return nil
}

func float32Of[T float64 | int64](value *T) *float32 {
	if value == nil {
		return nil
	}
	return new(float32(*value))
}

func mapProtocolThinking(effort chat.ReasoningEffort, config *genai.GenerateContentConfig) error {
	if effort == "" {
		return nil
	}
	if config.ThinkingConfig != nil && config.ThinkingConfig.ThinkingBudget != nil {
		return errors.New("google: options.reasoning_effort and thinkingConfig.thinkingBudget are mutually exclusive")
	}
	if config.ThinkingConfig == nil {
		config.ThinkingConfig = &genai.ThinkingConfig{}
	}
	config.ThinkingConfig.ThinkingLevel = genai.ThinkingLevel(strings.ToUpper(string(effort)))
	return nil
}

func mapProtocolOutputFormat(format *chat.OutputFormat, config *genai.GenerateContentConfig) error {
	if format == nil {
		return nil
	}
	config.ResponseSchema = nil
	config.ResponseJsonSchema = nil
	switch format.Type {
	case chat.OutputFormatText:
		config.ResponseMIMEType = "text/plain"
	case chat.OutputFormatJSON:
		config.ResponseMIMEType = "application/json"
	case chat.OutputFormatJSONSchema:
		schema, err := format.SchemaAs[json.RawMessage]()
		if err != nil {
			return fmt.Errorf("google: output schema: %w", err)
		}
		config.ResponseMIMEType = "application/json"
		config.ResponseJsonSchema = schema
	default:
		return fmt.Errorf("google: unsupported output format %q", format.Type)
	}
	return nil
}

func decodeProtocolConfig(provider string, extensions metadata.Extensions) (*genai.GenerateContentConfig, error) {
	extensionKey := protocolKey(provider, RequestExtensionSuffix)
	config, fields, err := decodeSingleCandidateConfig(extensions, extensionKey)
	if err != nil {
		return nil, err
	}
	for _, field := range chatCoreFieldOwners {
		value, exists := fields[field.name]
		if !exists {
			continue
		}
		name := field.name
		if field.member != "" {
			var members map[string]json.RawMessage
			if err := jsonv2.Unmarshal(value, &members); err != nil {
				return nil, fmt.Errorf("google: extension %q field %q: %w", extensionKey, field.name, err)
			}
			if _, exists := members[field.member]; !exists {
				continue
			}
			name += "." + field.member
		}
		return nil, fmt.Errorf("google: extension %q field %q belongs to %s: %w", extensionKey, name, field.owner, metadata.ErrCoreOwnedField)
	}
	if value, exists := fields[generationToolsField]; exists {
		var tools []map[string]json.RawMessage
		if err := jsonv2.Unmarshal(value, &tools); err != nil {
			return nil, fmt.Errorf("google: extension %q field %q: %w", extensionKey, generationToolsField, err)
		}
		for index, entry := range tools {
			if _, exists := entry[generationDeclarationsField]; exists {
				return nil, fmt.Errorf("google: extension %q field %s[%d].%s belongs to %s: %w", extensionKey, generationToolsField, index, generationDeclarationsField, chatToolsOwner, metadata.ErrCoreOwnedField)
			}
		}
	}
	return config, nil
}

func mapProtocolMessages(provider string, messages []chat.Message) (*genai.Content, []*genai.Content, error) {
	var systemParts []*genai.Part
	contents := make([]*genai.Content, 0, len(messages))
	for i := range messages {
		message := messages[i]
		switch message.Role {
		case chat.RoleSystem:
			for j := range message.Parts {
				systemParts = append(systemParts, genai.NewPartFromText(message.Parts[j].Text))
			}
		case chat.RoleUser:
			parts, err := mapProtocolUserParts(provider, message.Parts)
			if err != nil {
				return nil, nil, fmt.Errorf("google: messages[%d]: %w", i, err)
			}
			contents = append(contents, genai.NewContentFromParts(parts, genai.RoleUser))
		case chat.RoleAssistant:
			parts, err := mapProtocolAssistantParts(provider, message.Parts)
			if err != nil {
				return nil, nil, fmt.Errorf("google: messages[%d]: %w", i, err)
			}
			trailing, _, err := message.Metadata.Decode[serverToolParts](protocolKey(provider, serverToolPartsMetadataSuffix))
			if err != nil {
				return nil, nil, fmt.Errorf("google: messages[%d]: trailing server tools: %w", i, err)
			}
			parts = append(parts, trailing...)
			if len(parts) == 0 {
				return nil, nil, fmt.Errorf("google: messages[%d]: assistant message has no replayable content", i)
			}
			contents = append(contents, genai.NewContentFromParts(parts, genai.RoleModel))
		case chat.RoleTool:
			parts := make([]*genai.Part, 0, len(message.Parts))
			for j := range message.Parts {
				result := message.Parts[j].ToolResult
				response, responseParts, err := protocolToolResult(result.Output, result.IsError)
				if err != nil {
					return nil, nil, fmt.Errorf("google: messages[%d].parts[%d].tool_result.output: %w", i, j, err)
				}
				parts = append(parts, &genai.Part{FunctionResponse: &genai.FunctionResponse{
					ID:       result.ID,
					Name:     result.Name,
					Response: response,
					Parts:    responseParts,
				}})
			}
			contents = append(contents, genai.NewContentFromParts(parts, genai.RoleUser))
		default:
			return nil, nil, fmt.Errorf("google: messages[%d]: unsupported role %q", i, message.Role)
		}
	}
	var system *genai.Content
	if len(systemParts) > 0 {
		system = genai.NewContentFromParts(systemParts, "")
	}
	return system, contents, nil
}

func mapProtocolUserParts(provider string, parts []chat.Part) ([]*genai.Part, error) {
	mapped := make([]*genai.Part, 0, len(parts))
	for i := range parts {
		switch parts[i].Kind {
		case chat.PartText:
			mapped = append(mapped, genai.NewPartFromText(parts[i].Text))
		case chat.PartMedia:
			part, err := mapProtocolMedia(provider, parts[i].Media)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", i, err)
			}
			mapped = append(mapped, part)
		default:
			return nil, fmt.Errorf("parts[%d]: unsupported user part %q", i, parts[i].Kind)
		}
	}
	return mapped, nil
}

func mapProtocolAssistantParts(provider string, parts []chat.Part) ([]*genai.Part, error) {
	mapped := make([]*genai.Part, 0, len(parts))
	for i := range parts {
		part := parts[i]
		stateKey := protocolKey(provider, partReplayStateMetadataSuffix)
		state, found, err := part.Metadata.Decode[partReplayState](stateKey)
		if err != nil {
			return nil, fmt.Errorf("parts[%d].metadata[%q]: %w", i, stateKey, err)
		}
		mapped = append(mapped, state.Before...)
		switch part.Kind {
		case chat.PartText, chat.PartRefusal:
			mapped = append(mapped, genai.NewPartFromText(part.Text))
		case chat.PartReasoning:
			reasoning := &genai.Part{Text: part.Text, Thought: true}
			if state.SignedReasoning {
				reasoning.ThoughtSignature = slices.Clone(part.ReasoningState)
			}
			if reasoning.Text == "" && len(reasoning.ThoughtSignature) == 0 {
				continue
			}
			mapped = append(mapped, reasoning)
		case chat.PartToolCall:
			var arguments map[string]json.RawMessage
			if err := jsonv2.Unmarshal([]byte(part.ToolCall.Request().Input()), &arguments); err != nil {
				return nil, fmt.Errorf("parts[%d].tool_call.arguments: %w", i, err)
			}
			mapped = append(mapped, &genai.Part{FunctionCall: &genai.FunctionCall{
				ID:   part.ToolCall.ID,
				Name: part.ToolCall.Name,
				Args: protocolJSONFields(arguments),
			}})
		case chat.PartMedia:
			mediaPart, err := mapProtocolMedia(provider, part.Media)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", i, err)
			}
			mapped = append(mapped, mediaPart)
		default:
			return nil, fmt.Errorf("parts[%d]: unsupported assistant part %q", i, part.Kind)
		}
		if found {
			if err := state.apply(mapped[len(mapped)-1], part.Kind); err != nil {
				return nil, fmt.Errorf("parts[%d].metadata[%q]: %w", i, stateKey, err)
			}
		}
	}
	return mapped, nil
}

func mapProtocolMedia(provider string, value *media.Media) (*genai.Part, error) {
	if err := validateProtocolMedia(provider, value); err != nil {
		return nil, err
	}
	switch value.Source.Kind {
	case media.SourceBytes:
		data, err := value.Bytes()
		if err != nil {
			return nil, err
		}
		part := genai.NewPartFromBytes(data, value.MIME)
		part.InlineData.DisplayName = value.Name
		return part, nil
	case media.SourceURI:
		uri, err := value.URI()
		if err != nil {
			return nil, err
		}
		part := genai.NewPartFromURI(uri, value.MIME)
		part.FileData.DisplayName = value.Name
		return part, nil
	default:
		return nil, fmt.Errorf("media source %q is unsupported", value.Source.Kind)
	}
}

func protocolToolResult(output tool.Output, isError bool) (map[string]any, []*genai.FunctionResponsePart, error) {
	if len(output.Content) == 0 {
		return protocolToolResultJSON(output.Details, isError), nil, nil
	}
	var text strings.Builder
	parts := make([]*genai.FunctionResponsePart, 0, len(output.Content))
	for index := range output.Content {
		part := output.Content[index]
		switch part.Kind {
		case content.Text:
			text.WriteString(part.Text)
		case content.Media:
			mapped, err := mapProtocolToolMedia(part.Media)
			if err != nil {
				return nil, nil, fmt.Errorf("content[%d]: %w", index, err)
			}
			parts = append(parts, mapped)
		default:
			return nil, nil, fmt.Errorf("content[%d]: unsupported part %q", index, part.Kind)
		}
	}
	return protocolToolResultJSON([]byte(text.String()), isError), parts, nil
}

func mapProtocolToolMedia(value *media.Media) (*genai.FunctionResponsePart, error) {
	if err := value.RequireMIME(); err != nil {
		return nil, err
	}
	switch value.Source.Kind {
	case media.SourceBytes:
		data, err := value.Bytes()
		if err != nil {
			return nil, err
		}
		part := genai.NewFunctionResponsePartFromBytes(data, value.MIME)
		part.InlineData.DisplayName = value.Name
		return part, nil
	case media.SourceURI:
		uri, err := value.URI()
		if err != nil {
			return nil, err
		}
		part := genai.NewFunctionResponsePartFromURI(uri, value.MIME)
		part.FileData.DisplayName = value.Name
		return part, nil
	default:
		return nil, fmt.Errorf("media source %q is unsupported", value.Source.Kind)
	}
}

func protocolToolResultJSON(result []byte, isError bool) map[string]any {
	key := toolResultOutputField
	if isError {
		key = toolResultErrorField
	}
	if jsontext.Value(result).IsValid() {
		return map[string]any{key: json.RawMessage(bytes.Clone(result))}
	}
	return map[string]any{key: string(result)}
}

func protocolJSONFields(fields map[string]json.RawMessage) map[string]any {
	if fields == nil {
		return nil
	}
	native := make(map[string]any, len(fields))
	for name, value := range fields {
		native[name] = value
	}
	return native
}

func mapProtocolTools(definitions []tool.Definition) ([]*genai.Tool, error) {
	if len(definitions) == 0 {
		return nil, nil
	}
	declarations := make([]*genai.FunctionDeclaration, 0, len(definitions))
	for i := range definitions {
		var schema map[string]json.RawMessage
		if err := jsonv2.Unmarshal(definitions[i].InputSchema.JSON(), &schema); err != nil {
			return nil, fmt.Errorf("google: tools[%d].input_schema: %w", i, err)
		}
		declarations = append(declarations, &genai.FunctionDeclaration{
			Name:                 definitions[i].Name,
			Description:          definitions[i].Description,
			ParametersJsonSchema: schema,
		})
	}
	return []*genai.Tool{{FunctionDeclarations: declarations}}, nil
}

func mapProtocolToolChoice(choice *chat.ToolChoice, config *genai.GenerateContentConfig) error {
	if choice == nil {
		return nil
	}
	if choice.Parallelism == chat.ToolParallelismSingle {
		return errors.New("google: single tool-call parallelism is not supported")
	}
	functionCalling := &genai.FunctionCallingConfig{}
	switch choice.Mode {
	case chat.ToolChoiceAuto:
		functionCalling.Mode = genai.FunctionCallingConfigModeAuto
	case chat.ToolChoiceNone:
		functionCalling.Mode = genai.FunctionCallingConfigModeNone
	case chat.ToolChoiceRequired:
		functionCalling.Mode = genai.FunctionCallingConfigModeAny
	case chat.ToolChoiceNamed:
		functionCalling.Mode = genai.FunctionCallingConfigModeAny
		functionCalling.AllowedFunctionNames = []string{choice.Name}
	default:
		return fmt.Errorf("google: unsupported tool choice mode %q", choice.Mode)
	}
	if config.ToolConfig == nil {
		config.ToolConfig = &genai.ToolConfig{}
	}
	config.ToolConfig.FunctionCallingConfig = functionCalling
	return nil
}
