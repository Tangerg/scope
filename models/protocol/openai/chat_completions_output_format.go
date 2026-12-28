package openai

import (
	"fmt"

	sdkopenai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"

	"github.com/Tangerg/scope/core/chat"
)

func applyChatOutputFormat(format *chat.OutputFormat, target *sdkopenai.ChatCompletionNewParams) error {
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

func mapChatOutputFormat(format *chat.OutputFormat) (sdkopenai.ChatCompletionNewParamsResponseFormatUnion, error) {
	switch format.Type {
	case chat.OutputFormatText:
		return sdkopenai.ChatCompletionNewParamsResponseFormatUnion{
			OfText: &shared.ResponseFormatTextParam{},
		}, nil
	case chat.OutputFormatJSON:
		return sdkopenai.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONObject: &shared.ResponseFormatJSONObjectParam{},
		}, nil
	case chat.OutputFormatJSONSchema:
		schema, err := schemaFields(format.Schema.JSON())
		if err != nil {
			return sdkopenai.ChatCompletionNewParamsResponseFormatUnion{}, err
		}
		definition := shared.ResponseFormatJSONSchemaJSONSchemaParam{
			Name:   format.Name,
			Schema: schema,
			Strict: sdkopenai.Bool(true),
		}
		if format.Description != "" {
			definition.Description = sdkopenai.String(format.Description)
		}
		return sdkopenai.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{JSONSchema: definition},
		}, nil
	default:
		return sdkopenai.ChatCompletionNewParamsResponseFormatUnion{}, fmt.Errorf("openai: unsupported output format %q", format.Type)
	}
}
