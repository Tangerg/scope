package openai

import (
	"fmt"

	openaisdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"

	corechat "github.com/Tangerg/scope/core/chat"
)

func applyChatOutputFormat(format *corechat.OutputFormat, target *openaisdk.ChatCompletionNewParams) error {
	if format == nil {
		return nil
	}
	responseFormat, err := mapChatOutputFormat(format)
	if err != nil {
		return err
	}
	target.ResponseFormat = responseFormat
	return nil
}

func mapChatOutputFormat(format *corechat.OutputFormat) (openaisdk.ChatCompletionNewParamsResponseFormatUnion, error) {
	switch format.Type {
	case corechat.OutputFormatText:
		return openaisdk.ChatCompletionNewParamsResponseFormatUnion{
			OfText: &shared.ResponseFormatTextParam{},
		}, nil
	case corechat.OutputFormatJSON:
		return openaisdk.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONObject: &shared.ResponseFormatJSONObjectParam{},
		}, nil
	case corechat.OutputFormatJSONSchema:
		schema, err := schemaFields(format.Schema.JSON())
		if err != nil {
			return openaisdk.ChatCompletionNewParamsResponseFormatUnion{}, err
		}
		definition := shared.ResponseFormatJSONSchemaJSONSchemaParam{
			Name:   format.Name,
			Schema: schema,
			Strict: openaisdk.Bool(true),
		}
		if format.Description != "" {
			definition.Description = openaisdk.String(format.Description)
		}
		return openaisdk.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{JSONSchema: definition},
		}, nil
	default:
		return openaisdk.ChatCompletionNewParamsResponseFormatUnion{}, fmt.Errorf("openai: unsupported output format %q", format.Type)
	}
}
