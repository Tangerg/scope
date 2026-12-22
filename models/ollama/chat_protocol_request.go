package ollama

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

const (
	// RequestExtensionKey stores official Ollama /api/chat request fields that
	// have no provider-neutral Core equivalent. Unknown and Core-owned fields are
	// rejected; options remains an open native map. Think belongs exclusively here
	// because it admits both booleans and levels.
	RequestExtensionKey = Provider + "/request"

	protocolGeneratedToolPrefix = "ollama/generated/"
	maximumTopLogprobs          = 20
)

func mapProtocolRequest(defaults corechat.Options, req *corechat.Request) (*nativeChatRequest, error) {
	req, err := req.Resolve(defaults)
	if err != nil {
		return nil, fmt.Errorf("ollama: request: %w", err)
	}
	if req.Discovery != nil {
		return nil, fmt.Errorf("ollama: %w: native tool discovery", errors.ErrUnsupported)
	}
	apiReq, err := mapProtocolOptions(req.Options)
	if err != nil {
		return nil, err
	}
	if req.ToolChoice != nil {
		return nil, errors.New("ollama: tool choice is not supported by the native chat API")
	}
	apiReq.Messages, err = mapProtocolMessages(req.Messages)
	if err != nil {
		return nil, err
	}
	apiReq.Tools, err = mapProtocolTools(req.Tools)
	if err != nil {
		return nil, err
	}
	return apiReq, nil
}

