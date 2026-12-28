package openai

import (
	"encoding/base64"
	"errors"
	"fmt"

	sdkopenai "github.com/openai/openai-go/v4"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/tool"
)

func mapToolDefinitions(definitions []tool.Definition) ([]sdkopenai.ChatCompletionToolUnionParam, error) {
	tools := make([]sdkopenai.ChatCompletionToolUnionParam, 0, len(definitions))
	for i := range definitions {
		schema, err := schemaFields(definitions[i].InputSchema.JSON())
		if err != nil {
			return nil, fmt.Errorf("openai: tools[%d].input_schema: %w", i, err)
		}
		tools = append(tools, sdkopenai.ChatCompletionToolUnionParam{
			OfFunction: &sdkopenai.ChatCompletionFunctionToolParam{
				Function: sdkopenai.FunctionDefinitionParam{
					Name:        definitions[i].Name,
					Description: sdkopenai.String(definitions[i].Description),
					Parameters:  schema,
				},
			},
		})
	}
	return tools, nil
}

func mapRequestMessages(messages []chat.Message) ([]sdkopenai.ChatCompletionMessageParamUnion, error) {
	result := make([]sdkopenai.ChatCompletionMessageParamUnion, 0, len(messages))
	for i := range messages {
		mapped, err := mapRequestMessage(messages[i])
		if err != nil {
			return nil, fmt.Errorf("openai: messages[%d]: %w", i, err)
		}
		result = append(result, mapped...)
	}
	return result, nil
}

func mapRequestMessage(message chat.Message) ([]sdkopenai.ChatCompletionMessageParamUnion, error) {
	switch message.Role {
	case chat.RoleSystem:
		return []sdkopenai.ChatCompletionMessageParamUnion{sdkopenai.SystemMessage(message.Text())}, nil
	case chat.RoleUser:
		mapped, err := mapUserMessage(message)
		return []sdkopenai.ChatCompletionMessageParamUnion{mapped}, err
	case chat.RoleAssistant:
		mapped, err := mapAssistantMessage(message)
		return []sdkopenai.ChatCompletionMessageParamUnion{mapped}, err
	case chat.RoleTool:
		mapped := make([]sdkopenai.ChatCompletionMessageParamUnion, 0, len(message.Parts))
		for i := range message.Parts {
			result := message.Parts[i].ToolResult
			text, ok := result.MarkedOutput().Text()
			if !ok {
				return nil, fmt.Errorf("parts[%d]: OpenAI Chat Completions does not support media Tool output", i)
			}
			mapped = append(mapped, sdkopenai.ToolMessage(text, result.ID))
		}
		return mapped, nil
	default:
		return nil, fmt.Errorf("unsupported role %q", message.Role)
	}
}

func mapUserMessage(message chat.Message) (sdkopenai.ChatCompletionMessageParamUnion, error) {
	if len(message.Parts) == 1 && message.Parts[0].Kind == chat.PartText {
		return sdkopenai.UserMessage(message.Parts[0].Text), nil
	}

	parts := make([]sdkopenai.ChatCompletionContentPartUnionParam, 0, len(message.Parts))
	for i := range message.Parts {
		part := message.Parts[i]
		switch part.Kind {
		case chat.PartText:
			parts = append(parts, sdkopenai.ChatCompletionContentPartUnionParam{
				OfText: &sdkopenai.ChatCompletionContentPartTextParam{Text: part.Text},
			})
		case chat.PartMedia:
			mapped, err := mapUserMedia(part.Media)
			if err != nil {
				return sdkopenai.ChatCompletionMessageParamUnion{}, fmt.Errorf("parts[%d]: %w", i, err)
			}
			parts = append(parts, mapped)
		default:
			return sdkopenai.ChatCompletionMessageParamUnion{}, fmt.Errorf("parts[%d]: unsupported user part %q", i, part.Kind)
		}
	}
	return sdkopenai.UserMessage(parts), nil
}

