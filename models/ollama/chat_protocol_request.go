package ollama

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/tool"
)

const (
	// RequestExtensionKey holds the fields of /api/chat that Core does not
	// have, such as a boolean think.
	RequestExtensionKey = Provider + "/request"

	protocolGeneratedToolPrefix = "ollama/generated/"
)

func mapProtocolRequest(defaults chat.Options, req *chat.Request) (*nativeChatRequest, error) {
	req, err := req.Resolve(defaults)
	if err != nil {
		return nil, fmt.Errorf("ollama: request: %w", err)
	}
	if req.Discovery != nil {
		return nil, fmt.Errorf("%w: ollama: native tool discovery", errors.ErrUnsupported)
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

func mapProtocolOptions(options chat.Options) (*nativeChatRequest, error) {
	format, err := mapProtocolOutputFormat(options.OutputFormat)
	if err != nil {
		return nil, err
	}
	native, _, err := options.Extensions.Decode[chatOptions](RequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if err = native.Options.SetCoreFields(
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
	if options.ReasoningEffort != "" {
		if native.Think != nil {
			return nil, fmt.Errorf("ollama: extension %q think with Core ReasoningEffort: %w", RequestExtensionKey, metadata.ErrCoreOwnedField)
		}
		if native.Think, err = jsonv2.Marshal(options.ReasoningEffort); err != nil {
			return nil, err
		}
	}
	return &nativeChatRequest{Model: options.Model, Stream: true, Format: format, chatOptions: native}, nil
}

func mapProtocolOutputFormat(format *chat.OutputFormat) (json.RawMessage, error) {
	if format == nil || format.Type == chat.OutputFormatText {
		return nil, nil
	}
	switch format.Type {
	case chat.OutputFormatJSON:
		return json.RawMessage(`"json"`), nil
	case chat.OutputFormatJSONSchema:
		return format.SchemaAs[json.RawMessage]()
	default:
		return nil, fmt.Errorf("ollama: unsupported output format %q", format.Type)
	}
}

func mapProtocolMessages(messages []chat.Message) ([]nativeMessage, error) {
	mapped := make([]nativeMessage, 0, len(messages))
	for i := range messages {
		message := messages[i]
		switch message.Role {
		case chat.RoleSystem:
			mapped = append(mapped, nativeMessage{Role: nativeRoleSystem, Content: message.Text()})
		case chat.RoleUser:
			user, err := mapProtocolUserMessage(message)
			if err != nil {
				return nil, fmt.Errorf("ollama: messages[%d]: %w", i, err)
			}
			mapped = append(mapped, user)
		case chat.RoleAssistant:
			assistant, err := mapProtocolAssistantMessage(message)
			if err != nil {
				return nil, fmt.Errorf("ollama: messages[%d]: %w", i, err)
			}
			mapped = append(mapped, assistant)
		case chat.RoleTool:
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

func mapProtocolUserMessage(message chat.Message) (nativeMessage, error) {
	mapped := nativeMessage{Role: nativeRoleUser}
	var text strings.Builder
	for i := range message.Parts {
		part := message.Parts[i]
		switch part.Kind {
		case chat.PartText:
			text.WriteString(part.Text)
		case chat.PartMedia:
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

func mapProtocolAssistantMessage(message chat.Message) (nativeMessage, error) {
	if len(message.Parts) == 0 {
		return nativeMessage{}, errors.New("assistant metadata has no replayable Ollama content")
	}
	mapped := nativeMessage{Role: nativeRoleAssistant}
	var text, reasoning strings.Builder
	for i := range message.Parts {
		part := message.Parts[i]
		switch part.Kind {
		case chat.PartText, chat.PartRefusal:
			text.WriteString(part.Text)
		case chat.PartReasoning:
			if len(part.ReasoningState) > 0 {
				return nativeMessage{}, fmt.Errorf("parts[%d]: reasoning signature is unsupported", i)
			}
			reasoning.WriteString(part.Text)
		case chat.PartToolCall:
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
		case chat.PartMedia:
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

func mapProtocolTools(definitions []tool.Definition) (nativeTools, error) {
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