func mapProtocolOptions(options corechat.Options) (*nativeChatRequest, error) {
	if options.ReasoningEffort != "" {
		return nil, errors.New("ollama: options.reasoning_effort is unsupported by native chat; set think through the ollama/request extension")
	}
	format, err := mapProtocolOutputFormat(options.OutputFormat)
	if err != nil {
		return nil, err
	}
	native, _, err := options.Extensions.Decode[chatOptions](RequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if native.TopLogprobs < 0 || native.TopLogprobs > maximumTopLogprobs {
		return nil, fmt.Errorf("ollama: top_logprobs must be between 0 and %d", maximumTopLogprobs)
	}
	if err := native.Options.SetCoreFields(
		metadata.CoreField{Name: "frequency_penalty", Value: options.FrequencyPenalty},
		metadata.CoreField{Name: "num_predict", Value: options.MaxOutputTokens},
		metadata.CoreField{Name: "presence_penalty", Value: options.PresencePenalty},
		metadata.CoreField{Name: "stop", Value: options.Stop},
		metadata.CoreField{Name: "temperature", Value: options.Temperature},
		metadata.CoreField{Name: "top_k", Value: options.TopK},
		metadata.CoreField{Name: "top_p", Value: options.TopP},
	); err != nil {
		return nil, fmt.Errorf("ollama: extension %q options: %w", RequestExtensionKey, err)
	}
	return &nativeChatRequest{Model: options.Model, Stream: true, Format: format, chatOptions: native}, nil
}

func mapProtocolOutputFormat(format *corechat.OutputFormat) (json.RawMessage, error) {
	if format == nil || format.Type == corechat.OutputFormatText {
		return nil, nil
	}
	switch format.Type {
	case corechat.OutputFormatJSON:
		return json.RawMessage(`"json"`), nil
	case corechat.OutputFormatJSONSchema:
		return format.SchemaAs[json.RawMessage]()
	default:
		return nil, fmt.Errorf("ollama: unsupported output format %q", format.Type)
	}
}

func mapProtocolMessages(messages []corechat.Message) ([]nativeMessage, error) {
	mapped := make([]nativeMessage, 0, len(messages))
	for i := range messages {
		message := messages[i]
		switch message.Role {
		case corechat.RoleSystem:
			mapped = append(mapped, nativeMessage{Role: nativeRoleSystem, Content: message.Text()})
		case corechat.RoleUser:
			user, err := mapProtocolUserMessage(message)
			if err != nil {
				return nil, fmt.Errorf("ollama: messages[%d]: %w", i, err)
			}
			mapped = append(mapped, user)
		case corechat.RoleAssistant:
			assistant, err := mapProtocolAssistantMessage(message)
			if err != nil {
				return nil, fmt.Errorf("ollama: messages[%d]: %w", i, err)
			}
			mapped = append(mapped, assistant)
		case corechat.RoleTool:
			for j := range message.Parts {
				result := message.Parts[j].ToolResult
				content, ok := result.MarkedOutput().Text()
				if !ok {
					return nil, fmt.Errorf("ollama: messages[%d].parts[%d]: media Tool output is unsupported", i, j)
				}
				mapped = append(mapped, nativeMessage{
					Role:       nativeRoleTool,
					Content:    content,
					ToolName:   result.Name,
					ToolCallID: result.ID,
				})
			}
		default:
			return nil, fmt.Errorf("ollama: messages[%d]: unsupported role %q", i, message.Role)
		}
	}
	return mapped, nil
}

func mapProtocolUserMessage(message corechat.Message) (nativeMessage, error) {
	mapped := nativeMessage{Role: nativeRoleUser}
	var text strings.Builder
	for i := range message.Parts {
		part := message.Parts[i]
		switch part.Kind {
		case corechat.PartText:
			text.WriteString(part.Text)
		case corechat.PartMedia:
			image, err := mapProtocolImage(part.Media)
			if err != nil {
				return nativeMessage{}, fmt.Errorf("parts[%d]: %w", i, err)
			}
			mapped.Images = append(mapped.Images, image)
		default:
			return nativeMessage{}, fmt.Errorf("parts[%d]: unsupported user part %q", i, part.Kind)
		}
	}
	mapped.Content = text.String()
	return mapped, nil
}

func mapProtocolImage(value *media.Media) (nativeImageData, error) {
	if value.Type().TopLevel() != media.TopLevelImage {
		return nil, fmt.Errorf("media MIME %q is not an image", value.MIME)
	}
	if value.Source.Kind != media.SourceBytes {
		return nil, fmt.Errorf("image source %q is unsupported; Ollama requires bytes", value.Source.Kind)
	}
	data, err := value.Bytes()
	if err != nil {
		return nil, err
	}
	return nativeImageData(data), nil
}

func mapProtocolAssistantMessage(message corechat.Message) (nativeMessage, error) {
	if len(message.Parts) == 0 {
		return nativeMessage{}, errors.New("assistant metadata has no replayable Ollama content")
	}
	mapped := nativeMessage{Role: nativeRoleAssistant}
	var text, reasoning strings.Builder
	for i := range message.Parts {
		part := message.Parts[i]
		switch part.Kind {
		case corechat.PartText, corechat.PartRefusal:
			text.WriteString(part.Text)
		case corechat.PartReasoning:
			if len(part.ReasoningState) > 0 {
				return nativeMessage{}, fmt.Errorf("parts[%d]: reasoning signature is unsupported", i)
			}
			reasoning.WriteString(part.Text)
		case corechat.PartToolCall:
			arguments, err := mapProtocolToolArguments([]byte(part.ToolCall.Request().Input()))
			if err != nil {
				return nativeMessage{}, fmt.Errorf("parts[%d].tool_call.arguments: %w", i, err)
			}
			mapped.ToolCalls = append(mapped.ToolCalls, nativeToolCall{
				ID: part.ToolCall.ID,
				Function: nativeToolCallFunction{
					Index:     new(len(mapped.ToolCalls)),
					Name:      part.ToolCall.Name,
					Arguments: arguments,
				},
			})
		case corechat.PartMedia:
			return nativeMessage{}, fmt.Errorf("parts[%d]: assistant media is unsupported", i)
		default:
			return nativeMessage{}, fmt.Errorf("parts[%d]: unsupported assistant part %q", i, part.Kind)
		}
	}
	mapped.Content = text.String()
	mapped.Thinking = reasoning.String()
	return mapped, nil
}

func mapProtocolToolArguments(arguments []byte) (nativeJSONObject, error) {
	var object map[string]json.RawMessage
	if err := jsonv2.Unmarshal(arguments, &object); err != nil || object == nil {
		if err == nil {
			err = errors.New("must be a JSON object")
		}
		return nativeJSONObject{}, err
	}
	var mapped nativeJSONObject
	if err := jsonv2.Unmarshal(arguments, &mapped); err != nil {
		return nativeJSONObject{}, err
	}
	return mapped, nil
}

func mapProtocolTools(definitions []toolcontract.Definition) (nativeTools, error) {
	if len(definitions) == 0 {
		return nil, nil
	}
	mapped := make(nativeTools, 0, len(definitions))
	for i := range definitions {
		var parameters map[string]any
		if err := jsonv2.Unmarshal(definitions[i].InputSchema.JSON(), &parameters); err != nil {
			return nil, fmt.Errorf("ollama: tools[%d].input_schema: %w", i, err)
		}
		if parameters == nil {
			return nil, fmt.Errorf("ollama: tools[%d].input_schema must be an object", i)
		}
		mapped = append(mapped, nativeTool{
			Type: "function",
			Function: nativeToolFunction{
				Name:        definitions[i].Name,
				Description: definitions[i].Description,
				Parameters:  definitions[i].InputSchema.JSON(),
			},
		})
	}
	return mapped, nil
}