func mapUserMedia(value *media.Media) (sdkopenai.ChatCompletionContentPartUnionParam, error) {
	if err := value.RequireMIME(); err != nil {
		return sdkopenai.ChatCompletionContentPartUnionParam{}, err
	}
	mediaType := value.Type()
	switch mediaType.TopLevel() {
	case media.TopLevelImage:
		location, locationErr := value.URL()
		if locationErr != nil {
			return sdkopenai.ChatCompletionContentPartUnionParam{}, fmt.Errorf("image source: %w", locationErr)
		}
		return sdkopenai.ChatCompletionContentPartUnionParam{
			OfImageURL: &sdkopenai.ChatCompletionContentPartImageParam{
				ImageURL: sdkopenai.ChatCompletionContentPartImageImageURLParam{URL: location},
			},
		}, nil
	case media.TopLevelAudio:
		if value.Source.Kind != media.SourceBytes {
			return sdkopenai.ChatCompletionContentPartUnionParam{}, fmt.Errorf("audio requires bytes, got %q", value.Source.Kind)
		}
		data, bytesErr := value.Bytes()
		if bytesErr != nil {
			return sdkopenai.ChatCompletionContentPartUnionParam{}, bytesErr
		}
		return sdkopenai.ChatCompletionContentPartUnionParam{
			OfInputAudio: &sdkopenai.ChatCompletionContentPartInputAudioParam{
				InputAudio: sdkopenai.ChatCompletionContentPartInputAudioInputAudioParam{
					Data:   base64.StdEncoding.EncodeToString(data),
					Format: audioFormat(mediaType),
				},
			},
		}, nil
	default:
		file := sdkopenai.ChatCompletionContentPartFileFileParam{Filename: sdkopenai.String(value.Name)}
		switch value.Source.Kind {
		case media.SourceReference:
			ref, refErr := value.Reference()
			if refErr != nil {
				return sdkopenai.ChatCompletionContentPartUnionParam{}, refErr
			}
			file.FileID = sdkopenai.String(ref)
		case media.SourceBytes:
			location, locationErr := value.URL()
			if locationErr != nil {
				return sdkopenai.ChatCompletionContentPartUnionParam{}, locationErr
			}
			file.FileData = sdkopenai.String(location)
		case media.SourceURI:
			return sdkopenai.ChatCompletionContentPartUnionParam{}, errors.New("chat completions does not support file URIs; use bytes or a provider reference")
		default:
			return sdkopenai.ChatCompletionContentPartUnionParam{}, fmt.Errorf("unsupported file source %q", value.Source.Kind)
		}
		return sdkopenai.ChatCompletionContentPartUnionParam{
			OfFile: &sdkopenai.ChatCompletionContentPartFileParam{File: file},
		}, nil
	}
}

func mapAssistantMessage(message chat.Message) (sdkopenai.ChatCompletionMessageParamUnion, error) {
	if len(message.Parts) == 0 {
		return sdkopenai.ChatCompletionMessageParamUnion{}, errors.New("assistant metadata has no replayable Chat Completions content")
	}
	mapped := sdkopenai.AssistantMessage(message.Text())
	assistant := mapped.OfAssistant
	var audioID string
	for i := range message.Parts {
		part := message.Parts[i]
		switch part.Kind {
		case chat.PartText:
		case chat.PartToolCall:
			assistant.ToolCalls = append(assistant.ToolCalls, sdkopenai.ChatCompletionMessageToolCallUnionParam{
				OfFunction: &sdkopenai.ChatCompletionMessageFunctionToolCallParam{
					ID: part.ToolCall.ID,
					Function: sdkopenai.ChatCompletionMessageFunctionToolCallFunctionParam{
						Name:      part.ToolCall.Name,
						Arguments: part.ToolCall.Arguments,
					},
				},
			})
		case chat.PartReasoning:
		case chat.PartMedia:
			if audioID != "" {
				return sdkopenai.ChatCompletionMessageParamUnion{}, fmt.Errorf("parts[%d]: Chat Completions supports at most one assistant audio part", i)
			}
			if part.Media.Type().TopLevel() != media.TopLevelAudio {
				return sdkopenai.ChatCompletionMessageParamUnion{}, fmt.Errorf("parts[%d]: Chat Completions supports only audio assistant media", i)
			}
			switch part.Media.Source.Kind {
			case media.SourceReference:
				audioID = part.Media.Source.Ref
			case media.SourceBytes:
				audioID = part.Media.ID
			}
			if audioID == "" {
				return sdkopenai.ChatCompletionMessageParamUnion{}, fmt.Errorf("parts[%d]: assistant audio replay requires a provider reference", i)
			}
		case chat.PartRefusal:
			if assistant.Refusal.Valid() {
				return sdkopenai.ChatCompletionMessageParamUnion{}, fmt.Errorf("parts[%d]: Chat Completions supports at most one refusal part", i)
			}
			assistant.Refusal = sdkopenai.String(part.Text)
		default:
			return sdkopenai.ChatCompletionMessageParamUnion{}, fmt.Errorf("parts[%d]: unsupported assistant part %q", i, part.Kind)
		}
	}

	if audioID != "" {
		assistant.Audio.ID = audioID
	}
	return mapped, nil
}
